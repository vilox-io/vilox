package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"errors"
	"testing"
)

type requestRefusalProvider struct {
	providers.Provider
	mutate func(*providers.NativeInputRejectedError)
	calls  int
}

func (p *requestRefusalProvider) Input(_ context.Context, _ contracts.Device, command contracts.NativeCommand) (contracts.Receipt, error) {
	p.calls++
	failure := &providers.NativeInputRejectedError{Rejection: contracts.NativeInputRejection{Code: "NATIVE_INPUT_NOT_ADMITTED", Method: "input", InputID: command.InputID, PayloadHash: command.PayloadHash, ControllerBinding: command.ControllerBinding, Epoch: command.Epoch, ProviderInstance: command.ProviderInstance, JournalInstanceID: command.JournalInstanceID, Operation: command.Operation}}
	if p.mutate != nil {
		p.mutate(failure)
	}
	return contracts.Receipt{}, failure
}

func TestNativeRequestRefusalPersistsProofAndReleasesOnlyItsInput(t *testing.T) {
	for _, mode := range []string{"exact", "wrong_identity", "commit_failure"} {
		t.Run(mode, func(t *testing.T) {
			a, base, hold := setup(t)
			provider := &requestRefusalProvider{Provider: base}
			if mode == "wrong_identity" {
				provider.mutate = func(failure *providers.NativeInputRejectedError) { failure.Rejection.ProviderInstance = "different" }
			}
			a.providers[base.Platform()] = provider
			ctx := context.Background()
			observation, err := a.Observe(ctx, "w", hold.HoldID)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "commit_failure" {
				_, err = a.Store.DB.ExecContext(ctx, `CREATE TRIGGER fail_refusal BEFORE INSERT ON events WHEN NEW.kind='input.rejected' BEGIN SELECT RAISE(ABORT,'injected rejection commit failure'); END;`)
				if err != nil {
					t.Fatal(err)
				}
			}
			params := map[string]any{"app": observation.AppContext, "selector": map[string]any{"id": "login"}}
			input, err := a.Input(ctx, "w", hold.HoldID, "", "native-refusal", "tap", params, observation.ObsID)
			device, deviceErr := a.Device(ctx, hold.DeviceID)
			if deviceErr != nil {
				t.Fatal(deviceErr)
			}
			if mode != "exact" {
				var failure *Error
				if !errors.As(err, &failure) || failure.Code != "INPUT_UNCERTAIN" || device.ActiveInputID != input.InputID || !device.Fenced || input.RequestRejection.InputID != "" {
					t.Fatal("unproven or undurable refusal released input", input, device, err)
				}
				return
			}
			if err != nil || input.Settlement != "rejected_before_effect" || input.RequestRejection.InputID != input.InputID || input.Receipt.InputID != "" || input.Receipt.Source != "" || device.ActiveInputID != "" || device.Fenced {
				t.Fatal("refusal lost its proof or manufactured settlement receipt", input, device, err)
			}
			var persisted contracts.NativeInput
			if _, err := a.Store.Get(ctx, "input", input.InputID, &persisted); err != nil || persisted.RequestRejection.InputID != input.InputID {
				t.Fatal(persisted, err)
			}
			again, err := a.Input(ctx, "w", hold.HoldID, "", "native-refusal", "tap", params, observation.ObsID)
			if err != nil || again.Settlement != input.Settlement || provider.calls != 1 {
				t.Fatal("refused input query dispatched again", again, provider.calls, err)
			}
			proof, err := base.Journal(ctx, contracts.Device{})
			if err != nil || len(proof.Entries) != 0 {
				t.Fatal("refused input appeared in device journal", proof, err)
			}
		})
	}
}

func TestRequestRefusalCannotReleaseAnotherUnknownInput(t *testing.T) {
	a, _, hold := setup(t)
	ctx := context.Background()
	device, err := a.Device(ctx, hold.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	device.ActiveInputID = "existing-unknown"
	if err := a.Store.Put(ctx, "device", device.DeviceID, "", device); err != nil {
		t.Fatal(err)
	}
	input := contracts.NativeInput{InputID: "new", DeviceID: device.DeviceID, Settlement: "unknown_maybe_dispatched"}
	if err := a.Store.Put(ctx, "input", input.InputID, "w", input); err != nil {
		t.Fatal(err)
	}
	lane := a.lane(device.DeviceID)
	lane.Lock()
	_, err = a.settleRequestRejectionLocked("w", input, device, contracts.NativeInputRejection{})
	lane.Unlock()
	if err == nil {
		t.Fatal("a different unknown input was released")
	}
	current, err := a.Device(ctx, device.DeviceID)
	if err != nil || current.ActiveInputID != "existing-unknown" {
		t.Fatal(current, err)
	}
	var saved contracts.NativeInput
	if _, err := a.Store.Get(ctx, "input", input.InputID, &saved); errors.Is(err, store.ErrNotFound) || saved.Settlement == "rejected_before_effect" {
		t.Fatal(saved, err)
	}
}
