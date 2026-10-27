package authority

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/webview"
	"encoding/json"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
)

func captureReadBinding(observation webview.NativeAnchor) contracts.WebBinding {
	return contracts.WebBinding{ContextID: "context", DeviceID: observation.DeviceID, App: observation.AppContext,
		TargetID: "target", URL: "https://fixture.invalid/", DocumentID: "document", RootPath: []contracts.WebRoot{},
		Epoch: observation.Epoch, SessionID: observation.SessionID, NativeAnchorID: observation.AnchorID}
}

func TestWebBindingReadDoesNotRefreshCaptureOrGrantInput(t *testing.T) {
	a, _, hold := setup(t)
	ctx := context.Background()
	observation, release, err := a.ObserveWebContext(ctx, "w", hold.HoldID, "")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	before, _ := json.Marshal(observation)
	// Test only: age the isolated Authority clock, never the observation.
	a.start = a.start.Add(-8 * time.Second)
	if err := a.EnableWebBinding(ctx, "w", hold.HoldID, observation, captureReadBinding(observation)); err != nil {
		t.Fatal("slow debugger binding was treated as native dispatch", err)
	}
	device, err := a.Device(ctx, hold.DeviceID)
	if err != nil || device.Capabilities["web.click"].Status != "available" {
		t.Fatal("verified binding capability missing", device, err)
	}
	for _, operation := range []string{"tap", "web.click"} {
		params := map[string]any{"app": observation.AppContext, "selector": map[string]any{"id": "login"}}
		if operation == "web.click" {
			params["contextId"], params["captureId"] = "context", "capture"
			params["selector"] = map[string]any{"steps": []any{map[string]any{"kind": "testId", "value": "name"}}}
		}
		if _, err := a.Input(ctx, "w", hold.HoldID, "", "expired-"+operation, operation, params, observation.AnchorID); err == nil || operation == "web.click" && err.Error() != "WEB_NATIVE_ANCHOR_STALE" {
			t.Fatal("read-only binding admitted old native/DOM input", operation, err)
		}
	}
	inputs, err := a.Inputs(ctx, hold.OwnerID)
	if err != nil || len(inputs) != 0 {
		t.Fatal("expired input reached the dispatch ledger", inputs, err)
	}
	var stored webview.NativeAnchor
	if _, err := a.Store.Get(ctx, "web_native_anchor", observation.AnchorID, &stored); err != nil {
		t.Fatal(err)
	}
	after, _ := json.Marshal(stored)
	if !bytes.Equal(before, after) {
		t.Fatal("binding fabricated a refreshed native observation")
	}
}

func TestWebBindingReadStillRejectsChangedAuthority(t *testing.T) {
	for _, condition := range []string{"epoch", "input-state", "hold", "cancelled"} {
		t.Run(condition, func(t *testing.T) {
			a, _, hold := setup(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			observation, release, err := a.ObserveWebContext(ctx, "w", hold.HoldID, "")
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			switch condition {
			case "epoch":
				device, err := a.Device(ctx, hold.DeviceID)
				if err != nil {
					t.Fatal(err)
				}
				device.Epoch = "2"
				if err := a.Store.Put(ctx, "device", device.DeviceID, "", device); err != nil {
					t.Fatal(err)
				}
			case "input-state":
				if _, err := a.Input(ctx, "w", hold.HoldID, "", "state-change", "launch", map[string]any{"app": observation.AppContext}, ""); err != nil {
					t.Fatal(err)
				}
			case "hold":
				hold.State = "released"
				if err := a.Store.Put(ctx, "hold", hold.HoldID, "w", hold); err != nil {
					t.Fatal(err)
				}
			case "cancelled":
				cancel()
			}
			if err := a.EnableWebBinding(ctx, "w", hold.HoldID, observation, captureReadBinding(observation)); err == nil {
				t.Fatal("changed authority granted a debugger binding", condition)
			}
			device, err := a.Device(context.Background(), hold.DeviceID)
			if err != nil || device.Capabilities["web.click"].Status == "available" {
				t.Fatal("failed binding published an input capability", device, err)
			}
		})
	}
}
