package workersup

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func putWorkerRecoveryClosure(t *testing.T, db *store.Store, closure contracts.ResourceClosure) {
	t.Helper()
	if err := db.Put(context.Background(), "closure", closure.ResourceID, "w", closure); err != nil {
		t.Fatal(err)
	}
}

func TestWorkerRecoveryConcurrentFirstCallsDoNotStartAuthorSources(t *testing.T) {
	f := newAuthorProcessFixture(t)
	old := contracts.ResourceClosure{ResourceID: "inherited-author", Kind: "worker_process", OwnerScope: "studio", OwnerID: "earlier-engine", Critical: true, Status: "unresolved", Metadata: map[string]any{"processGroupId": 123456}}
	putWorkerRecoveryClosure(t, f.s.Store, old)
	const callers = 20
	start := make(chan struct{})
	var joined sync.WaitGroup
	results := make(chan error, callers)
	for range callers {
		joined.Add(1)
		go func() {
			defer joined.Done()
			<-start
			_, err := f.s.executeOwned(context.Background(), "", []string{"collect", "blocked", f.root}, nil, time.Second)
			results <- err
		}()
	}
	close(start)
	joined.Wait()
	close(results)
	for err := range results {
		if !errors.Is(err, ErrWorkerRecoveryRequired) {
			t.Fatal("inherited source did not block author admission", err)
		}
	}
	if _, err := os.Stat(filepath.Join(f.root, "started-blocked")); !os.IsNotExist(err) {
		t.Fatal("restart gate launched Node", err)
	}
	rows, err := f.s.Store.List(context.Background(), "closure", "")
	if err != nil || len(rows) != 1 {
		t.Fatal("rejected author created a closure", len(rows), err)
	}
	var retained contracts.ResourceClosure
	if err := contracts.DecodeJSON(rows[0], &retained); err != nil || retained.Status != old.Status || retained.ProofRef != "" {
		t.Fatal("read-only restart check rewrote inherited obligation", retained, err)
	}
	f.s.admission.mu.Lock()
	defer f.s.admission.mu.Unlock()
	if f.s.admission.active != 0 || len(f.s.admission.waiters) != 0 {
		t.Fatal("restart check consumed execution quota")
	}
}

func TestWorkerRecoveryRequiresFormalRetirementAndIgnoresOwnLiveSources(t *testing.T) {
	f := newAuthorProcessFixture(t)
	old := contracts.ResourceClosure{ResourceID: "inherited-author", Kind: "worker_process", OwnerScope: "studio", OwnerID: "earlier-engine", Status: "pending"}
	putWorkerRecoveryClosure(t, f.s.Store, old)
	putWorkerRecoveryClosure(t, f.s.Store, contracts.ResourceClosure{ResourceID: "device", Kind: "device_runtime", Status: "pending"})
	putWorkerRecoveryClosure(t, f.s.Store, contracts.ResourceClosure{ResourceID: "network", Kind: "network_session", Status: "pending"})
	for _, status := range []string{"pending", "unresolved", "closed", "superseded"} {
		old.Status = status
		putWorkerRecoveryClosure(t, f.s.Store, old)
		if err := f.s.recovery.check(context.Background(), f.s.Store); !errors.Is(err, ErrWorkerRecoveryRequired) {
			t.Fatal("unproven inherited retirement passed", status, err)
		}
	}
	old.Status, old.ProofRef = "superseded", "recorded-runtime-recovery"
	putWorkerRecoveryClosure(t, f.s.Store, old)
	first := f.run(context.Background(), "collect", "first-current", 10*time.Second)
	f.started("first-current")
	// The initial scan is complete before this Supervisor publishes its first
	// source. Its own live author is managed by admission, not a restart blocker.
	second := f.run(context.Background(), "attempt", "second-current", 10*time.Second)
	f.started("second-current")
	f.s.recovery.guard <- struct{}{}
	remaining := len(f.s.recovery.blockers)
	<-f.s.recovery.guard
	if remaining != 0 {
		t.Fatal("resolved inherited obligation stayed blocked")
	}
	f.release("first-current")
	f.release("second-current")
	authorResult(t, first, nil)
	authorResult(t, second, nil)
}

