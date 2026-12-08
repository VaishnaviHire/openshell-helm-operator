/*
Copyright 2026 OpenShell spike.

Route: custom reconciler + helm-operator-plugins pkg/client.ActionClientGetter.
pkg/reconciler.WithChart stores ONE chart (reconciler.go:228-236) and always
uses r.chrt for install/upgrade/dry-run (getValues:751, getReleaseState:830,
doInstall:849, doUpgrade:889). WithSelector (528-532) only filters which CRs a
reconciler watches — it does not choose a chart per CR. Pause skips install,
upgrade, AND drift repair (618-636). Pre-hook errors are logged, not fatal
(700-703). So per-CR Hold + backup gate + Ready status cannot be done cleanly
with stock Reconciler; we call ActionClient.Install/Upgrade/Uninstall/Reconcile
ourselves and pick the chart from an embedded map.
*/

package controller

import (
	"context"
	"fmt"

	"github.com/go-logr/logr"
	helmclient "github.com/operator-framework/helm-operator-plugins/pkg/client"
	"helm.sh/helm/v3/pkg/chart"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	gatewayv1alpha1 "github.com/openshell/hybrid-gateway-operator/api/v1alpha1"
)

const uninstallFinalizer = "gateway.openshell.ai/uninstall-release"

// OpenShellGatewayReconciler reconciles a OpenShellGateway object.
type OpenShellGatewayReconciler struct {
	client.Client
	Scheme              *runtime.Scheme
	ActionClientGetter  helmclient.ActionClientGetter
	Charts              map[string]*chart.Chart
	DefaultChartVersion string
}

// RBAC is also written by hand in config/rbac/role.yaml with per-rule comments.
//
// +kubebuilder:rbac:groups=gateway.openshell.ai,resources=openshellgateways,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=gateway.openshell.ai,resources=openshellgateways/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=gateway.openshell.ai,resources=openshellgateways/finalizers,verbs=update
// +kubebuilder:rbac:groups="",resources=namespaces,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=events,verbs=create;patch
// +kubebuilder:rbac:groups="",resources=pods;services;endpoints;persistentvolumeclaims;configmaps;serviceaccounts,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=apps,resources=deployments;daemonsets;replicasets;statefulsets;controllerrevisions,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=batch,resources=jobs,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=networking.k8s.io,resources=networkpolicies,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=policy,resources=poddisruptionbudgets,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=rbac.authorization.k8s.io,resources=roles;rolebindings;clusterroles;clusterrolebindings,verbs=get;list;watch;create;update;patch;delete;bind;escalate
// +kubebuilder:rbac:groups=storage.k8s.io,resources=storageclasses,verbs=get;list
// +kubebuilder:rbac:groups=gateway.networking.k8s.io,resources=gateways;grpcroutes;httproutes;backendtlspolicies,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=route.openshift.io,resources=routes,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=autoscaling,resources=horizontalpodautoscalers,verbs=get;list;watch;create;update;patch;delete

