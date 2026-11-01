package workersup

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/processgroup"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestStartupRecoveryClosesOnlyActuallyRetiredWorkerGroups(t *testing.T) {
	f := newAuthorProcessFixture(t)
	ctx := context.Background()
	cmd := exec.Command(f.s.Node, "-e", "setInterval(()=>{},1000)")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waited := false
	t.Cleanup(func() {
		if !waited {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	worker := contracts.ResourceClosure{ResourceID: "old-attempt:worker", OwnerScope: "attempt", OwnerID: "old-attempt", Kind: "worker_process", DeviceID: "original-device", Critical: true, RequiredForVerdict: true, Status: "pending", Metadata: map[string]any{"processGroupId": cmd.Process.Pid}}
	history := []store.Doc{
		{Kind: "run", ID: "old-run", Workspace: "w", Value: contracts.Run{RunID: "old-run", WorkspaceID: "w", SealedAt: "original-seal", Verdict: contracts.Verdict{Headline: "undetermined", ExitCode: 2}}},
		{Kind: "attempt", ID: "old-attempt", Workspace: "w", Value: contracts.Attempt{AttemptID: "old-attempt", RunID: "old-run", SealedAt: "original-seal", Verdict: contracts.Verdict{Headline: "undetermined", ExitCode: 2}}},
		{Kind: "input", ID: "unknown-native", Workspace: "w", Value: contracts.NativeInput{InputID: "unknown-native", OwnerID: "old-run", AttemptID: "old-attempt", DeviceID: "original-device", Settlement: "interrupted"}},
		{Kind: "closure", ID: "remote-effect", Workspace: "w", Value: contracts.ResourceClosure{ResourceID: "remote-effect", OwnerScope: "attempt", OwnerID: "old-attempt", Kind: "backend_effect", Critical: true, Status: "unresolved"}},
	}
	contextSource := worker
	contextSource.ResourceID = "old-context:worker"
	contextSource.Kind = "worker_context"
	contextSource.OwnerID = "old-context"
	docs := append(append([]store.Doc{}, history...), store.Doc{Kind: "closure", ID: worker.ResourceID, Workspace: "w", Value: worker}, store.Doc{Kind: "closure", ID: contextSource.ResourceID, Workspace: "w", Value: contextSource})
	if err := f.s.Store.Batch(ctx, docs, "fixture", "old-run", nil); err != nil {
		t.Fatal(err)
	}
	before := make([]json.RawMessage, len(history))
	for index, doc := range history {
		if _, err := f.s.Store.Get(ctx, doc.Kind, doc.ID, &before[index]); err != nil {
			t.Fatal(err)
		}
	}
	var retained contracts.ResourceClosure
	revision, err := f.s.Store.Get(ctx, "closure", worker.ResourceID, &retained)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if next, err := f.s.Store.Get(ctx, "closure", worker.ResourceID, &retained); err != nil || next != revision || retained.Status != "pending" || retained.ProofRef != "" {
		t.Fatal("live inherited group was retired", retained, err)
	}
	if err := f.s.recovery.check(ctx, f.s.Store); !errors.Is(err, ErrWorkerRecoveryRequired) {
		t.Fatal("live inherited group allowed new authors", err)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	waited = true
	if gone, err := processgroup.Gone(cmd.Process.Pid); err != nil || !gone {
		t.Fatal("actual owned group did not exit", gone, err)
	}
	if err := f.s.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Store.GetInWorkspace(ctx, "closure", worker.ResourceID, "w", &retained); err != nil || retained.Status != "closed" || retained.ProofRef == "" || retained.OwnerID != worker.OwnerID || retained.DeviceID != worker.DeviceID {
		t.Fatal("actual retirement did not preserve the closure scope", retained, err)
	}
	var recoveredContext contracts.ResourceClosure
	if _, err := f.s.Store.Get(ctx, "closure", contextSource.ResourceID, &recoveredContext); err != nil || recoveredContext.Status != "closed" || !strings.HasPrefix(recoveredContext.ProofRef, "worker-context-group-absent:") {
		t.Fatal("context was not proven retired with its group", recoveredContext, err)
	}
	for index, doc := range history {
		var after json.RawMessage
		if _, err := f.s.Store.Get(ctx, doc.Kind, doc.ID, &after); err != nil || !reflect.DeepEqual(after, before[index]) {
			t.Fatal("local recovery changed historical or remote results", doc.Kind, doc.ID, err)
		}
	}
	sequence, err := f.s.Store.Seq(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if next, err := f.s.Store.Seq(ctx); err != nil || next != sequence {
		t.Fatal("repeated startup republished a retired source", err)
	}
	done := f.run(ctx, "collect", "after-restart", 10*time.Second)
	f.started("after-restart")
	f.release("after-restart")
	authorResult(t, done, nil)
}

func TestStartupRecoveryDoesNotInferMissingOrInvalidGroupIdentity(t *testing.T) {
	f := newAuthorProcessFixture(t)
	ctx := context.Background()
	for _, kind := range []string{"worker_process", "worker_context"} {
		for _, value := range []any{nil, 0, -1, 1.5, "123", int64(1) << 32} {
			worker := contracts.ResourceClosure{ResourceID: store.ID("unproven-worker"), Kind: kind, OwnerScope: "studio", OwnerID: "earlier-engine", Critical: true, Status: "pending", Metadata: map[string]any{"processGroupId": value}}
			putWorkerRecoveryClosure(t, f.s.Store, worker)
		}
	}
	before, err := f.s.Store.Seq(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if after, err := f.s.Store.Seq(ctx); err != nil || before != after {
		t.Fatal("missing group identity was replaced by an assumed receipt", err)
	}
	if err := f.s.recovery.check(ctx, f.s.Store); !errors.Is(err, ErrWorkerRecoveryRequired) {
		t.Fatal("unproven inherited process allowed new authors", err)
	}
}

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
			_, err := f.s.execute(context.Background(), []string{"collect", "blocked", f.root}, nil, time.Second)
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
