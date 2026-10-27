package authority

import (
	"context"
	"dev.vilox/engine/internal/providers"
	"errors"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

func TestInputPreparationRefusalIsExplicitWithoutAdmissionOrNativeDispatch(t *testing.T) {
	for _, reason := range []string{"busy", "missing", "expired", "history"} {
		t.Run(reason, func(t *testing.T) {
			a, provider, hold := setup(t)
			ctx := context.Background()
			obs, err := a.Observe(ctx, "w", hold.HoldID, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
			if err != nil {
				t.Fatal(err)
			}
			obsID, code := obs.ObsID, "STALE_OBSERVATION"
			switch reason {
			case "busy":
				device, err := a.Device(ctx, hold.DeviceID)
				if err != nil {
					t.Fatal(err)
				}
				device.ActiveInputID = "another-input"
				if err = a.Store.Put(ctx, "device", device.DeviceID, "", device); err != nil {
					t.Fatal(err)
				}
				code = "DEVICE_BUSY"
			case "missing":
				obsID, code = "", "OBSERVATION_REQUIRED"
			case "expired":
				obs.StudioMonotonicEnd = "-6000000000"
			case "history":
				obs.InputStateHash = "obsolete-input-history"
			}
			if err = a.Store.Put(ctx, "observation", obs.ObsID, "w", obs); err != nil {
				t.Fatal(err)
			}
			input, err := a.Input(ctx, "w", hold.HoldID, "", "refused", "tap",
				map[string]any{"app": "dev.vilox.fixture", "selector": map[string]any{"id": "login"}}, obsID)
			var failure *Error
			if !errors.As(err, &failure) || failure.Code != code || !failure.NotAdmitted ||
				failure.Settlement != "not_sent" || failure.InputID != "refused" || input.InputID != "" {
				t.Fatal("refusal lost exact pre-admission facts", input, err)
			}
			var persisted contracts.NativeInput
			if _, err = a.Store.Get(ctx, "input", "refused", &persisted); !errors.Is(err, store.ErrNotFound) {
				t.Fatal("preparation refusal wrote an input", persisted, err)
			}
			if commands := provider.Commands(); len(commands) != 0 {

				t.Fatal("unexpected native dispatch count", commands)

			}
		})
	}
}
