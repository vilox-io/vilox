//go:build !darwin

package main

import (
	"context"
	"errors"
	"net"
	"syscall"
)

func primaryLANInterface(_ context.Context) (string, error) {
	devices, err := net.Interfaces()
	if err != nil {
		return "", err
	}
	var candidates []string
	for _, device := range devices {
		if device.Flags&net.FlagBroadcast != 0 {
			if _, err := lanAddress(device.Name); err == nil {
				candidates = append(candidates, device.Name)
			}
		}
	}
	if len(candidates) != 1 {
		return "", errors.New("LAB_PRIMARY_LAN_INTERFACE_REQUIRES_SELECTION")
	}
	return candidates[0], nil
}

func bindListenerInterface(_ string, _ syscall.RawConn, _ int) error {
	// Non-Darwin hosts retain address binding; no interface scope is claimed.
	return nil
}
