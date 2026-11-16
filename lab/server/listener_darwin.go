package main

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"syscall"
)

func primaryLANInterface(ctx context.Context) (string, error) {
	command := exec.CommandContext(ctx, "/usr/sbin/scutil")
	command.Stdin = strings.NewReader("show State:/Network/Global/IPv4\n")
	output, err := command.Output()
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(output), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 3 && fields[0] == "PrimaryInterface" && fields[1] == ":" {
			return fields[2], nil
		}
	}
	return "", errors.New("LAB_PRIMARY_LAN_INTERFACE_UNAVAILABLE")
}

func bindListenerInterface(network string, socket syscall.RawConn, index int) error {
	if index == 0 {
		return nil
	}
	level, option := syscall.IPPROTO_IP, syscall.IP_BOUND_IF
	if network == "tcp6" {
		level, option = syscall.IPPROTO_IPV6, syscall.IPV6_BOUND_IF
	}
	var optionErr error
	err := socket.Control(func(fd uintptr) {
		// Darwin inherits this scope into child TCP sockets before Accept.
		if optionErr = syscall.SetsockoptInt(int(fd), level, option, index); optionErr != nil {
			return
		}
		var actual int
		actual, optionErr = syscall.GetsockoptInt(int(fd), level, option)
		if optionErr == nil && actual != index {
			optionErr = errors.New("LAB_LISTENER_INTERFACE_BINDING_MISMATCH")
		}
	})
	if err != nil {
		return err
	}
	return optionErr
}
