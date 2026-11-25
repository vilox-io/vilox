package netplane

import (
	"errors"
	"syscall"

	"golang.org/x/sys/unix"
)

func bindHostSocketInterface(network string, socket syscall.RawConn, index int) error {
	// Loopback and wildcard listeners retain their existing routing behavior.
	if index == 0 {
		return nil
	}
	level, option := unix.IPPROTO_IP, unix.IP_BOUND_IF
	if network == "tcp6" || network == "udp6" {
		level, option = unix.IPPROTO_IPV6, unix.IPV6_BOUND_IF
	}
	var optionErr error
	err := socket.Control(func(fd uintptr) {
		// Darwin inherits the listener's interface scope into child TCP sockets,
		// so this must precede bind/listen and the first SYN-ACK, not Accept.
		if optionErr = unix.SetsockoptInt(int(fd), level, option, index); optionErr != nil {
			return
		}
		var actual int
		actual, optionErr = unix.GetsockoptInt(int(fd), level, option)
		if optionErr == nil && actual != index {
			optionErr = errors.New("NETWORK_LISTENER_INTERFACE_BINDING_MISMATCH")
		}
	})
	if err != nil {
		return err
	}
	return optionErr
}
