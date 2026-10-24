package authority

import (
	"context"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

// A read may be repeated after reconnecting the same executor session. It keeps
// the original caller budget and never adopts another source's retained nodes.
func readConnected[T any](ctx context.Context, a *Authority, workspace string, d contracts.Device, read func(context.Context, contracts.Device) (T, error)) (T, error) {
	value, err := read(ctx, d)
	if err == nil || ctx.Err() != nil || providers.NativeReadFailureCode(err) != "NATIVE_OBSERVATION_TRANSPORT_FAILED" {
		return value, err
	}
	attached, reconnectErr := a.Reattach(ctx, workspace, d)
	if reconnectErr != nil {
		return value, &observationError{"OBSERVATION_CONNECTION_INTERRUPTED", reconnectErr}
	}
	value, err = read(ctx, attached)
	if providers.NativeReadFailureCode(err) == "NATIVE_OBSERVATION_TRANSPORT_FAILED" {
		return value, &observationError{"OBSERVATION_CONNECTION_INTERRUPTED", err}
	}
	return value, err
}
