/*
Copyright 2026 OpenShell spike.
*/

package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	ConditionReady          = "Ready"
	ConditionProgressing    = "Progressing"
	ConditionUpgradeBlocked = "UpgradeBlocked"
	ConditionFailed         = "Failed"

	ReasonHeld                   = "Held"
	ReasonAwaitingBackupApproval = "AwaitingBackupApproval"
	ReasonInstallError           = "InstallError"
	ReasonUpgradeError           = "UpgradeError"
	ReasonReconcileError         = "ReconcileError"
	ReasonUninstallError         = "UninstallError"
	ReasonWorkloadNotReady       = "WorkloadNotReady"
	ReasonWorkloadReady          = "WorkloadReady"
)

// UpgradeStrategy controls whether a gateway follows the operator default
// chart version (Automatic) or stays on its current chart (Hold).
// +kubebuilder:validation:Enum=Automatic;Hold
type UpgradeStrategy string

const (
	UpgradeStrategyAutomatic UpgradeStrategy = "Automatic"
	UpgradeStrategyHold      UpgradeStrategy = "Hold"
)

// UpgradeApproval is the SIMULATED backup gate: a gateway whose target
// version is marked as requiring backup approval will not upgrade until
// approvedVersion equals that target.
type UpgradeApproval struct {
	// ApprovedVersion is the chart version a human has approved after backup.
	// +optional
	ApprovedVersion string `json:"approvedVersion,omitempty"`
}

// OpenShellGatewaySpec is a narrow, validated overlay on the upstream chart.
// There are no image fields; unknown fields are rejected by the CRD schema.
// +kubebuilder:validation:XValidation:rule="self.databaseMode != 'postgresql' || size(self.externalDbSecretName) > 0",message="externalDbSecretName is required when databaseMode is postgresql"
type OpenShellGatewaySpec struct {
	// Version of an embedded gateway chart. Empty follows the operator default
	// (DEFAULT_CHART_VERSION / --default-chart-version).
	// +kubebuilder:validation:Enum="0.1.10";"0.1.11"
	// +optional
	Version string `json:"version,omitempty"`

	// UpgradeStrategy is Automatic (follow target when gates allow) or Hold
	// (keep reconciling the current chart version).
	// +kubebuilder:default=Automatic
	// +optional
	UpgradeStrategy UpgradeStrategy `json:"upgradeStrategy,omitempty"`

	// UpgradeApproval is the SIMULATED backup gate for migrating upgrades.
	// +optional
	UpgradeApproval *UpgradeApproval `json:"upgradeApproval,omitempty"`

	// DatabaseMode selects sqlite (StatefulSet) or postgresql (Deployment).
	// Immutable after create.
	// +kubebuilder:validation:Enum=sqlite;postgresql
	// +kubebuilder:default=sqlite
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="databaseMode is immutable"
	// +optional
	DatabaseMode string `json:"databaseMode,omitempty"`

	// ExternalDbSecretName is required when databaseMode is postgresql.
	// +optional
	ExternalDbSecretName string `json:"externalDbSecretName,omitempty"`

	// StorageSize maps to server.dataStorageSize (StatefulSet PVC). Empty uses
	// the chart default (1Gi).
	// +optional
	StorageSize string `json:"storageSize,omitempty"`

	// Resources maps to the chart top-level resources for the gateway pod.
	// +optional
	Resources *corev1.ResourceRequirements `json:"resources,omitempty"`

	// Replicas maps to replicaCount. SQLite + replicas>1 is left to the chart.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:default=1
	// +optional
	Replicas int32 `json:"replicas,omitempty"`
}

// OpenShellGatewayStatus is the observed state of a gateway install.
type OpenShellGatewayStatus struct {
	// ObservedGeneration is the spec generation last processed.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// CurrentVersion is the chart version last successfully applied.
	// +optional
	CurrentVersion string `json:"currentVersion,omitempty"`

	// TargetVersion is spec.version or the operator default.
	// +optional
	TargetVersion string `json:"targetVersion,omitempty"`

	// Conditions of the gateway. Types: Ready, Progressing, UpgradeBlocked, Failed.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,shortName=osgw
// +kubebuilder:printcolumn:name="Current",type=string,JSONPath=.status.currentVersion
// +kubebuilder:printcolumn:name="Target",type=string,JSONPath=.status.targetVersion
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=.status.conditions[?(@.type=="Ready")].status
// +kubebuilder:printcolumn:name="Blocked",type=string,JSONPath=.status.conditions[?(@.type=="UpgradeBlocked")].reason
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=.metadata.creationTimestamp

// OpenShellGateway is a namespaced OpenShell gateway instance.
type OpenShellGateway struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   OpenShellGatewaySpec   `json:"spec,omitempty"`
	Status OpenShellGatewayStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// OpenShellGatewayList contains a list of OpenShellGateway.
type OpenShellGatewayList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []OpenShellGateway `json:"items"`
}

func init() {
	SchemeBuilder.Register(&OpenShellGateway{}, &OpenShellGatewayList{})
}
