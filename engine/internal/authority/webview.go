package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/webview"
	"errors"
)

func (a *Authority) SetWebViews(manager *webview.Manager) { a.WebViews = manager }

// A debugger binding grants only these tool-backed operations on the current
// native generation. It is neither a second device lease nor a native journal.
func (a *Authority) EnableWebBinding(ctx context.Context, workspace, hold string, observation contracts.Observation, binding contracts.WebBinding) error {
	if err := a.ValidateCaptureRead(ctx, workspace, hold, observation); err != nil {
		return err
	}
	h, err := a.Hold(ctx, hold, workspace)
	if err != nil {
		return err
	}
	lane := a.lane(h.DeviceID)
	lane.Lock()
	defer lane.Unlock()
	d, err := a.Device(ctx, h.DeviceID)
	if err != nil {
		return err
	}
	if d.Fenced || d.ActiveInputID != "" || d.HoldID != hold || d.Epoch != binding.Epoch || d.ProviderInstance != binding.ProviderInstance || d.DeviceID != binding.DeviceID || observation.AppContext != binding.App {
		return errors.New("WEBVIEW_BINDING_GENERATION_CHANGED")
	}
	inputs, readErr := a.Store.InputState(ctx, h.OwnerID, d.DeviceID)
	if readErr != nil {
		return readErr
	}
	if observation.InputStateHash != observedInputHash(h.OwnerID, d.DeviceID, inputs) {
		return errors.New("STALE_OBSERVATION")
	}
	if d.Capabilities == nil {
		d.Capabilities = map[string]contracts.Capability{}
	}
	for _, op := range []string{"web.click", "web.fill", "web.scroll"} {
		d.Capabilities[op] = contracts.Capability{Operation: op, Status: "available", CertaintyMode: "verified_tool_receipt", ProtocolVersion: contracts.ProtocolVersion, Basis: "App-owned debugger context verified; each action requires its own captured DOM and protocol receipt"}
	}
	return a.Store.Put(ctx, "device", d.DeviceID, "", d)
}

func (a *Authority) CloseWebDevice(ctx context.Context, workspace, owner, device string) error {
	if a.WebViews == nil {
		return nil
	}
	_, err := a.WebViews.CloseDeviceOwner(ctx, workspace, owner, device)
	lane := a.lane(device)
	lane.Lock()
	defer lane.Unlock()
	d, readErr := a.Device(ctx, device)
	if readErr != nil {
		return errors.Join(err, readErr)
	}
	if d.HoldID != "" {
		active, loadErr := a.Hold(ctx, d.HoldID, workspace)
		if loadErr != nil || active.OwnerID != owner {
			return err
		}
	}
	for _, op := range []string{"web.click", "web.fill", "web.scroll"} {
		if c, ok := d.Capabilities[op]; ok {
			c.Status = "needs_setup"
			c.Basis = "WebView owner ended; bind a new App context before DOM input"
			d.Capabilities[op] = c
		}
	}
	return errors.Join(err, a.Store.Put(ctx, "device", device, "", d))
}
