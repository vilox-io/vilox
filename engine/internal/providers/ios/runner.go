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

// The persisted launch intent owns only this preparation's Runner. Cleanup
// observes the live platform process instead of requiring another receipt.
func ownedRunnerResource(record contracts.PreparationRecord, resource contracts.ResourceClosure, kind string) error {
	if _, err := plannedRunner(record); err != nil {
		return err
	}
	if resource.Kind != kind || resource.ResourceID != record.PreparationID+":"+kind ||
		resource.OwnerScope != "studio" || resource.OwnerID != record.PreparationID ||
		resource.DeviceID != record.DeviceID || record.BaseDevice.DeviceID != record.DeviceID {
		return errors.New("PREPARATION_RESOURCE_OWNER_MISMATCH")
	}
	return nil
}
