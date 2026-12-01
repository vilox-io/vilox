package cli

import (
	"context"
	"encoding/json"
	"errors"
	"sort"

	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/errs"
)

type Diagnosis struct {
	// Status describes diagnostic completion, not whether a device is ready.
	Status       string             `json:"status"`
	Engine       json.RawMessage    `json:"engine,omitempty"`
	Devices      []contracts.Device `json:"devices"`
	DeviceChecks []DeviceDiagnosis  `json:"deviceChecks"`
	Errors       []DiagnosisFailure `json:"errors"`
	Suggestions  []string           `json:"suggestions"`
}

type DeviceDiagnosis struct {
	DeviceID            string            `json:"deviceId"`
	PlatformIdentityRef string            `json:"platformIdentityRef"`
	Readiness           *contracts.Device `json:"readiness,omitempty"`
	Preparations        json.RawMessage   `json:"preparations,omitempty"`
}

type DiagnosisFailure struct {
	Method   string            `json:"method"`
	DeviceID string            `json:"deviceId,omitempty"`
	Code     string            `json:"code"`
	Message  string            `json:"message"`
	RPC      *client.CallError `json:"rpc,omitempty"`
}

// Diagnose refreshes platform discovery and reads Engine-owned setup facts. It
// preserves readiness timestamps and bases without claiming a fresh native probe.
func Diagnose(ctx context.Context, c Caller, workspace string) (Diagnosis, error) {
	d := Diagnosis{Devices: []contracts.Device{}, DeviceChecks: []DeviceDiagnosis{}, Errors: []DiagnosisFailure{}, Suggestions: []string{}}
	var failures []error
	fail := func(method, device string, err error) {
		failure := DiagnosisFailure{Method: method, DeviceID: device, Code: errs.CodeOf(err), Message: err.Error()}
		if errors.As(err, &failure.RPC) {
			failure.Code = failure.RPC.APIError.Code
		} else if errors.Is(err, context.Canceled) {
			failure.Code = "CANCELLED"
		} else if errors.Is(err, context.DeadlineExceeded) {
			failure.Code = "TIMEOUT"
		}
		d.Errors = append(d.Errors, failure)
		failures = append(failures, err)
	}
	finish := func(status string) (Diagnosis, error) {
		err := errors.Join(failures...)
		if ctx.Err() != nil {
			status = "cancelled"
			err = errors.Join(err, ctx.Err())
		}
		d.Status = status
		sort.Strings(d.Suggestions)
		return d, err
	}
	call := func(method, ws string, params map[string]any) (json.RawMessage, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return c.Call(ctx, method, ws, params)
	}
	raw, err := call("engine.status", "", map[string]any{})
	if err != nil {
		fail("engine.status", "", err)
		return finish("failed")
	}
	d.Engine = raw
	raw, err = call("device.list", workspace, map[string]any{"refresh": true})
	if err != nil {
		fail("device.list", "", err)
		return finish("failed")
	}
	var devices []contracts.Device
	if contracts.DecodeJSON(raw, &devices) != nil || devices == nil {
		fail("device.list", "", errors.New("DEVICE_RESPONSE_INVALID"))
		return finish("failed")
	}
	d.Devices = devices
	if len(d.Devices) == 0 {
		d.Suggestions = append(d.Suggestions, "No discovered devices. Connect a device or start a simulator, then run vilox devices --refresh true.")
	}
	for index := range d.Devices {
		device := &d.Devices[index]
		// device.list already returns the same stored readiness snapshot as
		// device.readiness. Keep the report tied to this inventory refresh.
		check := DeviceDiagnosis{DeviceID: device.DeviceID, PlatformIdentityRef: device.PlatformIdentityRef, Readiness: device}
		d.DeviceChecks = append(d.DeviceChecks, check)
		if device.DeviceID == "" {
			fail("device.list", "", errors.New("DEVICE_RESPONSE_INVALID"))
			continue
		}
		if workspace == "" {
			continue
		}
		raw, err = call("device.preparations", workspace, map[string]any{"deviceId": device.DeviceID})
		if err != nil {
			fail("device.preparations", device.DeviceID, err)
			if ctx.Err() != nil {
				return finish("partial")
			}
		} else {
			d.DeviceChecks[index].Preparations = raw
		}
	}
	// Suggestions describe the reported facts; even an unresolved native
	// session is only reported, never reset, released or replayed by doctor.
	for _, device := range d.Devices {
		if device.Fenced {
			d.Suggestions = append(d.Suggestions, "Device "+device.DeviceID+" has unresolved execution ownership; inspect the original operation before recovery.")
		}
		for capability, ready := range device.Readiness {
			if ready.Status != "ready" {
				d.Suggestions = append(d.Suggestions, "Device "+device.DeviceID+" capability "+capability+" is "+ready.Status+": "+ready.Basis)
			}
		}
	}
	if len(failures) != 0 {
		return finish("partial")
	}
	return finish("complete")
}
