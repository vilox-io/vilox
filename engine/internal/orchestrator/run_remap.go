package orchestrator

import (
	"context"
	"errors"
	"fmt"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/rundir"
)

// remapRunDevices replaces selected original device IDs with compatible live
// local devices. Every source must belong to the selected scope, and the
// resulting device IDs remain unique so unmapped devices are never collided
// with. The inputs are updated only after every mapping has been validated.
func (o *Orchestrator) remapRunDevices(
	ctx context.Context,
	plan rundir.Plan,
	devices []string,
	selected []rundir.CellRef,
	deviceMap map[string]string,
) error {
	if len(deviceMap) == 0 {
		return nil
	}
	if plan.Snapshot == nil {
		return errors.New("RUN_DEVICE_MAP_SNAPSHOT_MISSING")
	}

	snapshot := make(map[string]contracts.RunDeviceSnapshot, len(plan.Snapshot.Devices))
	for _, device := range plan.Snapshot.Devices {
		snapshot[device.DeviceID] = device
	}
	scope := make(map[string]struct{}, len(devices)+len(selected))
	for _, deviceID := range devices {
		scope[deviceID] = struct{}{}
	}
	for _, cell := range selected {
		scope[cell.DeviceID] = struct{}{}
	}

	targets := make(map[string]struct{}, len(deviceMap))
	for sourceID, targetID := range deviceMap {
		if sourceID == "" || targetID == "" {
			return errors.New("RUN_DEVICE_MAP_INVALID")
		}
		if _, ok := scope[sourceID]; !ok {
			return fmt.Errorf("RUN_DEVICE_MAP_SOURCE_NOT_SELECTED: %s", sourceID)
		}
		if _, ok := snapshot[sourceID]; !ok {
			return fmt.Errorf("RUN_DEVICE_MAP_SNAPSHOT_MISSING: %s", sourceID)
		}
		if _, ok := targets[targetID]; ok {
			return fmt.Errorf("RUN_DEVICE_MAP_CONFLICT: %s", targetID)
		}
		targets[targetID] = struct{}{}
	}
	for deviceID := range scope {
		if _, mapped := deviceMap[deviceID]; mapped {
			continue
		}
		if _, taken := targets[deviceID]; taken {
			return fmt.Errorf("RUN_DEVICE_MAP_CONFLICT: %s", deviceID)
		}
	}

	for sourceID, targetID := range deviceMap {
		original := snapshot[sourceID]
		live, err := o.Authority.LiveDevice(ctx, targetID)
		if err != nil {
			return err
		}
		if live.Platform != original.Platform {
			return fmt.Errorf("RUN_DEVICE_MAP_PLATFORM_MISMATCH: %s (%s) -> %s (%s)",
				sourceID, original.Platform, targetID, live.Platform)
		}
		if live.Kind != original.Kind {
			return fmt.Errorf("RUN_DEVICE_MAP_KIND_MISMATCH: %s (%s) -> %s (%s)",
				sourceID, original.Kind, targetID, live.Kind)
		}
	}

	for i, deviceID := range devices {
		if targetID, ok := deviceMap[deviceID]; ok {
			devices[i] = targetID
		}
	}
	for i := range selected {
		if targetID, ok := deviceMap[selected[i].DeviceID]; ok {
			selected[i].DeviceID = targetID
		}
	}
	return nil
}
