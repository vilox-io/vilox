package workersup

import (
	"errors"
	"os"
	"time"
)

var ErrWorkerGroupUnconfirmed = errors.New("WORKER_GROUP_EXIT_UNCONFIRMED")

var ErrWorkerOutputUnconfirmed = errors.New("WORKER_OUTPUT_DRAIN_UNCONFIRMED")

// Keep a fixed public code while preserving the original group/I/O/caller
// causes for errors.Is. Multiline diagnostics are not the RPC error contract.
type workerGroupError struct{ cause error }

func (e *workerGroupError) Error() string { return ErrWorkerGroupUnconfirmed.Error() }
func (e *workerGroupError) Unwrap() error { return e.cause }

const workerWaitDelay = 10 * time.Second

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
