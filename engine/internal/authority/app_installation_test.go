package authority

import (
	"context"
	"dev.vilox/engine/internal/appsource"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"os"
	"path/filepath"
	"testing"
)

type harmonyInstallationRecoveryFixture struct{ *appManagerTest }

func (*harmonyInstallationRecoveryFixture) Platform() string { return "harmony" }
func (*harmonyInstallationRecoveryFixture) InspectAppInstallation(context.Context, contracts.Device, providers.AppRequest, providers.AppInstallationCheckpoint) (providers.AppInstallationCheckpoint, error) {
	panic("fixture must read original source journal")
}
func (*harmonyInstallationRecoveryFixture) RetireAppInstallation(context.Context, contracts.Device, providers.AppRequest, providers.AppInstallationCheckpoint, providers.AppCommands) (providers.AppInstallationCheckpoint, error) {
	panic("Authority must never mutate on the main process")
}
func TestAppInstallationRecoveryUsesOwnedRetirementSource(t *testing.T) {
	a, p := appManagement(t)
	ctx := context.Background()
	a.providers["harmony"] = &harmonyInstallationRecoveryFixture{p}
	d, err := a.Device(ctx, "device")
	if err != nil {
		t.Fatal(err)
	}
	d.Platform = "harmony"
	d.PlatformIdentityRef = "harmony:original-device"
	if err = a.Store.Put(ctx, "device", d.DeviceID, "", d); err != nil {
		t.Fatal(err)
	}
	p.identity = func(context.Context, string) (string, error) { return "example.app", nil }
	artifact := filepath.Join(t.TempDir(), "original.hap")
	os.WriteFile(artifact, []byte("original package"), 0600)
	request := providers.AppRequest{Action: "install", Artifact: artifact, Module: "harmony-source-unknown"}
	op, err := a.ManageApp(ctx, "", "principal", "original-operation", "device", request)
	if err != nil || op.State != "unknown" || op.Resolution != "unresolved" {
		t.Fatal(op, err)
	}
	source, err := a.appSource(ctx, op)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := a.PlanAppRecovery(ctx, "", op.OperationID)
	if err != nil || plan.Status != "retirable_transaction" {
		t.Fatal(plan, err)
	}
	final, err := a.ExecuteAppRecovery(ctx, "", plan.PlanID)
	if err != nil || final.State != "unknown" || final.Resolution != "terminal_error" || p.calls() != 2 {
		t.Fatal(final, err, p.calls())
	}
	original, err := a.AppSources.Inspect(ctx, source.Binding)
	if err != nil || original.Journal.Result.Outcome != "unknown" || original.InstallationResolution == nil || string(original.InstallationResolution.Inspection.Evidence["phase0.stdout"]) != "exact original BMS refusal\n" {
		t.Fatal(original, err)
	}
	if _, err = a.ExecuteAppRecovery(ctx, "", plan.PlanID); err != nil || p.calls() != 2 {
		t.Fatal("retirement source replayed", err, p.calls())
	}
}

