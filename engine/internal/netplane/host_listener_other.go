//go:build !darwin

package netplane

import "syscall"

func bindHostSocketInterface(_ string, _ syscall.RawConn, _ int) error {
	// Other hosts retain address binding only; no interface binding is claimed.
	return nil
}