func TestWorkerRecoveryReadFailureCannotInitializeOrForgetBlocker(t *testing.T) {
	f := newAuthorProcessFixture(t)
	old := contracts.ResourceClosure{ResourceID: "inherited-author", Kind: "worker_process", Status: "pending"}
	putWorkerRecoveryClosure(t, f.s.Store, old)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := f.s.recovery.check(ctx, f.s.Store); !errors.Is(err, context.Canceled) {
		t.Fatal("failed initial read was accepted", err)
	}
	if f.s.recovery.initialized {
		t.Fatal("failed initial read marked recovery initialized")
	}
	if err := f.s.recovery.check(context.Background(), f.s.Store); !errors.Is(err, ErrWorkerRecoveryRequired) {
		t.Fatal("retry ignored original blocker", err)
	}
	if err := f.s.recovery.check(ctx, f.s.Store); !errors.Is(err, context.Canceled) {
		t.Fatal("failed blocker reread was accepted", err)
	}
	if len(f.s.recovery.blockers) != 1 || f.s.recovery.blockers[0] != old.ResourceID {
		t.Fatal("read failure lost inherited source", f.s.recovery.blockers)
	}
	var closure contracts.ResourceClosure
	revision, err := f.s.Store.Get(context.Background(), "closure", old.ResourceID, &closure)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.Store.Batch(context.Background(), []store.Doc{{Kind: "closure", ID: old.ResourceID, Workspace: "w", Expected: &revision, Delete: true}}, "test.deleted", old.ResourceID, nil); err != nil {
		t.Fatal(err)
	}
	if err := f.s.recovery.check(context.Background(), f.s.Store); !errors.Is(err, ErrWorkerRecoveryRequired) {
		t.Fatal("deletion was accepted as a retirement receipt", err)
	}
	old.Status, old.ProofRef = "closed", "recorded-retirement"
	putWorkerRecoveryClosure(t, f.s.Store, old)
	if err := f.s.recovery.check(context.Background(), f.s.Store); err != nil {
		t.Fatal("formal closure did not unblock author admission", err)
	}
}

func TestWorkerRecoveryConcurrentFreshAdmissionDoesNotRescanOwnSources(t *testing.T) {
	f := newAuthorProcessFixture(t)
	var running []<-chan error
	for _, id := range []string{"first", "second", "third"} {
		running = append(running, f.run(context.Background(), "attempt", id, 10*time.Second))
	}
	for _, id := range []string{"first", "second", "third"} {
		f.started(id)
	}
	for _, id := range []string{"first", "second", "third"} {
		f.release(id)
	}
	for _, done := range running {
		authorResult(t, done, nil)
	}
}

func TestWorkerRecoveryGuardWaitCancellationDoesNotWaitForCurrentReader(t *testing.T) {
	f := newAuthorProcessFixture(t)
	old := contracts.ResourceClosure{ResourceID: "inherited-author", Kind: "worker_process", Status: "pending"}
	putWorkerRecoveryClosure(t, f.s.Store, old)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := f.s.recovery.check(ctx, f.s.Store); !errors.Is(err, context.Canceled) {
		t.Fatal("pre-canceled recovery reached a state read", err)
	}
	// Occupy the actual serialized-reader entrance. The second caller must
	// return on its own cancellation while this owner still retains the guard.
	f.s.recovery.guard <- struct{}{}
	held := true
	defer func() {
		if held {
			<-f.s.recovery.guard
		}
	}()
	ctx, cancel = context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- f.s.recovery.check(ctx, f.s.Store) }()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal("waiting recovery reader ignored its cancellation", err)
		}
	case <-time.After(time.Second):
		t.Fatal("canceled reader waited for another reader's guard")
	}
	if f.s.recovery.initialized {
		t.Fatal("canceled wait initialized the inherited-source ledger")
	}
	<-f.s.recovery.guard
	held = false
	if err := f.s.recovery.check(context.Background(), f.s.Store); !errors.Is(err, ErrWorkerRecoveryRequired) {
		t.Fatal("canceling a waiter changed the original source obligation", err)
	}
}