func unknownHarmonyInstallationForRetry(t *testing.T) (*Authority, *appManagerTest, contracts.AppOperation) {
	t.Helper()
	a, p := appManagement(t)
	ctx := context.Background()
	a.providers["harmony"] = &harmonyInstallationRecoveryFixture{p}
	d, _ := a.Device(ctx, "device")
	d.Platform = "harmony"
	d.PlatformIdentityRef = "harmony:original-device"
	if err := a.Store.Put(ctx, "device", d.DeviceID, "", d); err != nil {
		t.Fatal(err)
	}
	p.identity = func(context.Context, string) (string, error) { return "example.app", nil }
	artifact := filepath.Join(t.TempDir(), "original.hap")
	os.WriteFile(artifact, []byte("original package"), 0600)
	op, err := a.ManageApp(ctx, "", "principal", "original-operation", "device", providers.AppRequest{Action: "install", Artifact: artifact, Module: "harmony-source-unknown"})
	if err != nil || op.State != "unknown" {
		t.Fatal(op, err)
	}
	return a, p, op
}
func TestAppInstallationExplicitCleanupRetryHasNewSourceWithoutNewInstaller(t *testing.T) {
	a, p, op := unknownHarmonyInstallationForRetry(t)
	ctx := context.Background()
	os.WriteFile(filepath.Join(p.sourceRoot, "retirement-mode"), []byte("material-fail"), 0600)
	first, err := a.PlanAppRecovery(ctx, "", op.OperationID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.ExecuteAppRecovery(ctx, "", first.PlanID); err == nil {
		t.Fatal("cleanup failure hidden")
	}
	original, err := a.appSource(ctx, op)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(original.Artifact); err != nil {
		t.Fatal("failed cleanup lost original material scope", err)
	}
	next, err := a.PlanAppRecovery(ctx, "", op.OperationID)
	if err != nil || next.Status != "retirable_transaction" || next.PlanID == first.PlanID || p.calls() != 2 {
		t.Fatal(next, err, p.calls())
	}
	actions, _ := a.Store.List(ctx, "app_recovery_action", "")
	if len(actions) != 1 {
		t.Fatal("planning dispatched cleanup")
	}
	os.WriteFile(filepath.Join(p.sourceRoot, "retirement-mode"), []byte(""), 0600)
	final, err := a.ExecuteAppRecovery(ctx, "", next.PlanID)
	if err != nil || final.State != "unknown" || final.Resolution != "terminal_error" || p.calls() != 3 {
		t.Fatal(final, err, p.calls())
	}
	actions, _ = a.Store.List(ctx, "app_recovery_action", "")
	if len(actions) != 2 {
		t.Fatal("old cleanup history replaced")
	}
}

func TestAppInstallationRetirementStoppedWithoutCommandCanBePlannedAgain(t *testing.T) {
	a, p, op := unknownHarmonyInstallationForRetry(t)
	ctx := context.Background()
	os.WriteFile(filepath.Join(p.sourceRoot, "retirement-mode"), []byte("no-command"), 0600)
	first, err := a.PlanAppRecovery(ctx, "", op.OperationID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.ExecuteAppRecovery(ctx, "", first.PlanID); err == nil {
		t.Fatal("stopped retirement was reported successful")
	}
	var action appRecoveryAction
	if _, err = a.Store.Get(ctx, "app_recovery_action", first.PlanID, &action); err != nil {
		t.Fatal(err)
	}
	old, err := a.AppSources.Inspect(ctx, action.Source.Binding)
	if err != nil || !old.Closed || old.Alive || len(old.Journal.Commands) != 0 || old.Journal.Result.Outcome != "unknown" {
		t.Fatal("fixture did not stop before a retirement command", old, err)
	}
	next, err := a.PlanAppRecovery(ctx, "", op.OperationID)
	if err != nil || next.Status != "retirable_transaction" || next.PlanID == first.PlanID || p.calls() != 2 {
		t.Fatal("read-only planning did not preserve a new explicit retirement boundary", next, err, p.calls())
	}
	os.WriteFile(filepath.Join(p.sourceRoot, "retirement-mode"), []byte(""), 0600)
	final, err := a.ExecuteAppRecovery(ctx, "", next.PlanID)
	if err != nil || final.State != "unknown" || final.Resolution != "terminal_error" || p.calls() != 3 {
		t.Fatal("new retirement did not resolve only the original source", final, err, p.calls())
	}
	retained, err := a.AppSources.Inspect(ctx, action.Source.Binding)
	if err != nil || retained.Journal.Result.Outcome != "unknown" || len(retained.Journal.Commands) != 0 {
		t.Fatal("old retirement result was rewritten or replayed", retained, err)
	}
}

type installationAliveSnapshot struct{ AppSourceManager }

func (m *installationAliveSnapshot) Inspect(ctx context.Context, b appsource.Binding) (appsource.Snapshot, error) {
	s, err := m.AppSourceManager.Inspect(ctx, b)
	if b.Spec.Retire != nil {
		s.Alive = true
		s.Closed = false
	}
	return s, err
}
func TestAppInstallationCleanupRetryRejectsUnclosedUnknownOrWrongTask(t *testing.T) {
	for _, mode := range []string{"alive", "without-terminal", "wrong-task"} {
		t.Run(mode, func(t *testing.T) {
			a, p, op := unknownHarmonyInstallationForRetry(t)
			ctx := context.Background()
			fixtureMode := "material-fail"
			if mode == "without-terminal" {
				fixtureMode = mode
			}
			os.WriteFile(filepath.Join(p.sourceRoot, "retirement-mode"), []byte(fixtureMode), 0600)
			first, err := a.PlanAppRecovery(ctx, "", op.OperationID)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = a.ExecuteAppRecovery(ctx, "", first.PlanID)
			if mode == "alive" {
				a.AppSources = &installationAliveSnapshot{a.AppSources}
			}
			if mode == "wrong-task" {
				var action appRecoveryAction
				if _, err = a.Store.Get(ctx, "app_recovery_action", first.PlanID, &action); err != nil {
					t.Fatal(err)
				}
				action.Source.Binding.Spec.Retire.Installation.SourceID = "another-task"
				if err = a.Store.Put(ctx, "app_recovery_action", first.PlanID, "", action); err != nil {
					t.Fatal(err)
				}
			}
			next, err := a.PlanAppRecovery(ctx, "", op.OperationID)
			if err != nil || next.Status != "unresolved" {
				t.Fatal(next, err)
			}
			if _, err = a.ExecuteAppRecovery(ctx, "", next.PlanID); err == nil {
				t.Fatal("unqualified cleanup admitted")
			}
			actions, _ := a.Store.List(ctx, "app_recovery_action", "")
			if len(actions) != 1 || p.calls() != 2 {
				t.Fatal("another source admitted", len(actions), p.calls())
			}
		})
	}
}
