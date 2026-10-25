package authority

import (
	"context"
	"errors"
	"log/slog"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

// readNativeCapture discards only captures which the native decoder proves
// changed during collection. Observation and property reads share this bounded
// rule; it never retries transport failures, invalid facts, or native input.
func readNativeCapture[T any](ctx context.Context, a *Authority, workspace, hold string, d contracts.Device, method string, read func() (T, error)) (T, error) {
	var zero T
	for attempt := 1; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return zero, &observationError{"OBSERVATION_NATIVE_CAPTURE_FAILED", err}
		}
		value, err := read()
		if ctx.Err() != nil {
			return zero, &observationError{"OBSERVATION_NATIVE_CAPTURE_FAILED", ctx.Err()}
		}
		if err == nil {
			return value, nil
		}
		code := providers.NativeReadFailureCode(err)
		if code != "NATIVE_OBSERVATION_CAPTURE_CHANGED" {
			var failure *observationError
			if errors.As(err, &failure) {
				return zero, err
			}
			slog.WarnContext(ctx, "Native observation read failed", "deviceId", d.DeviceID, "method", method, "nativeCode", code, "error", err, "cause", errors.Unwrap(err))
			return zero, &observationError{"OBSERVATION_NATIVE_CAPTURE_FAILED", err}
		}
		if eventErr := a.Store.BatchEvents(ctx, nil, "observation.capture_invalidated", hold, map[string]any{
			"holdId": hold, "deviceId": d.DeviceID, "code": code, "attempt": attempt,
			"maxAttempts": contracts.ObservationCaptureAttempts,
		}, []string{workspace}); eventErr != nil {
			return zero, eventErr
		}
		if attempt == contracts.ObservationCaptureAttempts {
			return zero, &observationError{"OBSERVATION_CAPTURE_CHANGED", err}
		}
	}
}
