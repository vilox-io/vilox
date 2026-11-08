//go:build !darwin

package netplane

import (
	"context"
	"net"
)

func listenAttemptEndpoint(ctx context.Context, address string) (net.Listener, error) {
	return (&net.ListenConfig{}).Listen(ctx, "tcp", address)
}
