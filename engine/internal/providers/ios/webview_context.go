package ios

import (
	"context"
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
	current, err := a.provider.AppContext(ctx, d)
	if err != nil || current != app {
		return unconfirmed
	}
	return nil
}
