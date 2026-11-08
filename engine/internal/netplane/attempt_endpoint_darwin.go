package netplane

import (
	"context"
	"net"
	"syscall"
)

func listenAttemptEndpoint(ctx context.Context, address string) (net.Listener, error) {
	config := net.ListenConfig{Control: func(_, _ string, socket syscall.RawConn) error {
		var optionErr error
		err := socket.Control(func(fd uintptr) {
			// Darwin permits a specific-address listener to shadow a wildcard
			// listener when both use SO_REUSEADDR. An attempt must not take a
			// backend's occupied port and route backend requests into itself.
			optionErr = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 0)
		})
		if err != nil {
			return err
		}
		return optionErr
	}}
	return config.Listen(ctx, "tcp", address)
}
