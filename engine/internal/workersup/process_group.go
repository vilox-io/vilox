package workersup

import (
	"os"
	"time"
)

const workerWaitDelay = 10 * time.Second

func drainWorkerOutput(reader *os.File, copied <-chan error) error {
	select {
	case err := <-copied:
		return err
	default:
	}
	deadline := time.NewTimer(workerWaitDelay)
	defer deadline.Stop()
	select {
	case err := <-copied:
		return err
	case <-deadline.C:
		// A descendant may retain the read end after the worker exits. Join the
		// local reader without turning that into an unresolved execution state.
		_ = reader.Close()
		<-copied
		return nil
	}
}
