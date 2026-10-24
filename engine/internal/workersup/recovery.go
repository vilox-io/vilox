package workersup

import (
	"context"
	"errors"
	"sync"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

var ErrWorkerRecoveryRequired = errors.New("WORKER_RECOVERY_REQUIRED")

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
		rows, err := db.List(ctx, "closure", "")
		if err != nil {
			return err
		}
		var blockers []string
		for _, raw := range rows {
			var closure contracts.ResourceClosure
			if err := contracts.DecodeJSON(raw, &closure); err != nil {
				return err
			}
			if closure.Kind == "worker_process" && !workerClosureRetired(closure) {
				blockers = append(blockers, closure.ResourceID)
			}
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
		if closure.ResourceID != id || closure.Kind != "worker_process" || !workerClosureRetired(closure) {
			remaining = append(remaining, id)
		}
	}
	g.blockers = remaining
	if len(remaining) > 0 {
		return ErrWorkerRecoveryRequired
	}
	return nil
}
