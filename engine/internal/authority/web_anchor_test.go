package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
	"testing"
	"time"
)

// Only platform AppContext/capture endpoints are doubles. Authority ownership,
// input generation, evidence and source admission execute their real code.
type contextOnlyProvider struct {
	providers.Provider
	contextCalls, treeCalls int
	contextHook             func() error
}

func (p *contextOnlyProvider) AppContext(ctx context.Context, d contracts.Device) (string, error) {
	p.contextCalls++
	if p.contextHook != nil {
		if err := p.contextHook(); err != nil {
			return "", err
		}
	}
	return p.Provider.AppContext(ctx, d)
}
func (p *contextOnlyProvider) Observe(context.Context, contracts.Device, contracts.ObservationProjection, providers.CaptureOptions) (providers.RawObservation, error) {
	p.treeCalls++
	return providers.RawObservation{}, errors.New("native hierarchy intentionally unavailable")
}
func TestWebContextAcquisitionDoesNotCaptureNativeHierarchy(t *testing.T) {
	a, p, h := setup(t)
	ctx := context.Background()
	port := &contextOnlyProvider{Provider: p}
	a.providers["android"] = port
	anchor, release, err := a.ObserveWebContext(ctx, "w", h.HoldID, "")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if anchor.AnchorID == "" || anchor.EvidenceRef == "" || port.contextCalls != 1 || port.treeCalls != 0 {
		t.Fatal(anchor, port.contextCalls, port.treeCalls)
	}
	observations, err := a.Store.List(ctx, "observation", "w")
	if err != nil || len(observations) != 0 {
		t.Fatal("App context masqueraded as native observation", observations, err)
	}
	if _, err := a.Observe(ctx, "w", h.HoldID, contracts.ObserveTree, providers.CaptureOptions{}); err == nil || port.treeCalls != 1 {
		t.Fatal("native tree request escaped its own source", err, port.treeCalls)
	}
}
func TestWebContextReadRejectsInputGenerationChangingDuringPlatformRead(t *testing.T) {
	a, p, h := setup(t)
	ctx := context.Background()
	port := &contextOnlyProvider{Provider: p}
	a.providers["android"] = port
	port.contextHook = func() error {
		return a.Store.Put(ctx, "input", "concurrent-fixture", "w", contracts.NativeInput{InputID: "concurrent-fixture", OwnerID: h.OwnerID, DeviceID: h.DeviceID, Settlement: "settled_ok"})
	}
	_, release, err := a.ObserveWebContext(ctx, "w", h.HoldID, "")
	if release != nil {
		release()
	}
	if err == nil {
		t.Fatal("changing input generation published an anchor")
	}
	anchors, err := a.Store.List(ctx, "web_native_anchor", "w")
	if err != nil || len(anchors) != 0 {
		t.Fatal(anchors, err)
	}
}
func TestWebAnchorAdmissionRejectsStaleOrDifferentContextWithoutDispatch(t *testing.T) {
	for _, bad := range []string{"device", "hold", "owner", "epoch", "session", "connection", "generation", "age", "app", "missing"} {
		t.Run(bad, func(t *testing.T) {
			a, _, h := setup(t)
			ctx := context.Background()
			anchor, release, err := a.ObserveWebContext(ctx, "w", h.HoldID, "")
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			binding := captureReadBinding(anchor)
			if err := a.EnableWebBinding(ctx, "w", h.HoldID, anchor, binding); err != nil {
				t.Fatal(err)
			}
			switch bad {
			case "device":
				anchor.DeviceID = "other"
			case "hold":
				anchor.HoldID = "other"
			case "owner":
				anchor.OwnerID = "other"
			case "epoch":
				anchor.Epoch = "other"
			case "session":
				anchor.SessionID = "other"
			case "connection":
				anchor.Origin.ConnectionHash = "other"
			case "generation":
				anchor.InputStateHash = "other"
			case "age":
				a.start = a.start.Add(-8 * time.Second)
			case "app":
				anchor.AppContext = "other.app"
			}
			if err := a.Store.Put(ctx, "web_native_anchor", anchor.AnchorID, "w", anchor); err != nil {
				t.Fatal(err)
			}
			ref := anchor.AnchorID
			if bad == "missing" {
				ref = ""
			}
			params := map[string]any{"app": "dev.vilox.fixture", "contextId": "context", "captureId": "capture", "selector": map[string]any{"steps": []any{map[string]any{"kind": "testId", "value": "subject"}}}}
			if _, err := a.Input(ctx, "w", h.HoldID, "", "rejected", "web.click", params, ref); err == nil {
				t.Fatal("invalid anchor admitted DOM work", bad)
			}
			inputs, err := a.Inputs(ctx, h.OwnerID)
			if err != nil || len(inputs) != 0 {
				t.Fatal("rejection reached dispatch ledger", inputs, err)
			}
		})
	}
}
