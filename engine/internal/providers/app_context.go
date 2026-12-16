package providers

import (
	"context"
	"errors"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
)

// AppContext reads a foreground fact from the pinned native connection. It
// creates neither a screenshot nor an actionable observation or input frame.
func (p *PlatformProvider) AppContext(ctx context.Context, d contracts.Device) (string, error) {
	if p == nil || p.Registry == nil {
		return "", errors.New("native control registry unavailable")
	}
	agent, err := p.Registry.Get(d)
	if err != nil {
		return "", err
	}
	return readAppContext(ctx, agent, d)
}

func readAppContext(ctx context.Context, agent *Agent, d contracts.Device) (string, error) {
	return readAppContextScope(ctx, agent, d, false)
}

func readAppContextScope(ctx context.Context, agent *Agent, d contracts.Device, followForeground bool) (string, error) {
	params := contracts.NativeSessionRequest{SessionID: d.SessionID, FollowForeground: followForeground}
	if contracts.Validate("NativeSessionRequest", params) != nil {
		return "", errors.New("invalid native app-context request")
	}
	// The foreground window may be replaced while its owner is being read.
	// Settle only observation conflicts on the same session, before any input.
	deadline := time.Now().Add(ObserveSettleWindow)
	var current contracts.NativeAppContext
	for {
		err := agent.Call(ctx, "app-context", params, &current)
		if err == nil {
			break
		}
		if err := SettleObservationConflict(ctx, deadline, err); err != nil {
			return "", err
		}
	}
	// Agent.Call validates and decodes the native wire shape exactly once.
	if current.DeviceID != d.DeviceID || current.SessionID != d.SessionID {
		return "", errors.New("native app-context response does not match the prepared device")
	}
	return current.AppContext, nil
}
