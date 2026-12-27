package orchestrator

import (
	"path/filepath"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/rundir"
	"github.com/vilox-io/vilox/engine/internal/workersup"
)

// Admission facts come from the running payload and the selected inventory.
func (o *Orchestrator) runSnapshot(devices []contracts.Device) *contracts.RunSnapshot {
	snapshot := &contracts.RunSnapshot{Runtime: map[string]any{
		"version": o.RuntimeVersion, "buildId": o.RuntimeBuildID, "schemaHash": contracts.SchemaHash,
	}}
	for _, device := range devices {
		snapshot.Devices = append(snapshot.Devices, contracts.RunDeviceSnapshot{
			DeviceID: device.DeviceID, Platform: device.Platform, Kind: device.Kind, Model: device.Model,
			OSVersion: device.OSVersion, Connection: snapshotConnection(device),
		})
	}
	return snapshot
}

func cellApp(definition workersup.Definition, device contracts.Device, appID, packageID string) *contracts.RunCellApp {
	if packageID == "" {
		return nil
	}
	app := &contracts.RunCellApp{AppID: appID, PackageID: packageID}
	if artifact := declaredArtifactForApp(definition, device, packageID); artifact != "" {
		app.DeclaredArtifact = filepath.Base(artifact)
	}
	return app
}

// Older device snapshots described the workspace default, even for a secondary
// application. Only the archived registration can establish its actual target.
func (h *traceHistory) frozenCellApp(run *rundir.Run, cell rundir.CellResult) *contracts.RunCellApp {
	if cell.App != nil {
		return cell.App
	}
	switch cell.Status {
	case rundir.StatusPassed, rundir.StatusFailed, rundir.StatusUnverified, rundir.StatusUnstable:
	default:
		return nil
	}
	appID := h.appID(run, cell.CaseID)
	if appID == "" {
		return nil
	}
	device, ok := snapshotDevice(run.Plan(), cell.DeviceID)
	if !ok || device.Platform == "" || device.Kind == "" || device.Kind == "unknown" {
		return nil
	}
	reg := h.registration(run)
	if reg == nil {
		return nil
	}
	test, registered := reg.tests[cell.CaseID]
	if !registered || (test.Options.AppID != "" && test.Options.AppID != appID) {
		return nil
	}
	target := contracts.Device{Platform: device.Platform, Kind: device.Kind}
	return cellApp(workersup.Definition{Config: reg.config}, target, appID, reg.packageID(appID, target))
}

// snapshotConnection reports only the connection category the live inventory
// explicitly observed. It never exposes the carrier's debug target, which can
// be a serial number, UDID or endpoint, and it does not infer transport from
// the target's string form.
func snapshotConnection(device contracts.Device) string {
	for _, carrier := range device.Presence.Carriers {
		if carrier.State != "available" {
			continue
		}
		switch carrier.Kind {
		case "usb":
			return "usb"
		case "network", "wifi":
			return "network"
		case "local":
			return "local"
		}
	}
	if device.Kind == "simulator" {
		return "local"
	}
	return ""
}
