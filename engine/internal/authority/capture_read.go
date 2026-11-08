package authority

import (
	"context"
	"errors"
	"log/slog"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

// readNativeCapture discards only captures which the native decoder proves
// changed during collection. A caller deadline owns the resampling window;
// without one, observation and property reads remain one-shot snapshots.
// It never retries transport failures, invalid facts, or native input.
func readNativeCapture[T any](ctx context.Context, a *Authority, workspace, hold string, d contracts.Device, method string, read func() (T, error)) (T, error) {
	var zero T
	_, bounded := ctx.Deadline()
	var invalidated error
	for attempt := 1; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return zero, &observationError{"OBSERVATION_NATIVE_CAPTURE_FAILED", errors.Join(err, context.Cause(ctx), invalidated)}
		}
		value, err := read()
		if ctx.Err() != nil {
			return zero, &observationError{"OBSERVATION_NATIVE_CAPTURE_FAILED", errors.Join(ctx.Err(), context.Cause(ctx), err, invalidated)}
		}
		if err == nil {
			return value, nil
		}
		code := providers.NativeReadFailureCode(err)
		if code != "NATIVE_OBSERVATION_CAPTURE_CHANGED" {
			var failure *observationError
			if errors.As(err, &failure) {
				return zero, errors.Join(err, invalidated)
			}
			slog.WarnContext(ctx, "Native observation read failed", "deviceId", d.DeviceID, "method", method, "nativeCode", code, "error", err, "causes", providers.FailureCauses(err))
			return zero, &observationError{"OBSERVATION_NATIVE_CAPTURE_FAILED", errors.Join(err, invalidated)}
		}
		if eventErr := a.Store.BatchEvents(ctx, nil, "observation.capture_invalidated", hold, map[string]any{
			"holdId": hold, "deviceId": d.DeviceID, "code": code, "attempt": attempt,
		}, []string{workspace}); eventErr != nil {
			return zero, eventErr
		}
		if !bounded {
			return zero, &observationError{"OBSERVATION_CAPTURE_CHANGED", err}
		}
		// An invalidated sample cannot become a pure predicate deadline based
		// on an earlier completed sample if no new valid capture arrives.
		invalidated = err
	}
}
