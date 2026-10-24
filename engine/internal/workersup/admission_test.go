package workersup

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type authorProcessFixture struct {
	s    *Supervisor
	root string
	t    *testing.T
}

func newAuthorProcessFixture(t *testing.T) *authorProcessFixture {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node runtime unavailable")
	}
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	root := t.TempDir()
	bootstrap := filepath.Join(root, "worker.mjs")
	runtimeTestFile(t, root, "worker.mjs", `import fs from 'node:fs';import path from 'node:path';
const [kind,id,root]=process.argv.slice(2);
const log=event=>fs.appendFileSync(path.join(root,'events'),JSON.stringify({event,kind,id,pid:process.pid})+'\n');
log('start');fs.writeFileSync(path.join(root,'started-'+id),String(process.pid));
const timer=setInterval(()=>{if(fs.existsSync(path.join(root,'release-'+id))){clearInterval(timer);log('exit');console.log(JSON.stringify({ok:true,id}));}},5);`)
	return &authorProcessFixture{s: &Supervisor{Store: db, Node: node, Bootstrap: bootstrap}, root: root, t: t}
}

func (f *authorProcessFixture) run(ctx context.Context, kind, id string, timeout time.Duration) <-chan error {
	f.t.Helper()
	ctx, cancel := context.WithCancel(ctx)
	attemptID := ""
	if kind == "attempt" {
		attemptID = id
		if err := f.s.Store.Put(context.Background(), "run", "run-"+id, "w", contracts.Run{RunID: "run-" + id, WorkspaceID: "w"}); err != nil {
			f.t.Fatal(err)
		}
		if err := f.s.Store.Put(context.Background(), "attempt", id, "w", contracts.Attempt{AttemptID: id, RunID: "run-" + id, DeviceID: "device-" + id}); err != nil {
			f.t.Fatal(err)
		}
	}
	done := make(chan error, 1)
	go func() {
		defer close(done)
		_, err := f.s.executeOwned(ctx, attemptID, []string{kind, id, f.root}, nil, timeout)
		done <- err
	}()
	f.t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			f.t.Error("author cleanup did not join process")
		}
	})
	return done
}

func (f *authorProcessFixture) release(id string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.root, "release-"+id), nil, 0600); err != nil {
		f.t.Fatal(err)
	}
}

func awaitWorkerCondition(t *testing.T, description string, condition func() bool) {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(2 * time.Millisecond)
	defer ticker.Stop()
	for !condition() {
		select {
		case <-deadline.C:
			t.Fatal("worker barrier not reached:", description)
		case <-ticker.C:
		}
	}
}

func (f *authorProcessFixture) started(id string) {
	f.t.Helper()
	awaitWorkerCondition(f.t, "process "+id, func() bool {
		_, err := os.Stat(filepath.Join(f.root, "started-"+id))
		return err == nil
	})
}

func (f *authorProcessFixture) queued(n int) {
	f.t.Helper()
	awaitWorkerCondition(f.t, fmt.Sprintf("%d queued authors", n), func() bool {
		f.s.admission.mu.Lock()
		defer f.s.admission.mu.Unlock()
		return len(f.s.admission.waiters) == n
	})
}

