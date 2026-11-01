package cli

import (
	"context"
	"encoding/json"
	"errors"
	"sort"

	"dev.vilox/engine/internal/contracts"
)

type Diagnosis struct {
	Engine       json.RawMessage    `json:"engine"`
	Devices      []contracts.Device `json:"devices"`
	Preparations json.RawMessage    `json:"preparations"`
	Suggestions  []string           `json:"suggestions"`
}

// Diagnose refreshes platform discovery and reads Engine-owned setup facts. It
// preserves readiness timestamps and bases without claiming a fresh native probe.
func Diagnose(ctx context.Context, c Caller, workspace string) (Diagnosis, error) {
	d := Diagnosis{Devices: []contracts.Device{}, Suggestions: []string{}}
	raw, err := c.Call(ctx, "engine.status", "", map[string]any{})
	if err != nil {
		return d, err
	}
	d.Engine = raw
	raw, err = c.Call(ctx, "device.list", workspace, map[string]any{"refresh": true})
	if err != nil {
		return d, err
	}
	if json.Unmarshal(raw, &d.Devices) != nil {
		return d, errors.New("DEVICE_RESPONSE_INVALID")
	}
	if len(d.Devices) == 0 {
		d.Suggestions = append(d.Suggestions, "No discovered devices. Connect a device or start a simulator, then run vilox devices --refresh true.")
	}
	for _, device := range d.Devices {
		if device.Fenced {
			d.Suggestions = append(d.Suggestions, "Device "+device.DeviceID+" has unresolved execution ownership; inspect the original operation before recovery.")
		}
		for capability, ready := range device.Readiness {
			if ready.Status != "ready" {
				d.Suggestions = append(d.Suggestions, "Device "+device.DeviceID+" capability "+capability+" is "+ready.Status+"; inspect devices readiness and agent status before agent install.")
			}
		}
	}
	sort.Strings(d.Suggestions)
	raw, err = c.Call(ctx, "device.preparations", workspace, map[string]any{})
	if err != nil {
		return d, err
	}
	d.Preparations = raw
	return d, nil
}
