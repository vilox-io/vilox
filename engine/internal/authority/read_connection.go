package authority

import (
	"context"
	"errors"
	"time"

	"dev.vilox/engine/internal/contracts"
)

// Action/scroll preflight owns the same native lane as a capture, including SDK
// settlement after cancellation. It releases that lane before finishAct takes
// the input turn; the fact remains bound to this scope's owner and input state.
func (s *nativeScope) readAppContext(ctx context.Context) (string, error) {
	leave, err := s.authority.nativeTurn(ctx, s.device.DeviceID)
	if err != nil {
		return "", err
	}
	defer leave()
	if _, err = s.candidateState(ctx, time.Time{}); err != nil {
		return "", err
	}
	provider := s.authority.providers[s.device.Platform]
	if provider == nil {
		return "", errors.New("PROVIDER_UNAVAILABLE")
	}
	app, err := readOwnedNative(ctx, s.authority, s.workspace, s.hold, s.device, s.attempt, "app-context", func(ctx context.Context, d contracts.Device) (string, error) {
		return provider.AppContext(ctx, d)
	})
	if err != nil {
		return "", err
	}
	if _, err = s.candidateState(ctx, time.Now()); err != nil {
		return "", err
	}
	return app, nil
}
