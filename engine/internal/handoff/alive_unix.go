//go:build darwin || linux

package handoff

import (
	"errors"
	"syscall"
)

var errPerm = syscall.EPERM

func syscallKill(pid int, signal syscall.Signal) error {
	err := syscall.Kill(pid, signal)
	if errors.Is(err, syscall.EPERM) {
		return errPerm
	}
	return err
}
