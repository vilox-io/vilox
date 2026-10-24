package providers

import (
	"context"
	"encoding/json"
	"errors"

	"dev.vilox/engine/internal/contracts"
)

// AppContext reads a foreground fact from the pinned native connection. It
// creates neither a screenshot nor an actionable observation or input frame.
func (p *PlatformProvider) AppContext(ctx context.Context, d contracts.Device) (string, error) {
	unconfirmed := errors.New("NATIVE_APP_CONTEXT_UNCONFIRMED")
	if p == nil || p.Registry == nil {
		return "", unconfirmed
	}
	params := contracts.NativeSessionRequest{SessionID: d.SessionID}
	if contracts.Validate("NativeSessionRequest", params) != nil {
		return "", unconfirmed
	}
	agent, err := p.Registry.Get(d)
	if err != nil {
		return "", err
	}
	var raw map[string]any
	if err = agent.Call(ctx, "app-context", params, &raw); err != nil {
		return "", err
	}
	if contracts.Validate("NativeAppContext", raw) != nil {
		return "", unconfirmed
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return "", unconfirmed
	}
	var current contracts.NativeAppContext
	if contracts.DecodeJSON(encoded, &current) != nil || current.DeviceID != d.DeviceID || current.SessionID != d.SessionID {
		return "", unconfirmed
	}
	return current.AppContext, nil
}
