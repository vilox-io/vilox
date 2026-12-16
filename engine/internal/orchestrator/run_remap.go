package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"sort"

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

	selectedDevices := make(map[string]struct{}, len(devices)+len(selected))
	for _, deviceID := range devices {
		selectedDevices[deviceID] = struct{}{}
	}
	for _, cell := range selected {
		selectedDevices[cell.DeviceID] = struct{}{}
	}

	sources := make([]string, 0, len(deviceMap))
	for sourceID := range deviceMap {
		sources = append(sources, sourceID)
	}
	sort.Strings(sources)
	for _, sourceID := range sources {
		targetID := deviceMap[sourceID]
		if sourceID == "" || targetID == "" {
			return errors.New("RUN_DEVICE_MAP_INVALID")
		}
		if _, ok := selectedDevices[sourceID]; !ok {
			return fmt.Errorf("RUN_DEVICE_MAP_SOURCE_NOT_SELECTED: %s", sourceID)
		}
	}

	if plan.Snapshot == nil {
		return errors.New("RUN_DEVICE_MAP_SNAPSHOT_MISSING")
	}
	snapshotDevices := make(map[string]contracts.RunDeviceSnapshot, len(plan.Snapshot.Devices))
	for _, device := range plan.Snapshot.Devices {
		snapshotDevices[device.DeviceID] = device
	}
	for _, sourceID := range sources {
		if _, ok := snapshotDevices[sourceID]; !ok {
			return fmt.Errorf("RUN_DEVICE_MAP_SNAPSHOT_MISSING: %s", sourceID)
		}
	}

	scope := make([]string, 0, len(selectedDevices))
	for deviceID := range selectedDevices {
		scope = append(scope, deviceID)
	}
	sort.Strings(scope)
	resultingDevices := make(map[string]struct{}, len(scope))
	for _, deviceID := range scope {
		mappedID := deviceID
		if targetID, ok := deviceMap[deviceID]; ok {
			mappedID = targetID
		}
		if _, exists := resultingDevices[mappedID]; exists {
			return fmt.Errorf("RUN_DEVICE_MAP_CONFLICT: %s", mappedID)
		}
		resultingDevices[mappedID] = struct{}{}
	}

	if o == nil || o.Authority == nil {
		return errors.New("RUN_DEVICE_MAP_AUTHORITY_UNAVAILABLE")
	}
	for _, sourceID := range sources {
		targetID := deviceMap[sourceID]
		original := snapshotDevices[sourceID]
		live, err := o.Authority.LiveDevice(ctx, targetID)
		if err != nil {
			return err
		}
		if live.Platform != original.Platform {
			return fmt.Errorf(
				"RUN_DEVICE_MAP_PLATFORM_MISMATCH: %s (%s) -> %s (%s)",
				sourceID, original.Platform, targetID, live.Platform,
			)
		}
		if live.Kind != original.Kind {
			return fmt.Errorf(
				"RUN_DEVICE_MAP_KIND_MISMATCH: %s (%s) -> %s (%s)",
				sourceID, original.Kind, targetID, live.Kind,
			)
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
