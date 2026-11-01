package workersup

import (
	"context"
	"errors"
	"math"
	"strconv"
	"sync"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/processgroup"
	"dev.vilox/engine/internal/store"
)

var ErrWorkerRecoveryRequired = errors.New("WORKER_RECOVERY_REQUIRED")

// Recover runs under the Engine singleton before clients can start authors.
// A retired process group closes only its local producer, never its test result
// or a previously dispatched native operation. Surviving or unproven groups
// remain admission blockers; recovery never terminates an inherited process.
func (s *Supervisor) Recover(ctx context.Context) error {
	if s.Store == nil {
		return nil
	}
	sources, err := s.Store.WorkerSourcesForRecovery(ctx)
	if err != nil {
		return err
	}
	for _, source := range sources {
		if err := ctx.Err(); err != nil {
			return err
		}
		worker := source.Closure
		group, valid := contracts.JSONInteger(worker.Metadata["processGroupId"])
		if !valid || group <= 0 || group > math.MaxInt32 {
			continue
		}
		gone, err := processgroup.Gone(int(group))
		if err != nil || !gone {
			continue
		}
		worker.Status = "closed"
		prefix := "worker-group-absent:"
		if worker.Kind == "worker_context" {
			prefix = "worker-context-group-absent:"
		}
		worker.ProofRef = prefix + worker.OwnerID + ":" + strconv.FormatInt(group, 10)
		worker.Reason = "prior local worker process group no longer exists; remote results unchanged"
		if err := s.Store.Batch(ctx, []store.Doc{{Kind: "closure", ID: worker.ResourceID, Workspace: source.Workspace, Value: worker, Expected: &source.Revision}}, "worker.recovered", worker.OwnerID, map[string]any{"processGroupId": group}); err != nil {
			return err
		}
	}
	return nil
}

// This gate observes the existing closure journal, not a second budget ledger.
// The initial scan precedes every new source publication. Later checks only
// revisit the original blocker IDs; this Supervisor's live workers are never
// mistaken for sources inherited from an earlier Engine.
type workerRecovery struct {
	once        sync.Once
	guard       chan struct{}
	initialized bool
	blockers    []string
}

func workerClosureRetired(closure contracts.ResourceClosure) bool {
	return (closure.Status == "closed" || closure.Status == "superseded") && closure.ProofRef != ""
}

func (g *workerRecovery) check(ctx context.Context, db *store.Store) error {
	if db == nil {
		return nil
	}
	g.once.Do(func() { g.guard = make(chan struct{}, 1) })
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case g.guard <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-g.guard }()
	// A ready guard and cancellation may become selectable together. Never
	// enter SQL on behalf of a caller whose admission is already canceled.
	if err := ctx.Err(); err != nil {
		return err
	}
	if !g.initialized {
		sources, err := db.WorkerSourcesForRecovery(ctx)
		if err != nil {
			return err
		}
		var blockers []string
		for _, source := range sources {
			blockers = append(blockers, source.Closure.ResourceID)
		}
		g.blockers, g.initialized = blockers, true
	}
	remaining := make([]string, 0, len(g.blockers))
	for _, id := range g.blockers {
		var closure contracts.ResourceClosure
		_, err := db.Get(ctx, "closure", id, &closure)
		if errors.Is(err, store.ErrNotFound) {
			// Deleting an obligation is not a process-retirement receipt.
			remaining = append(remaining, id)
			continue
		}
		if err != nil {
			return err
		}
		if closure.ResourceID != id || (closure.Kind != "worker_process" && closure.Kind != "worker_context") || !workerClosureRetired(closure) {
			remaining = append(remaining, id)
		}
	}
	g.blockers = remaining
	if len(remaining) > 0 {
		return ErrWorkerRecoveryRequired
	}
	return nil
}
