// Package processgroup owns the lifetime of a command and its process group.
package processgroup

import (
	"context"
	"errors"
	"os"
	"syscall"
	"time"
)

const (
	termGrace = 250 * time.Millisecond
	stopWait  = 10 * time.Second
)

// The child creates its own group before exec. No other caller process is a
// member, and the supervisor never enumerates the machine's process table.
func Signal(pid int, signal syscall.Signal) error {
	if pid <= 0 {
		return syscall.EINVAL
	}
	err := syscall.Kill(-pid, signal)
	if errors.Is(err, syscall.ESRCH) {
		return os.ErrProcessDone
	}
	return err
}

func gone(pid int) (bool, error) {
	err := Signal(pid, 0)
	if errors.Is(err, os.ErrProcessDone) {
		return true, nil
	}
	return false, err
}

func wait(pid int, until time.Time) error {
	timer := time.NewTimer(time.Until(until))
	defer timer.Stop()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		exited, err := gone(pid)
		if err != nil && !errors.Is(err, syscall.EPERM) {
			return err
		}
		if exited {
			return nil
		}
		select {
		case <-timer.C:
			return context.DeadlineExceeded
		case <-tick.C:
		}
	}
}

// Stop ends one owned process group: TERM, a short grace period, then KILL.
// A process deliberately detached with setsid is outside this group boundary.
func Stop(pid int) error {
	if err := Signal(pid, syscall.SIGTERM); err != nil {
		if errors.Is(err, os.ErrProcessDone) {
			return nil
		}
		if errors.Is(err, syscall.EPERM) {
			return wait(pid, time.Now().Add(stopWait))
		}
		return err
	}
	if err := wait(pid, time.Now().Add(termGrace)); err == nil {
		return nil
	}
	if err := Signal(pid, syscall.SIGKILL); err != nil {
		if errors.Is(err, os.ErrProcessDone) {
			return nil
		}
		if errors.Is(err, syscall.EPERM) {
			return wait(pid, time.Now().Add(stopWait))
		}
		return err
	}
	return wait(pid, time.Now().Add(stopWait))
}
