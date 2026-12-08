package ios

import (
	"context"
	"errors"

	"github.com/vilox-io/vilox/engine/contracts"
)

// Foreground ownership needs a current native App fact, not an observation.
// Read it from the same pinned connection without creating a capture or input.
func (a *iosWebViewAdapter) verifyAppContext(ctx context.Context, d contracts.Device, app string) error {
	current, err := a.provider.AppContext(ctx, d)
	if err != nil || current != app {
		return errors.New("iOS WebView target App is not foreground")
	}
	return nil
}
