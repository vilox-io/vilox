package orchestrator

import (
	"path/filepath"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/workersup"
)

// Admission facts come from the running payload and the selected inventory.
func (o *Orchestrator) runSnapshot(devices []contracts.Device, definition workersup.Definition) *contracts.RunSnapshot {
	snapshot := &contracts.RunSnapshot{Runtime: map[string]any{
		"version": o.RuntimeVersion, "buildId": o.RuntimeBuildID, "schemaHash": contracts.SchemaHash,
	}}
	for _, device := range devices {
		app := map[string]any{}
		if id := frozenApp(definition, device.Platform, device.Kind); id != "" {
			app["id"] = id
		}
		if artifact := declaredArtifact(definition, device); artifact != "" {
			app["declaredArtifact"] = filepath.Base(artifact)
		}
		snapshot.Devices = append(snapshot.Devices, contracts.RunDeviceSnapshot{
			DeviceID: device.DeviceID, Platform: device.Platform, Kind: device.Kind, Model: device.Model,
			OSVersion: device.OSVersion, Connection: snapshotConnection(device), App: app,
		})
	}
	return snapshot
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
