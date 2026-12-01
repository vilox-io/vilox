package workersup

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"syscall"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/processgroup"
	"dev.vilox/engine/internal/store"
)

const workerRecoveryGrace = 2 * time.Second

// Recover runs under the Engine singleton before clients can start authors.
// Every worker-owned process group belongs to the previous Engine generation,
// so it is stopped and its closure settled before new author work starts.
func (s *Supervisor) Recover(ctx context.Context) error {
	if s.Store == nil {
		return nil
	}
	sources, err := s.Store.WorkerSourcesForRecovery(ctx)
	if err != nil {
		return err
	}
	for _, source := range sources {
		worker := source.Closure
		proof := "engine-restart:invalid-pgid"
		group, valid := contracts.JSONInteger(worker.Metadata["processGroupId"])
		if valid && group > 0 && group <= math.MaxInt32 {
			pgid := int(group)
			proof = fmt.Sprintf("engine-restart:%d", pgid)
			retireWorkerGroup(worker.ResourceID, pgid)
		}
		worker.Status = "closed"
		worker.ProofRef = proof
		worker.Reason = "prior Engine worker retired during startup"
		if err := s.Store.Batch(ctx, []store.Doc{{Kind: "closure", ID: worker.ResourceID, Workspace: source.Workspace, Value: worker, Expected: &source.Revision}}, "worker.recovered", worker.OwnerID, nil); err != nil {
			slog.Warn("worker recovery could not settle closure", "closure", worker.ResourceID, "error", err)
			continue
		}
	}
	return nil
}

func retireWorkerGroup(closure string, pgid int) {
	gone, err := processgroup.Gone(pgid)
	if err == nil && gone {
		return
	}
	if err != nil {
		slog.Warn("worker recovery could not inspect process group", "closure", closure, "pgid", pgid, "error", err)
	}
	if err := processgroup.Signal(pgid, syscall.SIGTERM); err != nil {
		if errors.Is(err, os.ErrProcessDone) {
			return
		}
		slog.Warn("worker recovery could not terminate process group", "closure", closure, "pgid", pgid, "error", err)
	}
	err = processgroup.Wait(pgid, time.Now().Add(workerRecoveryGrace))
	if err == nil {
		return
	}
	slog.Warn("worker recovery process group ignored SIGTERM", "closure", closure, "pgid", pgid, "error", err)
	if err := processgroup.Signal(pgid, syscall.SIGKILL); err != nil && !errors.Is(err, os.ErrProcessDone) {
		slog.Warn("worker recovery could not kill process group", "closure", closure, "pgid", pgid, "error", err)
	}
}

func workerClosureRetired(closure contracts.ResourceClosure) bool {
	return (closure.Status == "closed" || closure.Status == "superseded") && closure.ProofRef != ""
}
