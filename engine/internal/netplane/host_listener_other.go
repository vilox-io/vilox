//go:build !darwin

package netplane

import "syscall"

func bindHostListenerInterface(_ string, _ syscall.RawConn, _ int) error {
	// Other hosts retain address binding only; no interface binding is claimed.
	return nil
}
