package runtimecontrol

import (
	"context"
	"errors"
	"path/filepath"
)

// The Engine runtime and its optional capture companion have independent
// installation lifetimes. This receipt describes an unchanged owned companion;
// it does not claim replacement, platform approval or capture readiness.
type SimulatorCapturePending struct {
	State                 string `json:"state"`
	Reason                string `json:"reason"`
	ExpectedBuildIdentity string `json:"expectedBuildIdentity"`
	CurrentBuildIdentity  string `json:"currentBuildIdentity"`
	Path                  string `json:"path"`
}

type simulatorCaptureDeferred struct {
	Pending SimulatorCapturePending
}

func (e *simulatorCaptureDeferred) Error() string { return e.Pending.Reason }

// Only a producer/approval fact verified by the companion owner may produce
// this type. Signature, inventory, ownership, manifest and status errors remain
// installation errors and cannot reach active.json as a deferred success.
func deferredSimulatorCapture(reason, expected, current, path string) error {
	return &simulatorCaptureDeferred{Pending: SimulatorCapturePending{State: "deferred", Reason: reason, ExpectedBuildIdentity: expected, CurrentBuildIdentity: current, Path: path}}
}

// Repeated Install/EnsureInstalled of this exact candidate rechecks the owned
// companion. Successful replacement clears the pending receipt atomically with
// the selected Engine installation; no force/replay flag is involved.
func (p Paths) publishInstalled(ctx context.Context, installed Installed) (Installed, error) {
	err := p.installSimulatorCapture(ctx, filepath.Dir(installed.Manifest), installed.InstallationID)
	var deferred *simulatorCaptureDeferred
	if err != nil && !errors.As(err, &deferred) {
		return Installed{}, err
	}
	installed.SimulatorCapturePending = nil
	if deferred != nil {
		installed.SimulatorCapturePending = &deferred.Pending
	}
	return installed, p.Write("active", installed)
}
