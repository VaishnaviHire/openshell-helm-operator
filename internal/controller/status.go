/*
Copyright 2026 OpenShell spike.
*/

package controller

import (
	"context"
	"fmt"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	gatewayv1alpha1 "github.com/openshell/hybrid-gateway-operator/api/v1alpha1"
)

type workloadState struct {
	Ready       bool
	Progressing bool
	Message     string
}

func (r *OpenShellGatewayReconciler) observeWorkload(ctx context.Context, gw *gatewayv1alpha1.OpenShellGateway) workloadState {
	name, ns := gw.Name, gw.Namespace
	var sts appsv1.StatefulSet
	err := r.Get(ctx, types.NamespacedName{Name: name, Namespace: ns}, &sts)
	if err == nil {
		want := int32(1)
		if sts.Spec.Replicas != nil {
			want = *sts.Spec.Replicas
		}
		ready := sts.Status.ReadyReplicas >= want && want > 0
		return workloadState{
			Ready:       ready,
			Progressing: !ready,
			Message:     fmt.Sprintf("StatefulSet %s/%s ready %d/%d", ns, name, sts.Status.ReadyReplicas, want),
		}
	}
	if !apierrors.IsNotFound(err) {
		return workloadState{Message: "error reading StatefulSet: " + err.Error()}
	}

	var dep appsv1.Deployment
	err = r.Get(ctx, types.NamespacedName{Name: name, Namespace: ns}, &dep)
	if err == nil {
		want := int32(1)
		if dep.Spec.Replicas != nil {
			want = *dep.Spec.Replicas
		}
		ready := dep.Status.ReadyReplicas >= want && want > 0
		return workloadState{
			Ready:       ready,
			Progressing: !ready,
			Message:     fmt.Sprintf("Deployment %s/%s ready %d/%d", ns, name, dep.Status.ReadyReplicas, want),
		}
	}
	if apierrors.IsNotFound(err) {
		return workloadState{Progressing: true, Message: "gateway workload not created yet"}
	}
	return workloadState{Message: "error reading Deployment: " + err.Error()}
}

func setCond(gw *gatewayv1alpha1.OpenShellGateway, typ string, status metav1.ConditionStatus, reason, msg string) {
	if len(msg) > 32768 {
		msg = msg[:32768]
	}
	meta.SetStatusCondition(&gw.Status.Conditions, metav1.Condition{
		Type:               typ,
		Status:             status,
		Reason:             reason,
		Message:            msg,
		ObservedGeneration: gw.Generation,
	})
}

func applyStatus(gw *gatewayv1alpha1.OpenShellGateway, d Decision, wl workloadState, failReason, failMsg string) {
	gw.Status.ObservedGeneration = gw.Generation
	gw.Status.TargetVersion = d.TargetVersion
	if d.CurrentVersion != "" {
		gw.Status.CurrentVersion = d.CurrentVersion
	}

	if failMsg != "" {
		setCond(gw, gatewayv1alpha1.ConditionFailed, metav1.ConditionTrue, failReason, failMsg)
		setCond(gw, gatewayv1alpha1.ConditionReady, metav1.ConditionFalse, failReason, failMsg)
		setCond(gw, gatewayv1alpha1.ConditionProgressing, metav1.ConditionFalse, failReason, failMsg)
	} else {
		setCond(gw, gatewayv1alpha1.ConditionFailed, metav1.ConditionFalse, "AsExpected", "")
		if wl.Ready {
			setCond(gw, gatewayv1alpha1.ConditionReady, metav1.ConditionTrue, gatewayv1alpha1.ReasonWorkloadReady, wl.Message)
		} else {
			setCond(gw, gatewayv1alpha1.ConditionReady, metav1.ConditionFalse, gatewayv1alpha1.ReasonWorkloadNotReady, wl.Message)
		}
		if wl.Progressing {
			setCond(gw, gatewayv1alpha1.ConditionProgressing, metav1.ConditionTrue, gatewayv1alpha1.ReasonWorkloadNotReady, wl.Message)
		} else {
			setCond(gw, gatewayv1alpha1.ConditionProgressing, metav1.ConditionFalse, "AsExpected", wl.Message)
		}
	}

	if d.Blocked {
		setCond(gw, gatewayv1alpha1.ConditionUpgradeBlocked, metav1.ConditionTrue, d.BlockReason, d.BlockMessage)
	} else {
		setCond(gw, gatewayv1alpha1.ConditionUpgradeBlocked, metav1.ConditionFalse, "AsExpected", "")
	}
}

func (r *OpenShellGatewayReconciler) persistStatus(ctx context.Context, gw *gatewayv1alpha1.OpenShellGateway) error {
	latest := &gatewayv1alpha1.OpenShellGateway{}
	if err := r.Get(ctx, client.ObjectKeyFromObject(gw), latest); err != nil {
		return err
	}
	latest.Status = gw.Status
	return r.Status().Update(ctx, latest)
}

func requeueIfNotReady(wl workloadState, failed bool) time.Duration {
	if failed {
		return 30 * time.Second
	}
	if !wl.Ready {
		return 10 * time.Second
	}
	return time.Minute
}
