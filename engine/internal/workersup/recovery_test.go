package workersup

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/processgroup"
	"dev.vilox/engine/internal/store"
)

func recoveryTestSupervisor(t *testing.T) (*Supervisor, *store.Store) {
	t.Helper()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return &Supervisor{Store: db}, db
}

func putRecoveryClosure(t *testing.T, db *store.Store, closure contracts.ResourceClosure) {
	t.Helper()
	err := db.Batch(context.Background(), []store.Doc{{
		Kind: "closure", ID: closure.ResourceID, Workspace: "recovery_test", Value: closure, CreateOnly: true,
	}}, "worker.start_planned", closure.OwnerID, nil)
	if err != nil {
		t.Fatal(err)
	}
}

func readRecoveryClosure(t *testing.T, db *store.Store, id string) contracts.ResourceClosure {
	t.Helper()
	var closure contracts.ResourceClosure
	if _, err := db.Get(context.Background(), "closure", id, &closure); err != nil {
		t.Fatal(err)
	}
	return closure
}

func startRecoveryProcess(t *testing.T) (*exec.Cmd, <-chan struct{}) {
	t.Helper()
	cmd := exec.Command("sleep", "30")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	reaped := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(reaped)
	}()
	t.Cleanup(func() {
		select {
		case <-reaped:
			return
		default:
		}
		_ = processgroup.Signal(cmd.Process.Pid, syscall.SIGKILL)
		<-reaped
	})
	return cmd, reaped
}

func TestRecoverRetiresLiveWorkerGroup(t *testing.T) {
	ctx := context.Background()
	sup, db := recoveryTestSupervisor(t)
	cmd, reaped := startRecoveryProcess(t)
	pgid := cmd.Process.Pid
	closure := contracts.ResourceClosure{
		ResourceID: "worker-live", Kind: "worker_process", OwnerScope: "studio", OwnerID: "worker-live",
		Status: "pending", Metadata: map[string]any{"processGroupId": pgid},
	}
	putRecoveryClosure(t, db, closure)

	if err := sup.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-reaped:
	case <-time.After(5 * time.Second):
		t.Fatal("recovered worker process was not reaped")
	}
	if err := processgroup.Wait(pgid, time.Now().Add(5*time.Second)); err != nil {
		t.Fatalf("worker process group still alive: %v", err)
	}
	stored := readRecoveryClosure(t, db, closure.ResourceID)
	if stored.Status != "closed" || stored.ProofRef != fmt.Sprintf("engine-restart:%d", pgid) {
		t.Fatalf("closure after recovery = %#v", stored)
	}
	sources, err := db.WorkerSourcesForRecovery(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(sources) != 0 {
		t.Fatalf("recovered closure remains a source: %#v", sources)
	}
}

func TestRecoverClosesDeadWorkerGroup(t *testing.T) {
	ctx := context.Background()
	sup, db := recoveryTestSupervisor(t)
	cmd, reaped := startRecoveryProcess(t)
	pgid := cmd.Process.Pid
	if err := processgroup.Signal(pgid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	<-reaped
	if err := processgroup.Wait(pgid, time.Now().Add(5*time.Second)); err != nil {
		t.Fatalf("worker process group did not exit: %v", err)
	}
	closure := contracts.ResourceClosure{
		ResourceID: "context-dead", Kind: "worker_context", OwnerScope: "attempt", OwnerID: "attempt-dead",
		Status: "pending", Metadata: map[string]any{"processGroupId": pgid},
	}
	putRecoveryClosure(t, db, closure)

	if err := sup.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	stored := readRecoveryClosure(t, db, closure.ResourceID)
	if stored.Status != "closed" || stored.ProofRef != fmt.Sprintf("engine-restart:%d", pgid) {
		t.Fatalf("closure after recovery = %#v", stored)
	}
}

func TestRecoverClosesWorkerWithoutProcessGroup(t *testing.T) {
	ctx := context.Background()
	sup, db := recoveryTestSupervisor(t)
	closure := contracts.ResourceClosure{
		ResourceID: "worker-invalid", Kind: "worker_process", OwnerScope: "studio", OwnerID: "worker-invalid",
		Status: "pending", Metadata: map[string]any{"processGroupId": "not-a-pid"},
	}
	putRecoveryClosure(t, db, closure)

	if err := sup.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	stored := readRecoveryClosure(t, db, closure.ResourceID)
	if stored.Status != "closed" || stored.ProofRef != "engine-restart:invalid-pgid" {
		t.Fatalf("closure after recovery = %#v", stored)
	}
}

func TestNewWorkerStartsAfterRecovery(t *testing.T) {
	ctx := context.Background()
	sup, db := recoveryTestSupervisor(t)
	stale := contracts.ResourceClosure{
		ResourceID: "worker-stale", Kind: "worker_process", OwnerScope: "studio", OwnerID: "worker-stale",
		Status: "pending", Metadata: map[string]any{"processGroupId": "not-a-pid"},
	}
	putRecoveryClosure(t, db, stale)
	if err := sup.Recover(ctx); err != nil {
		t.Fatal(err)
	}

	node, err := exec.LookPath("true")
	if err != nil {
		t.Skip("true executable unavailable")
	}
	bootstrap := filepath.Join(t.TempDir(), "bootstrap.js")
	if err := os.WriteFile(bootstrap, nil, 0600); err != nil {
		t.Fatal(err)
	}
	sup.Node, sup.Bootstrap = node, bootstrap
	_, _ = sup.execute(ctx, []string{"collect"}, nil, 5*time.Second)

	raw, err := db.List(ctx, "closure", "")
	if err != nil {
		t.Fatal(err)
	}
	started := false
	for _, body := range raw {
		var closure contracts.ResourceClosure
		if err := contracts.DecodeJSON(body, &closure); err != nil {
			t.Fatal(err)
		}
		if closure.ResourceID != stale.ResourceID && closure.Kind == "worker_process" && strings.HasPrefix(closure.ProofRef, "worker-group-retired:") {
			started = true
		}
	}
	if !started {
		t.Fatalf("new worker did not start after recovery")
	}
}
