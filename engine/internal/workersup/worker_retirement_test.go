package workersup

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestWorkerRetirementDoesNotTreatWaitFailureAsProcessExit(t *testing.T) {
	pending := contracts.ResourceClosure{ResourceID: "attempt:worker", OwnerScope: "attempt", OwnerID: "attempt", Status: "pending"}
	unresolved, err := workerRetirementClosure(pending, nil, nil, nil)
	if err == nil || unresolved.Status != "unresolved" || unresolved.ProofRef != "" {
		t.Fatal(unresolved, err)
	}
	unstarted, err := workerRetirementClosure(pending, errors.New("fixture-start-failed"), nil, nil)
	if err != nil || unstarted.Status != "closed" || unstarted.ProofRef != "worker-not-started:attempt" {
		t.Fatal(unstarted, err)
	}
	cmd := exec.Command("node", "-e", "process.exit(7)")
	if err := cmd.Run(); err == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 7 {
		t.Fatal("nonzero exit fixture failed", err)
	}
	blocked, err := workerRetirementClosure(pending, nil, cmd.ProcessState, ErrWorkerGroupUnconfirmed)
	if !errors.Is(err, ErrWorkerGroupUnconfirmed) || blocked.Status != "unresolved" || blocked.ProofRef != "" {
		t.Fatal("parent exit was mistaken for group retirement", blocked, err)
	}
	closed, err := workerRetirementClosure(pending, nil, cmd.ProcessState, nil)
	if err != nil || closed.Status != "closed" || closed.ProofRef != "worker-group-retired:attempt" {
		t.Fatal(closed, err)
	}
}

func TestWorkerRetirementRequiresActualWaitAfterCancellation(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	run := contracts.Run{RunID: "run", WorkspaceID: "w"}
	attempt := contracts.Attempt{AttemptID: "attempt", RunID: "run", DeviceID: "device"}
	if err := db.Put(ctx, "run", run.RunID, "w", run); err != nil {
		t.Fatal(err)
	}
	if err := db.Put(ctx, "attempt", attempt.AttemptID, "w", attempt); err != nil {
		t.Fatal(err)
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	started, stopping, release := filepath.Join(dir, "started"), filepath.Join(dir, "stopping"), filepath.Join(dir, "release")
	script := fmt.Sprintf(`import fs from 'node:fs'; process.on('SIGTERM',()=>{fs.writeFileSync(%q,'stopping');const timer=setInterval(()=>{if(fs.existsSync(%q)){clearInterval(timer);process.exit(0)}},5)});fs.writeFileSync(%q,'started');setInterval(()=>{},1000);`, stopping, release, started)
	bootstrap := filepath.Join(dir, "worker.mjs")
	if err := os.WriteFile(bootstrap, []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	s := &Supervisor{Store: db, Node: node, Bootstrap: bootstrap}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := s.executeOwned(runCtx, attempt.AttemptID, nil, nil, 10*time.Second); done <- err }()
	waitFile := func(path string) {
		t.Helper()
		deadline := time.After(3 * time.Second)
		for {
			if _, err := os.Stat(path); err == nil {
				return
			}
			select {
			case <-deadline:
				t.Fatal("worker did not reach barrier", path)
			case <-time.After(5 * time.Millisecond):
			}
		}
	}
	t.Cleanup(func() { os.WriteFile(release, []byte("release"), 0600) })
	waitFile(started)
	cancel()
	waitFile(stopping)
	var pending contracts.ResourceClosure
	if _, err := db.Get(ctx, "closure", "attempt:worker", &pending); err != nil || pending.Status != "pending" || pending.ProofRef != "" {
		t.Fatal("cancellation was mistaken for Wait", pending, err)
	}
	select {
	case err := <-done:
		t.Fatal("worker returned before its process exited", err)
	default:
	}
	if err := os.WriteFile(release, []byte("release"), 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Wait did not finish")
	}
	var closed contracts.ResourceClosure
	if _, err := db.Get(ctx, "closure", "attempt:worker", &closed); err != nil || closed.Status != "closed" || closed.ProofRef != "worker-group-retired:attempt" {
		t.Fatal(closed, err)
	}
}
