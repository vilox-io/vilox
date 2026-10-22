package authority

import (
	"context"
	"errors"
)

// Observation diagnostics identify a controlled Engine stage. Native errors may
// contain App content or transport details and must not become report messages.
type observationError struct {
	code  string
	cause error
}

func (e *observationError) Error() string { return e.code }
func (e *observationError) Unwrap() error { return e.cause }

func ObservationFailureCode(err error) string {
	if errors.Is(err, context.Canceled) {
		return "OBSERVATION_CANCELLED"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "OBSERVATION_TIMEOUT"
	}
	var failure *observationError
	if errors.As(err, &failure) {
		return failure.code
	}
	return "OBSERVATION_UNAVAILABLE"
}
