/*
Copyright 2026 OpenShell spike.
*/

package controller

import (
	"errors"
	"fmt"

	"github.com/operator-framework/helm-operator-plugins/pkg/client"
	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/storage/driver"
)

const maxReleaseHistory = 5

func withMaxHistory() client.UpgradeOption {
	return func(u *action.Upgrade) error {
		u.MaxHistory = maxReleaseHistory
		return nil
	}
}

func withServerDryRun() client.UpgradeOption {
	return func(u *action.Upgrade) error {
		u.DryRun = true
		u.DryRunOption = "server"
		return nil
	}
}

func getRelease(ac client.ActionInterface, name string) (*release.Release, error) {
	rel, err := ac.Get(name)
	if errors.Is(err, driver.ErrReleaseNotFound) {
		return nil, nil
	}
	return rel, err
}

func chartVersionOf(rel *release.Release) string {
	if rel == nil || rel.Chart == nil || rel.Chart.Metadata == nil {
		return ""
	}
	return rel.Chart.Metadata.Version
}

// releaseAction is install, upgrade, or reconcile (drift repair).
type releaseAction string

const (
	actionNone      releaseAction = "none"
	actionInstall   releaseAction = "install"
	actionUpgrade   releaseAction = "upgrade"
	actionReconcile releaseAction = "reconcile"
)

func planRelease(ac client.ActionInterface, name, namespace string, chrt *chart.Chart, vals map[string]interface{}, current *release.Release) (releaseAction, error) {
	if current == nil {
		return actionInstall, nil
	}
	candidate, err := ac.Upgrade(name, namespace, chrt, vals, withMaxHistory(), withServerDryRun())
	if err != nil {
		return actionNone, fmt.Errorf("server-side dry-run upgrade: %w", err)
	}
	if candidate.Manifest != current.Manifest ||
		current.Info.Status == release.StatusFailed ||
		current.Info.Status == release.StatusSuperseded {
		return actionUpgrade, nil
	}
	return actionReconcile, nil
}

func runRelease(ac client.ActionInterface, name, namespace string, chrt *chart.Chart, vals map[string]interface{}, current *release.Release, act releaseAction) (*release.Release, error) {
	switch act {
	case actionInstall:
		return ac.Install(name, namespace, chrt, vals)
	case actionUpgrade:
		return ac.Upgrade(name, namespace, chrt, vals, withMaxHistory())
	case actionReconcile:
		if err := ac.Reconcile(current); err != nil {
			return current, err
		}
		return current, nil
	default:
		return current, nil
	}
}

func uninstallRelease(ac client.ActionInterface, name string) error {
	_, err := ac.Uninstall(name)
	if errors.Is(err, driver.ErrReleaseNotFound) {
		return nil
	}
	return err
}
