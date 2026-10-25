// Package processgroup owns the lifetime of a command and its process group.
package processgroup

import (
	"errors"
	"os"
	"syscall"
	"time"
)

var ErrExitUnconfirmed = errors.New("PROCESS_GROUP_EXIT_UNCONFIRMED")

const (
	termGrace  = 250 * time.Millisecond
	retireWait = 10 * time.Second
)

// The child creates its own group before exec. No other caller process is a
// member, and the supervisor never enumerates the machine's process table.
func Signal(pid int, signal syscall.Signal) error {
	if pid <= 0 {
		return ErrExitUnconfirmed
	}
	err := syscall.Kill(-pid, signal)
	if errors.Is(err, syscall.ESRCH) {
		return os.ErrProcessDone
	}
	return err
}

func Gone(pid int) (bool, error) {
	err := Signal(pid, 0)
	if errors.Is(err, os.ErrProcessDone) {
		return true, nil
	}
	return false, err
}

func Wait(pid int, until time.Time) error {
	timer := time.NewTimer(time.Until(until))
	defer timer.Stop()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	var lastErr error
	for {
		gone, err := Gone(pid)
		if err != nil && !errors.Is(err, syscall.EPERM) {
			return errors.Join(ErrExitUnconfirmed, err)
		}
		if gone {
			return nil
		}
		// Darwin killpg1 excludes SZOMB and can return EPERM while an owned
		// group awaits reaping. EPERM never proves exit: keep observing within
		// the original bound and require ESRCH. A persistent denial stays unknown.
		lastErr = err
		select {
		case <-timer.C:
			return errors.Join(ErrExitUnconfirmed, lastErr)
		case <-tick.C:
		}
	}
}

// Wait(parent) is required but insufficient: command code may leave descendants
// in the group. Only ESRCH proves the owned group has retired. A normal command
// without descendants takes one kill(0), without a timer or process traversal.
// A process deliberately detached with setsid is outside this group boundary.
func Retire(pid int, parent *os.ProcessState) error {
	if parent == nil || parent.Pid() != pid {
		return ErrExitUnconfirmed
	}
	deadline := time.Now().Add(retireWait)
	gone, err := Gone(pid)
	if err != nil {
		if errors.Is(err, syscall.EPERM) {
			return Wait(pid, deadline)
		}
		return errors.Join(ErrExitUnconfirmed, err)
	}
	if gone {
		return nil
	}
	if err = Signal(pid, syscall.SIGTERM); err != nil {
		if errors.Is(err, os.ErrProcessDone) {
			return nil
		}
		if errors.Is(err, syscall.EPERM) {
			return Wait(pid, deadline)
		}
		return errors.Join(ErrExitUnconfirmed, err)
	}
	if err = Wait(pid, time.Now().Add(termGrace)); err == nil {
		return nil
	}
	if err = Signal(pid, syscall.SIGKILL); err != nil {
		if errors.Is(err, os.ErrProcessDone) {
			return nil
		}
		if errors.Is(err, syscall.EPERM) {
			return Wait(pid, deadline)
		}
		return errors.Join(ErrExitUnconfirmed, err)
	}
	return Wait(pid, deadline)
}
