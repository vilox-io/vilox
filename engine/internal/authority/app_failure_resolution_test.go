package authority

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"dev.vilox/engine/internal/appsource"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

type lateFailureAppManager struct {
	*appManagerTest
	interpretations atomic.Int32
}

func (p *lateFailureAppManager) InterpretAppFailure(d contracts.Device, r providers.AppRequest, c providers.Command, stdout, stderr []byte) (*providers.AppTerminalError, error) {
	p.interpretations.Add(1)
	if d.DeviceID != "device" || (r.Action != "install" && r.Action != "launch") || r.Module != "late-failure" || c.Tool != "/bin/sh" || len(c.Args) != 5 || c.Args[3] != p.sourceRoot || c.Args[4] != "late-failure" || string(stdout) != "complete" || len(stderr) != 0 {
		return nil, errors.New("ORIGINAL_PLATFORM_FAILURE_UNCONFIRMED")
	}
	return &providers.AppTerminalError{Code: "PLATFORM_TERMINAL_REFUSAL", Proof: "original-platform-terminal-refusal", Stdout: stdout, Stderr: stderr}, nil
}

func lateFailureOperation(t *testing.T) (*Authority, *lateFailureAppManager, contracts.AppOperation, appSourceRecord, []byte) {
	t.Helper()
	return lateFailureOperationAction(t, "install")
}

