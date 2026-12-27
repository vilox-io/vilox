package authority

import (
	"context"
	"errors"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/webview"
)

// WithAgentWeb holds the device exclusively for fn and binds the callback to
// the live foreground app and prepared native session. Native sequence
// allocation stays with the caller inside fn.
func (a *Authority) WithAgentWeb(ctx context.Context, workspace, owner, deviceID, app string, fn func(contracts.Device, webview.NativeAnchor) error) error {
	if workspace == "" || owner == "" || deviceID == "" || app == "" {
		return errors.New("WEBVIEW_ENGINE_SCOPE_REQUIRED")
	}
	release, err := a.AcquireOperation(deviceID, owner)
	if err != nil {
		return err
	}
	defer release()

	device, err := a.LiveDevice(ctx, deviceID)
	if err != nil {
		return err
	}
	provider := a.providers[device.Platform]
	var foreground string
	if device.Platform == "ios" {
		if scoped, ok := provider.(interface {
			FollowForegroundAppContext(context.Context, contracts.Device) (string, error)
		}); ok {
			foreground, err = scoped.FollowForegroundAppContext(ctx, device)
		} else {
			foreground, err = provider.AppContext(ctx, device)
		}
	} else {
		foreground, err = provider.AppContext(ctx, device)
	}
	if err != nil {
		return err
	}
	if foreground != app {
		return errors.New("AGENT_APP_CHANGED")
	}

	anchor := webview.NativeAnchor{
		AnchorID:    owner,
		WorkspaceID: workspace,
		HoldID:      owner,
		OwnerID:     owner,
		DeviceID:    device.DeviceID,
		Epoch:       device.Epoch,
		SessionID:   device.SessionID,
		AppContext:  foreground,
	}
	return fn(device, anchor)
}
