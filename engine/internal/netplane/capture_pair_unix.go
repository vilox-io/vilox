//go:build darwin || linux

package netplane

import (
	"errors"
	"net"
	"os"
	"syscall"
)

// Socketpair provides real half-close/deadline semantics without exposing an
// unauthenticated loopback listener or inventing a device source address.
func captureSocketPair() (net.Conn, net.Conn, error) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		return nil, nil, err
	}
	left, right := os.NewFile(uintptr(fds[0]), "capture-proxy"), os.NewFile(uintptr(fds[1]), "capture-ingress")
	a, aerr := net.FileConn(left)
	b, berr := net.FileConn(right)
	err = errors.Join(aerr, berr, left.Close(), right.Close())
	if err != nil {
		if a != nil {
			a.Close()
		}
		if b != nil {
			b.Close()
		}
		return nil, nil, err
	}
	return a, b, nil
}
