package netplane

import (
	"context"

	"dev.vilox/engine/internal/contracts"
)

type attemptCaptureClosureUnconfirmed struct{ cause error }

func (e *attemptCaptureClosureUnconfirmed) Error() string { return e.cause.Error() }
func (e *attemptCaptureClosureUnconfirmed) Unwrap() error { return e.cause }

func (n *Netplane) closeAttemptCapture(ctx context.Context, workspace string, endpoint contracts.NetworkAttemptEndpoint) (bool, error) {
	return false, nil
}