func lateFailureOperationAction(t *testing.T, action string) (*Authority, *lateFailureAppManager, contracts.AppOperation, appSourceRecord, []byte) {
	t.Helper()
	a, p := appManagement(t)
	platform := &lateFailureAppManager{appManagerTest: p}
	a.providers["android"] = platform
	p.identity = func(context.Context, string) (string, error) { return "example.app", nil }
	artifact := ""
	if action == "install" {
		artifact = filepath.Join(t.TempDir(), "original.apk")
		if err := os.WriteFile(artifact, []byte("original package"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	op, err := a.ManageApp(context.Background(), "", "principal", "operation", "device", providers.AppRequest{Action: action, AppID: "example.app", Artifact: artifact, Module: "late-failure"})
	if err != nil || op.State != "unknown" || op.Resolution != "unresolved" {
		t.Fatal(op, err)
	}
	source, err := a.appSource(context.Background(), op)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(p.sourceRoot, op.SourceID, "journal.json"))
	if err != nil {
		t.Fatal(err)
	}
	return a, platform, op, source, raw
}

func TestLaunchLatePlatformFailureReleasesOnlyItsOriginalOwner(t *testing.T) {
	a, p, op, source, original := lateFailureOperationAction(t, "launch")
	ctx := context.Background()
	final, err := a.ReconcileApp(ctx, "", op.OperationID)
	if err != nil || final.State != "unknown" || final.ErrorCode != op.ErrorCode || final.Resolution != "terminal_error" || final.ReceiptID == "" || p.calls() != 1 {
		t.Fatal("launch failure was replayed or lost its history", final, err, p.calls())
	}
	var receipt appExecutionReceipt
	if _, err = a.Store.Get(ctx, "app_execution_receipt", final.ReceiptID, &receipt); err != nil || receipt.Outcome != "settled_error" || receipt.SourceID != op.SourceID {
		t.Fatal(receipt, err)
	}
	d, err := a.Device(ctx, op.DeviceID)
	if err != nil || d.HoldID != "" {
		t.Fatal("closed launch retained ownership", d, err)
	}
	restarted := New(a.Store, nil, []providers.Provider{p})
	restarted.AppSources = a.AppSources
	if again, err := restarted.ReconcileApp(ctx, "", op.OperationID); err != nil || again.ReceiptID != final.ReceiptID || p.calls() != 1 {
		t.Fatal("restart repeated launch or interpretation", again, err, p.calls())
	}
	after, err := os.ReadFile(filepath.Join(p.sourceRoot, op.SourceID, "journal.json"))
	if err != nil || !bytes.Equal(original, after) {
		t.Fatal("launch failure changed original journal", err)
	}
	if source.Artifact != "" {
		t.Fatal("launch source acquired an unrelated artifact", source.Artifact)
	}
}

func TestAppLatePlatformFailureResolvesOriginalWithoutReplay(t *testing.T) {
	a, p, op, source, original := lateFailureOperation(t)
	ctx := context.Background()
	plan, err := a.PlanAppRecovery(ctx, "", op.OperationID)
	if err != nil || plan.Status != "reconcilable" {
		t.Fatal(plan, err)
	}
	final, err := a.ExecuteAppRecovery(ctx, "", plan.PlanID)
	if err != nil || final.State != "unknown" || final.ErrorCode != op.ErrorCode || final.Resolution != "terminal_error" || final.ReceiptID == "" || p.calls() != 1 {
		t.Fatal("failure erased history or replayed effect", final, err, p.calls())
	}
	var receipt appExecutionReceipt
	if _, err = a.Store.Get(ctx, "app_execution_receipt", final.ReceiptID, &receipt); err != nil || receipt.Outcome != "settled_error" || receipt.ErrorCode != "PLATFORM_TERMINAL_REFUSAL" || receipt.Proof != "original-platform-terminal-refusal" || receipt.SourceID != op.SourceID {
		t.Fatal(receipt, err)
	}
	closed, err := a.AppSources.Inspect(ctx, source.Binding)
	if err != nil || closed.Resolution == nil || closed.Gate != "closed" || !closed.Closed || closed.Journal.Result.Outcome != "unknown" {
		t.Fatal(closed, err)
	}
	d, _ := a.Device(ctx, "device")
	if d.HoldID != "" {
		t.Fatal("terminal failure retained device", d)
	}
	if _, err = os.Stat(source.Artifact); !os.IsNotExist(err) {
		t.Fatal("receipt committed but frozen artifact retained", err)
	}
	beforeCalls := p.interpretations.Load()
	restarted := New(a.Store, nil, []providers.Provider{p})
	restarted.AppSources = a.AppSources
	for n := 0; n < 2; n++ {
		again, err := restarted.ReconcileApp(ctx, "", op.OperationID)
		if err != nil || again.ReceiptID != final.ReceiptID || again.State != "unknown" || p.calls() != 1 {
			t.Fatal(again, err, p.calls())
		}
	}
	if p.interpretations.Load() != beforeCalls {
		t.Fatal("resolved operation was interpreted again")
	}
	after, _ := os.ReadFile(filepath.Join(p.sourceRoot, op.SourceID, "journal.json"))
	if !bytes.Equal(original, after) {
		t.Fatal("formal recovery rewrote original journal")
	}
}

type failAfterAppResolutionAppend struct{ AppSourceManager }

func (f failAfterAppResolutionAppend) ResolveFailure(ctx context.Context, b appsource.Binding, c appsource.CommandResult, r appsource.Result) (appsource.Snapshot, error) {
	s, err := f.AppSourceManager.ResolveFailure(ctx, b, c, r)
	if err != nil {
		return s, err
	}
	return s, errors.New("INJECTED_AFTER_FAILURE_RESOLUTION_APPEND")
}

func TestAppRestartImportsFailureResolutionBeforeReceiptCommit(t *testing.T) {
	a, p, op, source, original := lateFailureOperation(t)
	ctx := context.Background()
	manager := a.AppSources
	a.AppSources = failAfterAppResolutionAppend{manager}
	plan, err := a.PlanAppRecovery(ctx, "", op.OperationID)
	if err != nil || plan.Status != "reconcilable" {
		t.Fatal(plan, err)
	}
	if _, err = a.ExecuteAppRecovery(ctx, "", plan.PlanID); err == nil {
		t.Fatal("injected closure interruption reported resolved")
	}
	still, _ := a.AppOperation(ctx, "", op.OperationID)
	d, _ := a.Device(ctx, "device")
	if still.Resolution != "unresolved" || still.ReceiptID != "" || d.HoldID != op.HoldID {
		t.Fatal("failed receipt import released hold", still, d)
	}
	closed, err := manager.Inspect(ctx, source.Binding)
	if err != nil || closed.Resolution == nil || closed.Gate != "closed" {
		t.Fatal(closed, err)
	}
	// The durable interpretation suffices after restart; no fresh platform call
	// or provider interpretation is needed to import the exact append.
	restarted := New(a.Store, nil, []providers.Provider{p.appManagerTest})
	restarted.AppSources = manager
	if err = restarted.recoverAppOperations(ctx); err != nil {
		t.Fatal(err)
	}
	final, err := restarted.AppOperation(ctx, "", op.OperationID)
	if err != nil || final.State != "unknown" || final.Resolution != "terminal_error" || final.ReceiptID == "" || p.calls() != 1 {
		t.Fatal(final, err, p.calls())
	}
	after, _ := os.ReadFile(filepath.Join(p.sourceRoot, op.SourceID, "journal.json"))
	if !bytes.Equal(original, after) {
		t.Fatal("restart changed original uncertainty")
	}
}

func TestAppLateFailureDoesNotReleaseChangedOwnerOrGeneration(t *testing.T) {
	for _, change := range []string{"owner", "session"} {
		t.Run(change, func(t *testing.T) {
			a, p, op, source, _ := lateFailureOperation(t)
			ctx := context.Background()
			d, _ := a.Device(ctx, "device")
			if change == "owner" {
				d.HoldID = "other-hold"
			} else {
				d.SessionID = "other-session"
			}
			if err := a.Store.Put(ctx, "device", d.DeviceID, "", d); err != nil {
				t.Fatal(err)
			}
			plan, err := a.PlanAppRecovery(ctx, "", op.OperationID)
			if err != nil || plan.Status == "reconcilable" {
				t.Fatal("changed generation planned as reconcilable", plan, err)
			}
			if _, err = a.ReconcileApp(ctx, "", op.OperationID); err == nil {
				t.Fatal("changed owner resolved")
			}
			s, err := a.AppSources.Inspect(ctx, source.Binding)
			if err != nil || s.Resolution != nil || s.Gate != "dispatched" || p.calls() != 1 {
				t.Fatal("changed owner appended resolution or replayed", s, err)
			}
		})
	}
}
