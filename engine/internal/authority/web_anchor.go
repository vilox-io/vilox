package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/executiontrace"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/webview"
	"errors"
	"time"
)

// ObserveWebContext reads the foreground App, not a native target tree. The
// native lane and input generation bound this fact to the original owner while
// the browser independently verifies its actual process and DOM document.
func (a *Authority) ObserveWebContext(ctx context.Context, workspace, hold, attempt string) (webview.NativeAnchor, func(), error) {
	s, err := a.nativeScope(ctx, workspace, hold, attempt)
	if err != nil {
		return webview.NativeAnchor{}, nil, err
	}
	ctx = executiontrace.Bind(ctx, attempt, s.device.DeviceID)
	defer executiontrace.Stage(ctx, "web.native_context")()
	leave, err := a.nativeTurn(ctx, s.device.DeviceID)
	if err != nil {
		return webview.NativeAnchor{}, nil, err
	}
	defer leave()
	if _, err = s.candidateState(ctx, time.Time{}); err != nil {
		return webview.NativeAnchor{}, nil, err
	}
	app, err := readOwnedNative(ctx, a, workspace, s.hold, s.device, s.attempt, "app-context", func(ctx context.Context, d contracts.Device) (string, error) {
		return a.providers[d.Platform].AppContext(ctx, d)
	})
	if err != nil {
		return webview.NativeAnchor{}, nil, err
	}
	if _, err = s.candidateState(ctx, time.Now()); err != nil {
		return webview.NativeAnchor{}, nil, err
	}
	anchor := webview.NativeAnchor{AnchorID: store.ID("web_anchor"), WorkspaceID: workspace, HoldID: hold, OwnerID: s.hold.OwnerID, DeviceID: s.device.DeviceID, Epoch: s.device.Epoch, SessionID: s.device.SessionID, AppContext: app, Origin: observationOrigin(s.device, hold), StudioInstanceID: a.studioInstance, StudioMonotonicEnd: time.Since(a.start).Nanoseconds(), InputStateHash: observedInputHash(s.hold.OwnerID, s.device.DeviceID, s.inputs)}
	item, release, err := a.Evidence.PutPinned(ctx, workspace, "native-app-context", evidence.JSON(anchor))
	if err != nil {
		return anchor, nil, err
	}
	anchor.EvidenceRef = item.EvidenceID
	if err = a.Store.Put(ctx, "web_native_anchor", anchor.AnchorID, workspace, anchor); err != nil {
		release()
		return anchor, nil, err
	}
	return anchor, release, nil
}

func (a *Authority) webAnchorCurrent(anchor webview.NativeAnchor, h contracts.Hold, d contracts.Device, inputs store.InputState) error {
	if anchor.AnchorID == "" || anchor.WorkspaceID != h.WorkspaceID || anchor.HoldID != h.HoldID || anchor.OwnerID != h.OwnerID || anchor.DeviceID != d.DeviceID || anchor.Epoch != d.Epoch || anchor.SessionID != d.SessionID || anchor.StudioInstanceID != a.studioInstance || anchor.StudioMonotonicEnd < 0 || anchor.Origin != observationOrigin(d, h.HoldID) || anchor.EvidenceRef == "" || anchor.InputStateHash != observedInputHash(h.OwnerID, d.DeviceID, inputs) || inputs.Pending || d.ActiveInputID != "" || d.Fenced || d.HoldID != h.HoldID || h.Epoch != d.Epoch || h.State != "active" {
		return errors.New("WEB_NATIVE_ANCHOR_STALE")
	}
	return nil
}

// A native anchor binds DOM work to a control/input generation, not a timed
// native target lease. The WebView manager verifies the current App owner and
// the renderer revalidates the captured document, node and state before input.
// Debugger latency alone neither changes these facts nor renews the anchor.
func (a *Authority) ValidateWebAnchorRead(ctx context.Context, workspace, hold string, anchor webview.NativeAnchor) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	h, err := a.Hold(ctx, hold, workspace)
	if err != nil {
		return err
	}
	if _, err = a.inputPolicy(ctx, workspace, "", h); err != nil {
		return err
	}
	lane := a.lane(h.DeviceID)
	lane.Lock()
	defer lane.Unlock()
	h, err = a.Hold(ctx, hold, workspace)
	if err != nil {
		return err
	}
	d, err := a.Device(ctx, h.DeviceID)
	if err != nil {
		return err
	}
	inputs, err := a.Store.InputState(ctx, h.OwnerID, d.DeviceID)
	if err != nil {
		return err
	}
	return a.webAnchorCurrent(anchor, h, d, inputs)
}