func authorResult(t *testing.T, done <-chan error, want error) {
	t.Helper()
	select {
	case err := <-done:
		if !errors.Is(err, want) {
			t.Fatalf("author result: got %v, want %v", err, want)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("author did not retire")
	}
}

func TestWorkerAdmissionActualProcessesShareTotalAndCompilationQuota(t *testing.T) {
	f := newAuthorProcessFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c1 := f.run(ctx, "collect", "collect-1", 20*time.Second)
	f.started("collect-1")
	c2 := f.run(ctx, "export-flow", "compile-2", 20*time.Second)
	f.queued(1)
	a1 := f.run(ctx, "attempt", "attempt-1", 20*time.Second)
	a2 := f.run(ctx, "attempt", "attempt-2", 20*time.Second)
	f.started("attempt-1")
	f.started("attempt-2")
	a3 := f.run(ctx, "attempt", "attempt-3", 20*time.Second)
	f.queued(2)
	if _, err := f.s.Store.Get(context.Background(), "closure", "attempt-3:worker", nil); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("queued attempt created a fake execution closure", err)
	}
	f.release("attempt-1")
	authorResult(t, a1, nil)
	f.started("attempt-3") // An ineligible older collection cannot block it.
	f.release("collect-1")
	authorResult(t, c1, nil)
	f.started("compile-2")
	for _, id := range []string{"attempt-2", "attempt-3", "compile-2"} {
		f.release(id)
	}
	for _, done := range []<-chan error{a2, a3, c2} {
		authorResult(t, done, nil)
	}
	data, err := os.ReadFile(filepath.Join(f.root, "events"))
	if err != nil {
		t.Fatal(err)
	}
	var active, compile, peak, compilePeak, starts int
	for _, line := range bytes.Split(bytes.TrimSpace(data), []byte{'\n'}) {
		var event struct{ Event, Kind string }
		if err := json.Unmarshal(line, &event); err != nil {
			t.Fatal(err)
		}
		delta := -1
		if event.Event == "start" {
			delta, starts = 1, starts+1
		}
		active += delta
		if event.Kind == "collect" || event.Kind == "export-flow" {
			compile += delta
		}
		peak, compilePeak = max(peak, active), max(compilePeak, compile)
		if active > workerLimit || compile > compilationLimit || active < 0 || compile < 0 {
			t.Fatalf("actual process quota breached active=%d compilation=%d\n%s", active, compile, data)
		}
	}
	if starts != 5 || peak != 3 || compilePeak != 1 || active != 0 || compile != 0 {
		t.Fatalf("expected actual overlap and complete exit: starts=%d peak=%d compilePeak=%d active=%d compiling=%d\n%s", starts, peak, compilePeak, active, compile, data)
	}
	rows, err := f.s.Store.List(context.Background(), "closure", "")
	if err != nil || len(rows) != 5 {
		t.Fatal("missing managed author closures", len(rows), err)
	}
	for _, row := range rows {
		var closure contracts.ResourceClosure
		if err := contracts.DecodeJSON(row, &closure); err != nil || closure.Status != "closed" || closure.Metadata["processGroupId"] == nil {
			t.Fatal("author process missing group retirement", closure, err)
		}
	}
}

func TestWorkerAdmissionBoundedQueueCancellationAndDeadlineStartNoProcess(t *testing.T) {
	f := newAuthorProcessFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var active []<-chan error
	for i := 0; i < workerLimit; i++ {
		id := fmt.Sprintf("active-%d", i)
		active = append(active, f.run(ctx, "attempt", id, 30*time.Second))
		f.started(id)
	}
	deadline := f.run(ctx, "attempt", "expired-in-queue", 25*time.Millisecond)
	authorResult(t, deadline, ErrWorkerTimedOut)
	f.queued(0)
	var queued []<-chan error
	var cancels []context.CancelFunc
	for i := 0; i < workerQueueLimit; i++ {
		queuedCtx, queuedCancel := context.WithCancel(ctx)
		cancels = append(cancels, queuedCancel)
		queued = append(queued, f.run(queuedCtx, "attempt", fmt.Sprintf("queued-%d", i), 30*time.Second))
	}
	f.queued(workerQueueLimit)
	full := f.run(ctx, "attempt", "queue-overflow", time.Second)
	authorResult(t, full, ErrWorkerQueueFull)
	cancels[17]()
	authorResult(t, queued[17], context.Canceled)
	f.queued(workerQueueLimit - 1)
	replacementCtx, replacementCancel := context.WithCancel(ctx)
	replacement := f.run(replacementCtx, "attempt", "replacement", 30*time.Second)
	f.queued(workerQueueLimit)
	for _, cancel := range cancels {
		cancel()
	}
	replacementCancel()
	for i, done := range queued {
		if i != 17 {
			authorResult(t, done, context.Canceled)
		}
	}
	authorResult(t, replacement, context.Canceled)
	f.queued(0)
	rows, err := f.s.Store.List(context.Background(), "closure", "")
	if err != nil || len(rows) != workerLimit {
		t.Fatal("waiting/canceled authors produced execution closures", len(rows), err)
	}
	started, err := filepath.Glob(filepath.Join(f.root, "started-*"))
	if err != nil || len(started) != workerLimit {
		t.Fatal("queued/expired/canceled author reached actual process start", started, err)
	}
	for i, done := range active {
		f.release(fmt.Sprintf("active-%d", i))
		authorResult(t, done, nil)
	}
}