func (r *OpenShellGatewayReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := logf.FromContext(ctx)
	ctx = logr.NewContext(ctx, log)

	gw := &gatewayv1alpha1.OpenShellGateway{}
	if err := r.Get(ctx, req.NamespacedName, gw); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	gw.SetGroupVersionKind(gatewayv1alpha1.GroupVersion.WithKind("OpenShellGateway"))

	if gw.DeletionTimestamp.IsZero() && !controllerutil.ContainsFinalizer(gw, uninstallFinalizer) {
		controllerutil.AddFinalizer(gw, uninstallFinalizer)
		if err := r.Update(ctx, gw); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{Requeue: true}, nil
	}

	ac, err := r.ActionClientGetter.ActionClientFor(ctx, gw)
	if err != nil {
		return r.fail(ctx, gw, Decision{}, gatewayv1alpha1.ReasonReconcileError, "action client: "+err.Error())
	}

	rel, err := getRelease(ac, gw.Name)
	if err != nil {
		return r.fail(ctx, gw, Decision{}, gatewayv1alpha1.ReasonReconcileError, "helm get: "+err.Error())
	}

	if !gw.DeletionTimestamp.IsZero() {
		return r.uninstall(ctx, ac, gw, log)
	}

	helmCurrent := chartVersionOf(rel)
	current := gw.Status.CurrentVersion
	if current == "" {
		current = helmCurrent
	}
	d := DecideVersion(gw.Spec, current, r.DefaultChartVersion)
	if d.CurrentVersion == "" {
		d.CurrentVersion = current
	}

	chrt, ok := r.Charts[d.ApplyVersion]
	if !ok {
		return r.fail(ctx, gw, d, gatewayv1alpha1.ReasonReconcileError, "no embedded chart for version "+d.ApplyVersion)
	}

	vals := HelmValues(gw)
	act, err := planRelease(ac, gw.Name, gw.Namespace, chrt, vals, rel)
	if err != nil {
		return r.fail(ctx, gw, d, gatewayv1alpha1.ReasonUpgradeError, err.Error())
	}

	newRel, err := runRelease(ac, gw.Name, gw.Namespace, chrt, vals, rel, act)
	if err != nil {
		reason := gatewayv1alpha1.ReasonUpgradeError
		if act == actionInstall {
			reason = gatewayv1alpha1.ReasonInstallError
		}
		if act == actionReconcile {
			reason = gatewayv1alpha1.ReasonReconcileError
		}
		log.Error(err, "helm action failed", "action", act, "version", d.ApplyVersion)
		return r.fail(ctx, gw, d, reason, fmt.Sprintf("%s %s: %v", act, d.ApplyVersion, err))
	}

	if act == actionInstall || act == actionUpgrade {
		log.Info("helm action succeeded", "action", act, "version", d.ApplyVersion, "revision", newRel.Version)
		applied := chartVersionOf(newRel)
		if applied != "" {
			d.CurrentVersion = applied
		} else {
			d.CurrentVersion = d.ApplyVersion
		}
	}

	wl := r.observeWorkload(ctx, gw)
	applyStatus(gw, d, wl, "", "")
	if err := r.persistStatus(ctx, gw); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: requeueIfNotReady(wl, false)}, nil
}

func (r *OpenShellGatewayReconciler) uninstall(ctx context.Context, ac helmclient.ActionInterface, gw *gatewayv1alpha1.OpenShellGateway, log logr.Logger) (ctrl.Result, error) {
	if controllerutil.ContainsFinalizer(gw, uninstallFinalizer) {
		if err := uninstallRelease(ac, gw.Name); err != nil {
			log.Error(err, "helm uninstall failed")
			d := DecideVersion(gw.Spec, gw.Status.CurrentVersion, r.DefaultChartVersion)
			return r.fail(ctx, gw, d, gatewayv1alpha1.ReasonUninstallError, err.Error())
		}
		log.Info("helm release uninstalled", "name", gw.Name)
		controllerutil.RemoveFinalizer(gw, uninstallFinalizer)
		if err := r.Update(ctx, gw); err != nil {
			return ctrl.Result{}, err
		}
	}
	return ctrl.Result{}, nil
}

func (r *OpenShellGatewayReconciler) fail(ctx context.Context, gw *gatewayv1alpha1.OpenShellGateway, d Decision, reason, msg string) (ctrl.Result, error) {
	if d.TargetVersion == "" {
		d = DecideVersion(gw.Spec, gw.Status.CurrentVersion, r.DefaultChartVersion)
	}
	wl := r.observeWorkload(ctx, gw)
	applyStatus(gw, d, wl, reason, msg)
	_ = r.persistStatus(ctx, gw)
	return ctrl.Result{RequeueAfter: requeueIfNotReady(wl, true)}, nil
}

func (r *OpenShellGatewayReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&gatewayv1alpha1.OpenShellGateway{}).
		Owns(&appsv1.StatefulSet{}).
		Owns(&appsv1.Deployment{}).
		Owns(&corev1.Service{}).
		Owns(&corev1.ConfigMap{}).
		Named("openshellgateway").
		Complete(r)
}
