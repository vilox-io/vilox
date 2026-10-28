package providers

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
)

// AppContext reads a foreground fact from the pinned native connection. It
// creates neither a screenshot nor an actionable observation or input frame.
func (p *PlatformProvider) AppContext(ctx context.Context, d contracts.Device) (string, error) {
	if p == nil || p.Registry == nil {
		return "", errors.New("NATIVE_APP_CONTEXT_UNCONFIRMED")
	}
	agent, err := p.Registry.Get(d)
	if err != nil {
		return "", err
	}
	return readAppContext(ctx, agent, d)
}

func readAppContext(ctx context.Context, agent *Agent, d contracts.Device) (string, error) {
	unconfirmed := errors.New("NATIVE_APP_CONTEXT_UNCONFIRMED")
	params := contracts.NativeSessionRequest{SessionID: d.SessionID}
	if contracts.Validate("NativeSessionRequest", params) != nil {
		return "", unconfirmed
	}
	var current contracts.NativeAppContext
	if err := agent.Call(ctx, "app-context", params, &current); err != nil {
		return "", err
	}
	// Agent.Call validates and decodes the native wire shape exactly once.
	if current.DeviceID != d.DeviceID || current.SessionID != d.SessionID {
		return "", unconfirmed
	}
	return current.AppContext, nil
}
