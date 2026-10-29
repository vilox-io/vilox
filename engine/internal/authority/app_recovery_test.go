package authority

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"dev.vilox/engine/internal/appsource"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

func waitApp(t *testing.T, a *Authority, id string, predicate func(contracts.AppOperation) bool) contracts.AppOperation {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		op, err := a.AppOperation(context.Background(), "", id)
		if err == nil && predicate(op) {
			return op
		}
		if time.Now().After(deadline) {
			t.Fatal("App boundary not reached", op, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func blockApp(t *testing.T, a *Authority, p *appManagerTest) (context.CancelFunc, <-chan error) {
	t.Helper()
	if err := os.MkdirAll(p.sourceRoot, 0700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(p.sourceRoot, "release"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := a.ManageApp(ctx, "", "principal", "operation", "device", providers.AppRequest{Action: "launch", AppID: "example.app", Module: "block"})
		done <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(p.sourceRoot, "started")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("source did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	return cancel, done
}
func releaseApp(t *testing.T, p *appManagerTest) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(p.sourceRoot, "release"), []byte("continue\n"), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestAppRPCDisconnectDetachesWithoutKillingOrReplaying(t *testing.T) {
	a, p := appManagement(t)
	cancel, done := blockApp(t, a, p)
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	op := waitApp(t, a, "operation", func(op contracts.AppOperation) bool { return op.State == "dispatching" })
	source, err := a.appSource(context.Background(), op)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := a.AppSources.Inspect(context.Background(), source.Binding)
	if err != nil || !snapshot.Alive {
		t.Fatal("RPC canceled platform source", snapshot, err)
	}
	if _, err := a.ManageApp(context.Background(), "", "principal", "operation", "device", providers.AppRequest{Action: "launch", AppID: "example.app", Module: "block"}); err != nil {
		t.Fatal(err)
	}
	releaseApp(t, p)
	final := waitApp(t, a, "operation", func(op contracts.AppOperation) bool { return op.State == "settled_ok" })
	if final.SourceID != op.SourceID || final.Deadline != op.Deadline || final.ReceiptID == "" || p.calls() != 1 {
		t.Fatal(final, p.calls())
	}
}

func TestAppRetirementClosesItsOwnSourceAndPreservesOriginalUnknown(t *testing.T) {
	a, p := appManagement(t)
	p.identity = func(context.Context, string) (string, error) { return "example.app", nil }
	artifact := filepath.Join(t.TempDir(), "original.apk")
	if err := os.WriteFile(artifact, []byte("original package"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	op, err := a.ManageApp(ctx, "", "principal", "operation", "device", providers.AppRequest{Action: "install", AppID: "example.app", Artifact: artifact, Module: "installer-unknown"})
	if err != nil || op.State != "unknown" || op.Resolution != "unresolved" {
		t.Fatal(op, err)
	}
	plan, err := a.PlanAppRecovery(ctx, "", op.OperationID)
	if err != nil || plan.Status != "retirable_transaction" {
		t.Fatal(plan, err)
	}
	final, err := a.ExecuteAppRecovery(ctx, "", plan.PlanID)
	if err != nil || final.State != "unknown" || final.Resolution != "retired_effects_unknown" || final.ReceiptID == "" {
		t.Fatal("retirement overwrote original outcome", final, err)
	}
	var action appRecoveryAction
	if _, err = a.Store.Get(ctx, "app_recovery_action", plan.PlanID, &action); err != nil || action.State != "settled_ok" {
		t.Fatal("retirement action retained dispatching state", action, err)
	}
	retirement, err := a.AppSources.Inspect(ctx, action.Source.Binding)
	if err != nil || !retirement.Closed || retirement.Gate != "closed" || retirement.Journal.Result == nil || retirement.Journal.Result.Outcome != "settled_ok" {
		t.Fatal("retirement source still owns resources", retirement, err)
	}
	source, err := a.appSource(ctx, final)
	if err != nil {
		t.Fatal(err)
	}
	original, err := a.AppSources.Inspect(ctx, source.Binding)
	if err != nil || original.Journal.Result.Outcome != "unknown" || original.Retirement == nil || original.Retirement.Proof != "package-installer-final:73:-115" {
		t.Fatal(original, err)
	}
	d, _ := a.Device(ctx, "device")
	if d.HoldID != "" {
		t.Fatal("proven original source retained hold", d)
	}
	if _, err = os.Stat(source.Artifact); !os.IsNotExist(err) {
		t.Fatal("committed retirement retained package snapshot", err)
	}
	for n := 0; n < 2; n++ {
		if again, e := a.ExecuteAppRecovery(ctx, "", plan.PlanID); e != nil || again.ReceiptID != final.ReceiptID {
			t.Fatal(again, e)
		}
	}
	effects, _ := os.ReadFile(filepath.Join(p.sourceRoot, "effects"))
	if string(effects) != "effect\nretirement\n" || p.calls() != 2 {
		t.Fatal("recovery replayed mutation", string(effects), p.calls())
	}
}

func TestAppFailedRetirementClosesOnlyItsOwnTerminalSource(t *testing.T) {
	for mode, state := range map[string]string{"reject": "rejected_before_effect", "terminal-error": "settled_error"} {
		t.Run(mode, func(t *testing.T) {
			a, p := appManagement(t)
			p.identity = func(context.Context, string) (string, error) { return "example.app", nil }
			artifact := filepath.Join(t.TempDir(), "original.apk")
			if err := os.WriteFile(artifact, []byte("original package"), 0600); err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			op, err := a.ManageApp(ctx, "", "principal", "operation", "device", providers.AppRequest{Action: "install", AppID: "example.app", Artifact: artifact, Module: "installer-unknown"})
			if err != nil || op.State != "unknown" {
				t.Fatal(op, err)
			}
			if err = os.WriteFile(filepath.Join(p.sourceRoot, "retirement-mode"), []byte(mode), 0600); err != nil {
				t.Fatal(err)
			}
			plan, err := a.PlanAppRecovery(ctx, "", op.OperationID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = a.ExecuteAppRecovery(ctx, "", plan.PlanID); err == nil {
				t.Fatal("failed retirement reported original resolved")
			}
			var action appRecoveryAction
			if _, err = a.Store.Get(ctx, "app_recovery_action", plan.PlanID, &action); err != nil || action.State != state {
				t.Fatal("terminal retirement remained active", action, err)
			}
			snapshot, err := a.AppSources.Inspect(ctx, action.Source.Binding)
			if err != nil || !snapshot.Closed || snapshot.Alive || snapshot.Gate != "closed" || snapshot.Journal.Result.Outcome != state {
				t.Fatal(snapshot, err)
			}
			still, _ := a.AppOperation(ctx, "", op.OperationID)
			d, _ := a.Device(ctx, "device")
			if still.State != "unknown" || still.Resolution != "unresolved" || still.ReceiptID != "" || d.HoldID != op.HoldID {
				t.Fatal("recovery failure released original uncertain effects", still, d)
			}
			if _, err = a.ExecuteAppRecovery(ctx, "", plan.PlanID); err == nil || p.calls() != 2 {
				t.Fatal("same failed retirement replayed", err, p.calls())
			}
			next, err := a.PlanAppRecovery(ctx, "", op.OperationID)
			if err != nil || next.PlanID == plan.PlanID {
				t.Fatal("failed retirement history was not reflected in plan", next, err)
			}
			if mode == "reject" && next.Status != "retirable_transaction" || mode == "terminal-error" && next.Status != "unresolved" {
				t.Fatal("new plan ignored whether retirement was dispatched", next)
			}
			if p.calls() != 2 {
				t.Fatal("planning dispatched a retirement", p.calls())
			}
			// The platform can finish the original transaction after the
			// recovery source has already rejected or failed terminally.
			if err = os.WriteFile(filepath.Join(p.sourceRoot, "remote-final"), []byte("package-installer-final:73:-115"), 0600); err != nil {
				t.Fatal(err)
			}
			final, err := a.ReconcileApp(ctx, "", op.OperationID)
			if err != nil || final.State != "unknown" || final.Resolution != "retired_effects_unknown" || final.ReceiptID == "" {
				t.Fatal("late platform finality could not retire original source", final, err)
			}
			closed, err := a.AppSources.Inspect(ctx, action.Source.Binding)
			if err != nil || !closed.Closed || closed.Journal.Result.Outcome != state || closed.Retirement != nil {
				t.Fatal("original proof was attached to terminal recovery source", closed, err)
			}
			source, err := a.appSource(ctx, final)
			if err != nil {
				t.Fatal(err)
			}
			original, err := a.AppSources.Inspect(ctx, source.Binding)
			if err != nil || original.Journal.Result.Outcome != "unknown" || original.Retirement == nil || original.Retirement.Proof != "package-installer-final:73:-115" {
				t.Fatal("original installation history was rewritten or left open", original, err)
			}
			for n := 0; n < 2; n++ {
				if again, err := a.ExecuteAppRecovery(ctx, "", plan.PlanID); err != nil || again.ReceiptID != final.ReceiptID || p.calls() != 2 {
					t.Fatal("late reconciliation replayed recovery", again, err, p.calls())
				}
			}
			if d, _ := a.Device(ctx, "device"); d.HoldID != "" {
				t.Fatal("proven finality retained original hold", d)
			}
		})
	}
}

func TestAppRecoveryNewPlanAfterPreflightRejectionDoesNotReplayOldPlan(t *testing.T) {
	a, p := appManagement(t)
	p.identity = func(context.Context, string) (string, error) { return "example.app", nil }
	artifact := filepath.Join(t.TempDir(), "original.apk")
	if err := os.WriteFile(artifact, []byte("original package"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	op, err := a.ManageApp(ctx, "", "principal", "operation", "device", providers.AppRequest{Action: "install", AppID: "example.app", Artifact: artifact, Module: "installer-unknown"})
	if err != nil || op.State != "unknown" {
		t.Fatal(op, err)
	}
	mode := filepath.Join(p.sourceRoot, "retirement-mode")
	if err = os.WriteFile(mode, []byte("reject"), 0600); err != nil {
		t.Fatal(err)
	}
	first, err := a.PlanAppRecovery(ctx, "", op.OperationID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.ExecuteAppRecovery(ctx, "", first.PlanID); err == nil {
		t.Fatal("preflight rejection resolved original transaction")
	}
	next, err := a.PlanAppRecovery(ctx, "", op.OperationID)
	if err != nil || next.Status != "retirable_transaction" || next.PlanID == first.PlanID {
		t.Fatal("preflight rejection permanently blocked recovery", next, err)
	}
	if again, err := a.PlanAppRecovery(ctx, "", op.OperationID); err != nil || again.PlanID != next.PlanID {
		t.Fatal("unchanged history created another plan", again, err)
	}
	if err = os.Remove(mode); err != nil {
		t.Fatal(err)
	}
	if _, err = a.ExecuteAppRecovery(ctx, "", first.PlanID); err == nil || p.calls() != 2 {
		t.Fatal("old plan replayed after preflight conditions changed", err, p.calls())
	}
	final, err := a.ExecuteAppRecovery(ctx, "", next.PlanID)
	if err != nil || final.State != "unknown" || final.Resolution != "retired_effects_unknown" {
		t.Fatal(final, err)
	}
	var originalAction appRecoveryAction
	if _, err = a.Store.Get(ctx, "app_recovery_action", first.PlanID, &originalAction); err != nil || originalAction.State != "rejected_before_effect" {
		t.Fatal("new plan rewrote old attempt", originalAction, err)
	}
	d, _ := a.Device(ctx, "device")
	effects, _ := os.ReadFile(filepath.Join(p.sourceRoot, "effects"))
	if d.HoldID != "" || string(effects) != "effect\nretirement\n" || p.calls() != 3 {
		t.Fatal("new plan repeated installation or retained resolved hold", d, string(effects), p.calls())
	}
}

type failedAppRecoveryClosure struct{ AppSourceManager }

func (f failedAppRecoveryClosure) Close(ctx context.Context, b appsource.Binding, r *appsource.Retirement) (appsource.Snapshot, error) {
	if b.Spec.Retire != nil {
		return appsource.Snapshot{}, errors.New("INJECTED_RECOVERY_CLOSURE_FAILURE")
	}
	return f.AppSourceManager.Close(ctx, b, r)
}

func TestAppRestartClosesRecoveryTerminalResultBeforeItsStateCAS(t *testing.T) {
	for mode, state := range map[string]string{"reject": "rejected_before_effect", "terminal-error": "settled_error"} {
		t.Run(mode, func(t *testing.T) {
			a, p := appManagement(t)
			p.identity = func(context.Context, string) (string, error) { return "example.app", nil }
			artifact := filepath.Join(t.TempDir(), "original.apk")
			if err := os.WriteFile(artifact, []byte("original package"), 0600); err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			op, err := a.ManageApp(ctx, "", "principal", "operation", "device", providers.AppRequest{Action: "install", AppID: "example.app", Artifact: artifact, Module: "installer-unknown"})
			if err != nil || op.State != "unknown" {
				t.Fatal(op, err)
			}
			if err = os.WriteFile(filepath.Join(p.sourceRoot, "retirement-mode"), []byte(mode), 0600); err != nil {
				t.Fatal(err)
			}
			plan, err := a.PlanAppRecovery(ctx, "", op.OperationID)
			if err != nil {
				t.Fatal(err)
			}
			manager := a.AppSources
			a.AppSources = failedAppRecoveryClosure{manager}
			if _, err = a.ExecuteAppRecovery(ctx, "", plan.PlanID); err == nil {
				t.Fatal("closure failure reported successful recovery")
			}
			var action appRecoveryAction
			if _, err = a.Store.Get(ctx, "app_recovery_action", plan.PlanID, &action); err != nil || action.State != "dispatching" {
				t.Fatal("test did not reach terminal-spool/before-CAS crash window", action, err)
			}
			terminal, err := manager.Inspect(ctx, action.Source.Binding)
			if err != nil || !terminal.Closed || terminal.Journal.Result == nil || terminal.Journal.Result.Outcome != state {
				t.Fatal("original recovery source has no real terminal result", terminal, err)
			}
			restarted := New(a.Store, nil, []providers.Provider{p})
			restarted.AppSources = manager
			if _, err = restarted.ReconcileApp(ctx, "", op.OperationID); err == nil {
				t.Fatal("failed recovery settled original unknown")
			}
			if _, err = a.Store.Get(ctx, "app_recovery_action", plan.PlanID, &action); err != nil || action.State != state {
				t.Fatal("restart did not import recovery terminal state", action, err)
			}
			closed, err := manager.Inspect(ctx, action.Source.Binding)
			if err != nil || !closed.Closed || closed.Gate != "closed" {
				t.Fatal("restart retained terminal recovery gate", closed, err)
			}
			still, _ := a.AppOperation(ctx, "", op.OperationID)
			d, _ := a.Device(ctx, "device")
			if still.State != "unknown" || still.Resolution != "unresolved" || d.HoldID != op.HoldID || p.calls() != 2 {
				t.Fatal("restart released or replayed original effects", still, d, p.calls())
			}
		})
	}
}

func TestAppActiveSourceKeepsSnapshotAfterRPCDetach(t *testing.T) {
	a, p := appManagement(t)
	artifact := filepath.Join(t.TempDir(), "original.apk")
	if err := os.WriteFile(artifact, []byte("original package"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(p.sourceRoot, 0700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(p.sourceRoot, "release"), 0600); err != nil {
		t.Fatal(err)
	}
	frozen := make(chan string, 1)
	p.identity = func(_ context.Context, path string) (string, error) { frozen <- path; return "example.app", nil }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, e := a.ManageApp(ctx, "", "principal", "operation", "device", providers.AppRequest{Action: "install", AppID: "example.app", Artifact: artifact, Module: "block"})
		done <- e
	}()
	path := <-frozen
	op := waitApp(t, a, "operation", func(op contracts.AppOperation) bool { return op.State == "dispatching" })
	source, err := a.appSource(context.Background(), op)
	if err != nil {
		t.Fatal(err)
	}
	for {
		s, e := a.AppSources.Inspect(context.Background(), source.Binding)
		if e != nil {
			t.Fatal(e)
		}
		if len(s.Journal.Commands) == 1 && s.Journal.Commands[0].Process != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if err = <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if raw, e := os.ReadFile(path); e != nil || string(raw) != "original package" {
		t.Fatal("live source package snapshot was deleted", string(raw), e)
	}
	releaseApp(t, p)
	waitApp(t, a, "operation", func(op contracts.AppOperation) bool { return op.State == "settled_ok" })
	if _, err = os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("closed source retained package snapshot", err)
	}
}

func TestAppFailedSourcePreparationCleansSnapshotOnlyAfterGateClosed(t *testing.T) {
	a, p := appManagement(t)
	manager := a.AppSources.(*appsource.Manager)
	manager.Executable = filepath.Join(t.TempDir(), "missing-executable")
	artifact := filepath.Join(t.TempDir(), "original.apk")
	if err := os.WriteFile(artifact, []byte("original package"), 0600); err != nil {
		t.Fatal(err)
	}
	frozen := ""
	p.identity = func(_ context.Context, path string) (string, error) { frozen = path; return "example.app", nil }
	op, err := a.ManageApp(context.Background(), "", "principal", "operation", "device", providers.AppRequest{Action: "install", AppID: "example.app", Artifact: artifact})
	if err != nil || op.State != "rejected_before_effect" || op.Resolution != "not_dispatched" {
		t.Fatal(op, err)
	}
	source, err := a.appSource(context.Background(), op)
	if err != nil {
		t.Fatal(err)
	}
	closed, err := manager.Inspect(context.Background(), source.Binding)
	if err != nil || !closed.Closed || closed.Gate != "closed" || len(closed.Journal.Commands) != 0 {
		t.Fatal(closed, err)
	}
	if _, err = os.Stat(frozen); !os.IsNotExist(err) || p.calls() != 0 {
		t.Fatal("failed source retained snapshot or dispatched", err, p.calls())
	}
}

func TestAppRestartImportsOriginalCompletionAndPreservesUnknownHistory(t *testing.T) {
	a, p := appManagement(t)
	cancel, done := blockApp(t, a, p)
	cancel()
	<-done
	op := waitApp(t, a, "operation", func(op contracts.AppOperation) bool { return op.State == "dispatching" })
	restarted := New(a.Store, nil, []providers.Provider{p})
	restarted.AppSources = a.AppSources
	if err := restarted.recoverAppOperations(context.Background()); err != nil {
		t.Fatal(err)
	}
	unknown := waitApp(t, restarted, "operation", func(op contracts.AppOperation) bool { return op.State == "unknown" })
	if unknown.Resolution != "unresolved" {
		t.Fatal(unknown)
	}
	releaseApp(t, p)
	final := waitApp(t, restarted, "operation", func(op contracts.AppOperation) bool { return op.Resolution == "terminal_ok" })
	if final.State != "unknown" || final.SourceID != op.SourceID || final.Deadline != op.Deadline || final.ReceiptID == "" || p.calls() != 1 {
		t.Fatal("restart rewrote or replayed unknown", final, p.calls())
	}
	var receipt appExecutionReceipt
	if _, err := a.Store.Get(context.Background(), "app_execution_receipt", final.ReceiptID, &receipt); err != nil || receipt.Outcome != "settled_ok" || receipt.OperationID != op.OperationID {
		t.Fatal(receipt, err)
	}
	if again, err := restarted.ReconcileApp(context.Background(), "", op.OperationID); err != nil || again.ReceiptID != final.ReceiptID || p.calls() != 1 {
		t.Fatal(again, err)
	}
}

func TestLegacyUnknownHasNoInventedSourceOrInventoryRecovery(t *testing.T) {
	a, _ := appManagement(t)
	ctx := context.Background()
	h, err := a.Acquire(ctx, "", "device", "historical", "management")
	if err != nil {
		t.Fatal(err)
	}
	op := contracts.AppOperation{OperationID: "historical", DeviceID: "device", PrincipalID: "principal", State: "unknown", Action: "install", AppID: "example.app", HoldID: h.HoldID, RequestHash: "request", EngineInstance: "old", CreatedAt: store.Now(), UpdatedAt: store.Now()}
	if err = a.Store.Put(ctx, "app_operation", op.OperationID, "", op); err != nil {
		t.Fatal(err)
	}
	plan, err := a.PlanAppRecovery(ctx, "", op.OperationID)
	if err != nil || plan.Status != "unresolved" || plan.Reason != "APP_ORIGINAL_SOURCE_NOT_RECORDED" {
		t.Fatal(plan, err)
	}
	if _, err = a.ReconcileApp(ctx, "", op.OperationID); err == nil {
		t.Fatal("inventory manufactured missing execution proof")
	}
	if _, err = a.ExecuteAppRecovery(ctx, "", plan.PlanID); err == nil {
		t.Fatal("unknown legacy source retired")
	}
	still, _ := a.Device(ctx, "device")
	if still.HoldID != h.HoldID {
		t.Fatal("legacy owner released", still)
	}
	if _, err = a.AppOperation(ctx, "different-workspace", op.OperationID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
}

type pausedAppSources struct {
	*appsource.Manager
	once    sync.Once
	entered chan struct{}
	release chan struct{}
}

func (p *pausedAppSources) Inspect(ctx context.Context, b appsource.Binding) (appsource.Snapshot, error) {
	s, err := p.Manager.Inspect(ctx, b)
	if err == nil && s.Closed && s.Journal.Result != nil {
		p.once.Do(func() { close(p.entered); <-p.release })
	}
	return s, err
}

func TestAppReceiptOwnerGenerationMismatchCannotRelease(t *testing.T) {
	a, p := appManagement(t)
	manager := a.AppSources.(*appsource.Manager)
	paused := &pausedAppSources{Manager: manager, entered: make(chan struct{}), release: make(chan struct{})}
	a.AppSources = paused
	done := make(chan struct{})
	go func() {
		_, _ = a.ManageApp(context.Background(), "", "principal", "operation", "device", providers.AppRequest{Action: "launch", AppID: "example.app"})
		close(done)
	}()
	select {
	case <-paused.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("source never completed")
	}
	d, _ := a.Device(context.Background(), "device")
	d.SessionID = "changed-generation"
	if err := a.Store.Put(context.Background(), "device", d.DeviceID, "", d); err != nil {
		t.Fatal(err)
	}
	close(paused.release)
	<-done
	op, _ := a.AppOperation(context.Background(), "", "operation")
	if _, err := a.ReconcileApp(context.Background(), "", op.OperationID); err == nil {
		t.Fatal("changed device generation released")
	}
	still, _ := a.Device(context.Background(), "device")
	if still.HoldID != op.HoldID || op.ReceiptID != "" || p.calls() != 1 {
		t.Fatal(still, op)
	}
}

func TestAppSourceReceiptBatchFailureKeepsHoldAndSnapshot(t *testing.T) {
	a, p := appManagement(t)
	sourceFile := filepath.Join(t.TempDir(), "package.apk")
	if err := os.WriteFile(sourceFile, []byte("original package"), 0600); err != nil {
		t.Fatal(err)
	}
	p.identity = func(context.Context, string) (string, error) { return "example.app", nil }
	if _, err := a.Store.DB.Exec(`CREATE TRIGGER fail_app_receipt BEFORE INSERT ON docs WHEN NEW.kind='app_execution_receipt' BEGIN SELECT RAISE(ABORT,'test disk failure'); END`); err != nil {
		t.Fatal(err)
	}
	op, err := a.ManageApp(context.Background(), "", "principal", "operation", "device", providers.AppRequest{Action: "install", Artifact: sourceFile})
	if err == nil {
		t.Fatal("failed receipt lost explicit error")
	}
	if (op.State != "dispatching" && op.State != "unknown") || op.ReceiptID != "" {
		t.Fatal("uncommitted outcome published", op)
	}
	source, err := a.appSource(context.Background(), op)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(source.Artifact); err != nil {
		t.Fatal("failed receipt lost snapshot", err)
	}
	d, _ := a.Device(context.Background(), "device")
	if d.HoldID != op.HoldID {
		t.Fatal("failed receipt released device")
	}
	if _, err = a.Store.DB.Exec(`DROP TRIGGER fail_app_receipt`); err != nil {
		t.Fatal(err)
	}
	root := a.Store.Root
	a.Store.Close()
	reopened, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	restarted := New(reopened, nil, []providers.Provider{p})
	restarted.AppSources = a.AppSources
	if err = restarted.recoverAppOperations(context.Background()); err != nil {
		t.Fatal(err)
	}
	final, _ := restarted.AppOperation(context.Background(), "", op.OperationID)
	if final.State != "unknown" || final.Resolution != "terminal_ok" || final.ReceiptID == "" || p.calls() != 1 {
		t.Fatal(final)
	}
	if _, err = os.Stat(source.Artifact); !os.IsNotExist(err) {
		t.Fatal("closed source retained snapshot", err)
	}
}
