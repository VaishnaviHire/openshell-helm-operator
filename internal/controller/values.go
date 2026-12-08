/*
Copyright 2026 OpenShell spike.
*/

package controller

import (
	"k8s.io/apimachinery/pkg/runtime"

	gatewayv1alpha1 "github.com/openshell/hybrid-gateway-operator/api/v1alpha1"
)

// HelmValues maps the narrow CR spec onto chart values. No image fields.
// fullnameOverride/nameOverride are the CR name so namespaced objects do not
// collide when two gateways share a namespace. Chart defaults for TLS Secret
// names (openshell-server-tls / openshell-client-tls) are left unchanged —
// those still collide; we do not patch the chart.
func HelmValues(gw *gatewayv1alpha1.OpenShellGateway) map[string]interface{} {
	replicas := gw.Spec.Replicas
	if replicas == 0 {
		replicas = 1
	}
	mode := gw.Spec.DatabaseMode
	if mode == "" {
		mode = "sqlite"
	}

	server := map[string]interface{}{
		"auth": map[string]interface{}{
			"allowUnauthenticatedUsers": true,
		},
	}
	workload := map[string]interface{}{
		"kind": "statefulset",
	}
	if mode == "postgresql" {
		workload["kind"] = "deployment"
		server["externalDbSecret"] = gw.Spec.ExternalDbSecretName
	}
	if gw.Spec.StorageSize != "" {
		server["dataStorageSize"] = gw.Spec.StorageSize
	}

	vals := map[string]interface{}{
		"fullnameOverride": gw.Name,
		"nameOverride":     gw.Name,
		"replicaCount":     replicas,
		"workload":         workload,
		"agentSandbox": map[string]interface{}{
			"preflight": map[string]interface{}{"enabled": true},
		},
		"rbac": map[string]interface{}{
			"create": true,
			"clusterScoped": map[string]interface{}{
				"create": true,
			},
		},
		"pkiInitJob": map[string]interface{}{
			"enabled": true,
		},
		"networkPolicy": map[string]interface{}{
			"enabled": true,
		},
		"openshiftRoute": map[string]interface{}{
			"enabled": false,
		},
		"server": server,
	}

	if gw.Spec.Resources != nil {
		res, err := runtime.DefaultUnstructuredConverter.ToUnstructured(gw.Spec.Resources)
		if err == nil && len(res) > 0 {
			vals["resources"] = res
		}
	}
	return vals
}
