package ios

import (
	"context"
	"encoding/json"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/webview"
)

// Foreground ownership needs a current native App fact, not an observation.
// Read it from the same pinned connection without creating a capture or input.
func (a *iosWebViewAdapter) verifyAppContext(ctx context.Context, d contracts.Device, app string) error {
	unconfirmed := errors.New("IOS_WEBVIEW_FOREGROUND_UNCONFIRMED")
	if a == nil || a.provider == nil || a.provider.PlatformProvider == nil || a.provider.Registry == nil || !webview.ValidApp(app) {
		return unconfirmed
	}
	params := contracts.NativeAppContextParams{ControllerBinding: d.ControllerBinding, Epoch: d.Epoch}
	if contracts.Validate("NativeAppContextParams", params) != nil {
		return unconfirmed
	}
	agent, err := a.provider.Registry.Get(d)
	if err != nil {
		return unconfirmed
	}
	var raw map[string]any
	if agent.Call(ctx, "app-context", params, &raw) != nil || contracts.Validate("NativeAppContext", raw) != nil {
		return unconfirmed
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return unconfirmed
	}
	var current contracts.NativeAppContext
	if contracts.DecodeJSON(encoded, &current) != nil || current.DeviceID != d.DeviceID || current.ControllerBinding != d.ControllerBinding ||
		current.ProviderInstance != d.ProviderInstance || current.JournalInstanceID != d.JournalInstanceID || current.Epoch != d.Epoch || current.AppContext != app {
		return unconfirmed
	}
	return nil
}
