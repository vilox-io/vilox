//go:build !darwin && !linux

package netplane

import (
	"errors"
	"net"
)

func captureSocketPair() (net.Conn, net.Conn, error) {
	return nil, nil, errors.New("NETWORK_CAPTURE_PRIVATE_INGRESS_UNAVAILABLE")
}