func TestWorkerAdmissionCanceledGrantRacesDoNotLeakSlots(t *testing.T) {
	var pool workerAdmission
	for range 100 {
		ctx, cancel := context.WithCancel(context.Background())
		held := make([]func(), workerLimit)
		for i := range held {
			var err error
			held[i], err = pool.acquire(context.Background(), false)
			if err != nil {
				t.Fatal(err)
			}
		}
		var joined sync.WaitGroup
		joined.Add(1)
		go func() {
			defer joined.Done()
			release, err := pool.acquire(ctx, true)
			if err == nil {
				release()
			}
		}()
		cancel()
		for _, release := range held {
			release()
		}
		joined.Wait()
		pool.mu.Lock()
		active, compiling, waiting := pool.active, pool.compiling, len(pool.waiters)
		pool.mu.Unlock()
		if active != 0 || compiling != 0 || waiting != 0 {
			t.Fatal("cancellation raced grant and leaked budget", active, compiling, waiting)
		}
	}
}

func TestWorkerAdmissionFullCompilationQueueDoesNotRejectRunnableAttempt(t *testing.T) {
	var pool workerAdmission
	held, err := pool.acquire(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	defer held()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, workerQueueLimit)
	for range workerQueueLimit {
		go func() {
			release, err := pool.acquire(ctx, true)
			if release != nil {
				release()
			}
			done <- err
		}()
	}
	awaitWorkerCondition(t, "full compilation queue", func() bool {
		pool.mu.Lock()
		defer pool.mu.Unlock()
		return len(pool.waiters) == workerQueueLimit
	})
	release, err := pool.acquire(context.Background(), false)
	if err != nil {
		t.Fatal("ineligible queue head rejected runnable attempt", err)
	}
	release()
	if _, err := pool.acquire(context.Background(), true); !errors.Is(err, ErrWorkerQueueFull) {
		t.Fatal("full compilation queue exceeded its bound", err)
	}
	cancel()
	for range workerQueueLimit {
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatal("queued compiler escaped cancellation", err)
		}
	}
}

func TestWorkerAdmissionReturnsCapacityAfterStartFailure(t *testing.T) {
	f := newAuthorProcessFixture(t)
	node := f.s.Node
	bad := filepath.Join(f.root, "bad-executable")
	if err := os.WriteFile(bad, []byte("not an executable format"), 0700); err != nil {
		t.Fatal(err)
	}
	f.s.Node = bad
	if _, err := f.s.execute(context.Background(), []string{"collect"}, nil, time.Second); err == nil {
		t.Fatal("bad executable unexpectedly started")
	}
	f.s.admission.mu.Lock()
	active, compiling := f.s.admission.active, f.s.admission.compiling
	f.s.admission.mu.Unlock()
	if active != 0 || compiling != 0 {
		t.Fatal("startup failure retained worker budget", active, compiling)
	}
	f.s.Node = node
	f.release("healthy")
	authorResult(t, f.run(context.Background(), "collect", "healthy", time.Second), nil)
}
