//go:build !darwin

package main

import "syscall"

func bindListenerInterface(_ string, _ syscall.RawConn, _ int) error {
	// Non-Darwin hosts retain address binding; no interface scope is claimed.
	return nil
}
