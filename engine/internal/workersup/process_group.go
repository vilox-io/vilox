package workersup

import (
	"errors"
	"os"
	"syscall"
	"time"
)

var ErrWorkerGroupUnconfirmed = errors.New("WORKER_GROUP_EXIT_UNCONFIRMED")

var ErrWorkerOutputUnconfirmed = errors.New("WORKER_OUTPUT_DRAIN_UNCONFIRMED")

// Keep a fixed public code while preserving the original group/I/O/caller
// causes for errors.Is. Multiline diagnostics are not the RPC error contract.
type workerGroupError struct{ cause error }

func (e *workerGroupError) Error() string { return ErrWorkerGroupUnconfirmed.Error() }
func (e *workerGroupError) Unwrap() error { return e.cause }

const (
	workerWaitDelay       = 10 * time.Second
	workerGroupTermGrace  = 250 * time.Millisecond
	workerGroupRetireWait = 10 * time.Second
)

// The child creates its own group before exec. No other Engine process is a
// member, and the supervisor never enumerates the machine's process table.
func signalWorkerGroup(pid int, signal syscall.Signal) error {
	if pid <= 0 {
		return ErrWorkerGroupUnconfirmed
	}
	err := syscall.Kill(-pid, signal)
	if errors.Is(err, syscall.ESRCH) {
		return os.ErrProcessDone
	}
	return err
}

func workerGroupGone(pid int) (bool, error) {
	err := signalWorkerGroup(pid, 0)
	if errors.Is(err, os.ErrProcessDone) {
		return true, nil
	}
	return false, err
}

func waitWorkerGroup(pid int, until time.Time) error {
	timer := time.NewTimer(time.Until(until))
	defer timer.Stop()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	var lastErr error
	for {
		gone, err := workerGroupGone(pid)
		if err != nil && !errors.Is(err, syscall.EPERM) {
			return errors.Join(ErrWorkerGroupUnconfirmed, err)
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
			return errors.Join(ErrWorkerGroupUnconfirmed, lastErr)
		case <-tick.C:
		}
	}
}

// Wait(parent) is required but insufficient: author code may leave descendants
// in the group. Only ESRCH proves the owned group has retired. A normal worker
// without descendants takes one kill(0), without a timer or process traversal.
// A process deliberately detached with setsid is outside this group boundary.
func retireWorkerGroup(pid int, parent *os.ProcessState) error {
	if parent == nil || parent.Pid() != pid {
		return ErrWorkerGroupUnconfirmed
	}
	deadline := time.Now().Add(workerGroupRetireWait)
	gone, err := workerGroupGone(pid)
	if err != nil {
		if errors.Is(err, syscall.EPERM) {
			return waitWorkerGroup(pid, deadline)
		}
		return errors.Join(ErrWorkerGroupUnconfirmed, err)
	}
	if gone {
		return nil
	}
	if err = signalWorkerGroup(pid, syscall.SIGTERM); err != nil {
		if errors.Is(err, os.ErrProcessDone) {
			return nil
		}
		if errors.Is(err, syscall.EPERM) {
			return waitWorkerGroup(pid, deadline)
		}
		return errors.Join(ErrWorkerGroupUnconfirmed, err)
	}
	if err = waitWorkerGroup(pid, time.Now().Add(workerGroupTermGrace)); err == nil {
		return nil
	}
	if err = signalWorkerGroup(pid, syscall.SIGKILL); err != nil {
		if errors.Is(err, os.ErrProcessDone) {
			return nil
		}
		if errors.Is(err, syscall.EPERM) {
			return waitWorkerGroup(pid, deadline)
		}
		return errors.Join(ErrWorkerGroupUnconfirmed, err)
	}
	return waitWorkerGroup(pid, deadline)
}

func drainWorkerOutput(reader *os.File, copied <-chan error) (error, error) {
	select {
	case err := <-copied:
		return err, nil
	default:
	}
	deadline := time.NewTimer(workerWaitDelay)
	defer deadline.Stop()
	select {
	case err := <-copied:
		return err, nil
	case <-deadline.C:
		// A pipe still held after group retirement may belong to a detached
		// author child. Join our reader, but retain the unresolved obligation.
		_ = reader.Close()
		return <-copied, ErrWorkerOutputUnconfirmed
	}
}
