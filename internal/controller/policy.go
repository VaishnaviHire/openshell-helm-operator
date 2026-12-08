/*
Copyright 2026 OpenShell spike.
*/

package controller

import gatewayv1alpha1 "github.com/openshell/hybrid-gateway-operator/api/v1alpha1"

// RequiresBackupApproval is a static table of chart versions whose upgrade
// is treated as a migrating upgrade. 0.1.11 is SIMULATED: the real
// 0.1.10→0.1.11 chart pair has no DB migration.
var RequiresBackupApproval = map[string]bool{
	"0.1.11": true, // SIMULATED
}

// Decision is the per-reconcile chart-selection result.
type Decision struct {
	// TargetVersion is spec.version or the operator default.
	TargetVersion string
	// CurrentVersion is the last successfully applied chart, if any.
	CurrentVersion string
	// ApplyVersion is the chart that will be installed/upgraded/reconciled now.
	ApplyVersion string
	// Blocked is true when we refuse to move current → target.
	Blocked bool
	// BlockReason is Held or AwaitingBackupApproval.
	BlockReason string
	// BlockMessage is human-readable; mentions SIMULATED when applicable.
	BlockMessage string
}

// DecideVersion implements R1 (Hold) and R2 (backup gate). First install
// (no current version) always applies the target; gates only apply to upgrades.
func DecideVersion(spec gatewayv1alpha1.OpenShellGatewaySpec, current, defaultVersion string) Decision {
	target := spec.Version
	if target == "" {
		target = defaultVersion
	}
	d := Decision{
		TargetVersion:  target,
		CurrentVersion: current,
		ApplyVersion:   target,
	}
	if current == "" || current == target {
		return d
	}

	strategy := spec.UpgradeStrategy
	if strategy == "" {
		strategy = gatewayv1alpha1.UpgradeStrategyAutomatic
	}
	if strategy == gatewayv1alpha1.UpgradeStrategyHold {
		d.ApplyVersion = current
		d.Blocked = true
		d.BlockReason = gatewayv1alpha1.ReasonHeld
		d.BlockMessage = "upgradeStrategy=Hold; reconciling chart " + current + " (target " + target + ")"
		return d
	}

	if RequiresBackupApproval[target] {
		approved := ""
		if spec.UpgradeApproval != nil {
			approved = spec.UpgradeApproval.ApprovedVersion
		}
		if approved != target {
			d.ApplyVersion = current
			d.Blocked = true
			d.BlockReason = gatewayv1alpha1.ReasonAwaitingBackupApproval
			d.BlockMessage = "SIMULATED backup gate: target " + target + " requires upgradeApproval.approvedVersion=" + target + " before upgrade from " + current
			return d
		}
	}

	d.ApplyVersion = target
	return d
}
