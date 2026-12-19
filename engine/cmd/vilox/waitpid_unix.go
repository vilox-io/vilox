//go:build darwin || linux

package main

import (
	"context"
	"errors"
	"syscall"
	"time"
)

// waitProcessExit polls the exact process that accepted the stop until the
// kernel reports it gone. EPERM answers alive: the engine runs as the same
// user, but a foreign PID owner must never count as exited. PID reuse inside
// the bounded window cannot impersonate the target because a reusing process
// is still running and the wait simply continues to its own deadline.
func waitProcessExit(ctx context.Context, pid int) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := syscall.Kill(pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			return nil
		}
		if err != nil && !errors.Is(err, syscall.EPERM) {
			return err
		}
		timer := time.NewTimer(20 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}
