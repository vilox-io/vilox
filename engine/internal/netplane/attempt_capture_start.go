package netplane

import (
	"context"

	"dev.vilox/engine/internal/contracts"
)

func (n *Netplane) closeAttemptCapture(ctx context.Context, workspace string, endpoint contracts.NetworkAttemptEndpoint) (bool, error) {
	return false, nil
}
