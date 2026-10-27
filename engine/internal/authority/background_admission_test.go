package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/testsupport/device"
	"testing"
)

type captureRequiredProvider struct{ *testdevice.Provider }

func (p captureRequiredProvider) Execute(ctx context.Context, d contracts.Device, command contracts.NativeCommand) (contracts.NativeExecutionReply, error) {
	if command.Operation == "background" && (command.Observation.CaptureSeq == "" || command.Observation.SessionID != command.SessionID) {
		return contracts.NativeExecutionReply{}, &Error{Code: "NATIVE_CAPTURE_REQUIRED"}
	}
	return p.Provider.Execute(ctx, d, command)
}

func TestBackgroundUsesTheSameObservationAdmissionAsScreenInputs(t *testing.T) {
	a, provider, hold := setup(t)
	ctx := context.Background()
	device, err := a.Device(ctx, hold.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	device.Capabilities["background"] = contracts.Capability{Operation: "background", Status: "available", CertaintyMode: "native_rpc"}
	if err = a.Store.Put(ctx, "device", device.DeviceID, "", device); err != nil {
		t.Fatal(err)
	}
	a.providers[device.Platform] = captureRequiredProvider{provider}
	params := map[string]any{"app": "dev.vilox.fixture", "durationMs": 1}
	if _, err = a.Input(ctx, "w", hold.HoldID, "", "missing", "background", params, ""); err == nil || err.Error() != "OBSERVATION_REQUIRED" {
		t.Fatal("screen lifecycle action bypassed capture admission", err)
	}
	observation, err := a.Observe(ctx, "w", hold.HoldID, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
	if err != nil {
		t.Fatal(err)
	}
	input, err := a.Input(ctx, "w", hold.HoldID, "", "background", "background", params, observation.ObsID)
	if err != nil || input.Settlement != "settled_ok" {
		t.Fatal("native executor did not receive the admitted capture", input.Settlement, err)
	}
}
