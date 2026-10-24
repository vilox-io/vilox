package ios

import (
	"errors"
	"path/filepath"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

func plannedRunner(record contracts.PreparationRecord) (string, error) {
	name := providers.Parameter(record, "runnerExecutableName")
	if providers.Parameter(record, "runnerBundleId") != runnerBundleID || name == "" ||
		name == "." || name == ".." || filepath.Base(name) != name || strings.ContainsAny(name, "\\\x00\r\n") {
		return "", errors.New("IOS_RUNNER_PLAN_UNCONFIRMED")
	}
	return name, nil
}

// The persisted launch intent owns only this preparation's Runner. Native
// hello is deliberately absent here: failed startup must have the same cleanup
// path as successful startup, after the original host launcher really exits.
func ownedRunnerResource(record contracts.PreparationRecord, resource contracts.ResourceClosure, kind string) error {
	if _, err := plannedRunner(record); err != nil {
		return err
	}
	if resource.Kind != kind || resource.ResourceID != record.PreparationID+":"+kind ||
		resource.OwnerScope != "studio" || resource.OwnerID != record.PreparationID ||
		resource.DeviceID != record.DeviceID || record.BaseDevice.DeviceID != record.DeviceID {
		return errors.New("PREPARATION_RESOURCE_OWNER_MISMATCH")
	}
	launched := false
	for _, step := range record.Steps {
		if step.Kind != "launch" || (step.State != "dispatching" && step.State != "completed" && step.State != "unknown") {
			continue
		}
		ownsRunner, ownsLauncher := false, false
		for _, id := range step.ResourceIDs {
			ownsRunner = ownsRunner || id == resource.ResourceID
			ownsLauncher = ownsLauncher || id == record.PreparationID+":native_launcher"
		}
		launched = launched || ownsRunner && ownsLauncher
	}
	if !launched {
		return errors.New("IOS_RUNNER_LAUNCH_NOT_DISPATCHED")
	}
	for _, launcher := range record.Resources {
		if launcher.Kind == "native_launcher" && launcher.ResourceID == record.PreparationID+":native_launcher" &&
			launcher.OwnerScope == "studio" && launcher.OwnerID == record.PreparationID && launcher.DeviceID == record.DeviceID &&
			launcher.Status == "closed" && launcher.ProofRef != "" {
			return nil
		}
	}
	return errors.New("IOS_RUNNER_LAUNCHER_NOT_CLOSED")
}
