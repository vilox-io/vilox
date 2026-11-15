package authority

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	testdevice "dev.vilox/engine/internal/testsupport/device"
)

type replacementFixture struct {
	failHost, failResource, failPlan, failChild bool
	cancelChild                                 context.CancelFunc
	*testdevice.Provider
	a                            *Authority
	retired, inspected, prepared int
	lost                         bool
	terminal                     providers.ExecutorRetirement
	order                        []string
}

func (p *replacementFixture) PlanPreparation(_ context.Context, r contracts.PreparationRecord, prep providers.Preparation) (contracts.PreparationRecord, error) {
	if p.failPlan {
		return r, errors.New("fixture preflight failed before child admission")
	}
	hash, err := providers.ArtifactHash(prep.Artifact)
	if err != nil {
		return r, err
	}
	r.Parameters["artifactHash"] = hash
	providers.AddStep(&r, "launch", "android_native_process", "native_launcher")
	return r, nil
}
func (p *replacementFixture) ExecutePreparation(ctx context.Context, r contracts.PreparationRecord, index int) (providers.PreparationResult, error) {
	var durable contracts.PreparationRecord
	if _, err := p.a.Store.Get(ctx, "preparation", r.PreparationID, &durable); err != nil {
		return providers.PreparationResult{}, err
	}
	if durable.Steps[index].State != "dispatching" {
		return providers.PreparationResult{}, errors.New("missing FULL preparation intent")
	}
	p.prepared++
	p.order = append(p.order, "prepare")
	result, err := p.Provider.ExecutePreparation(ctx, r, index)
	result.Resources = providers.FinishedResources(r, index, "fixture-launch-receipt", true)
	if p.cancelChild != nil {
		p.cancelChild()
	}
	if p.failChild {
		err = errors.New("fixture lost launch reply")
	}
	return result, err
}
func (p *replacementFixture) ClosePreparationResource(ctx context.Context, r contracts.PreparationRecord, res contracts.ResourceClosure) (string, error) {
	p.order = append(p.order, "close:"+res.Kind)
	if p.failHost && res.Kind == "native_launcher" || p.failResource && res.Kind == "private_material" {
		return "", errors.New("fixture owned source not yet closed")
	}
	return p.Provider.ClosePreparationResource(ctx, r, res)
}
func (p *replacementFixture) PlanExecutorReplacement(_ context.Context, r contracts.PreparationRecord, id string) (providers.ExecutorReplacementScope, error) {
	return providers.ExecutorReplacementScope{Device: r.BaseDevice, Hardware: r.BaseDevice.PlatformIdentityRef, PreparationID: r.PreparationID, ReplacementID: id, UserID: "0", Boot: "frozen-real-boot", PackageID: "dev.vilox.mobile"}, nil
}
func (p *replacementFixture) RetireExecutor(ctx context.Context, s providers.ExecutorReplacementScope) (providers.ExecutorRetirement, error) {
	var durable executorReplacement
	if _, err := p.a.Store.Get(ctx, "executor_replacement", s.ReplacementID, &durable); err != nil {
		return providers.ExecutorRetirement{}, err
	}
	if durable.Public.State != "uninstalling" {
		return providers.ExecutorRetirement{}, errors.New("missing FULL uninstall intent")
	}
	var prior contracts.PreparationRecord
	if _, err := p.a.Store.Get(ctx, "preparation", s.PreparationID, &prior); err != nil {
		return providers.ExecutorRetirement{}, err
	}
	for _, r := range prior.Resources {
		if r.Kind == "native_launcher" && (r.Status != "closed" || r.ProofRef == "") {
			return providers.ExecutorRetirement{}, errors.New("host producer still live")
		}
	}
	p.retired++
	p.order = append(p.order, "uninstall")
	if p.lost {
		return providers.ExecutorRetirement{}, errors.New("lost official response")
	}
	return p.terminal, nil
}
func (p *replacementFixture) InspectExecutorRetirement(context.Context, providers.ExecutorReplacementScope) (providers.ExecutorRetirement, error) {
	p.inspected++
	if p.lost {
		return providers.ExecutorRetirement{}, errors.New("original receipt not available")
	}
	return p.terminal, nil
}
func replacementSetup(t *testing.T) (*Authority, *replacementFixture, contracts.Device, string) {
	t.Helper()
	a, p, h := setup(t)
	ctx := context.Background()
	if err := a.Release(ctx, "w", h.HoldID); err != nil {
		t.Fatal(err)
	}
	f := &replacementFixture{Provider: p, a: a, terminal: providers.ExecutorRetirement{Terminal: true, Proof: "android-executor-package-retired:already_absent:fixture"}}
	a.providers["android"] = f
	artifact := filepath.Join(t.TempDir(), "mobile.apk")
	if err := os.WriteFile(artifact, []byte("fixture signed artifact"), 0600); err != nil {
		t.Fatal(err)
	}
	prepared, err := a.Prepare(ctx, h.DeviceID, providers.Preparation{WorkspaceID: "w", Artifact: artifact})
	if err != nil {
		t.Fatal(err)
	}
	d := prepared.Device
	d.Fenced = true
	if err = a.Store.Put(ctx, "device", d.DeviceID, "", d); err != nil {
		t.Fatal(err)
	}
	f.order = nil
	f.prepared = 0
	return a, f, d, artifact
}
func planReplacement(t *testing.T, a *Authority, d contracts.Device, artifact, id string) contracts.ExecutorReplacement {
	t.Helper()
	r, err := a.PlanExecutorReplacement(context.Background(), "w", "real-owner", id, d.DeviceID, d.PreparationID, artifact, "")
	if err != nil {
		t.Fatal(err)
	}
	return r
}
func executeReplacement(t *testing.T, a *Authority, id string) contracts.ExecutorReplacement {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	r, err := a.ExecuteExecutorReplacement(ctx, "w", "real-owner", id)
	if err != nil {
		t.Fatal(r, err)
	}
	return r
}
func TestExecutorReplacementRetiresPackageAndUsesUniquePreparationWriter(t *testing.T) {
	a, p, d, artifact := replacementSetup(t)
	original := contracts.NativeInput{InputID: "old-unknown", DeviceID: d.DeviceID, SessionID: "old-session", Settlement: "interrupted"}
	if err := a.Store.Put(context.Background(), "input", original.InputID, "w", original); err != nil {
		t.Fatal(err)
	}
	frozen := planReplacement(t, a, d, artifact, "replace-one")
	if again := planReplacement(t, a, d, artifact, "replace-one"); !reflect.DeepEqual(frozen, again) {
		t.Fatal("plan changed", again)
	}
	done := executeReplacement(t, a, frozen.ReplacementID)
	if done.State != "completed" {
		var child contracts.PreparationRecord
		a.Store.Get(context.Background(), "preparation", frozen.NewPreparationID, &child)
		t.Logf("child: %+v", child)
		t.Fatal(done)
	}
	var child contracts.PreparationRecord
	if _, err := a.Store.Get(context.Background(), "preparation", frozen.NewPreparationID, &child); err != nil || child.State != "completed" {
		t.Fatal(child, err)
	}
	current, _ := a.Device(context.Background(), d.DeviceID)
	if current.PreparationID != frozen.NewPreparationID || current.Fenced {
		t.Fatal(current)
	}
	var owner replacementOwner
	if _, err := a.Store.Get(context.Background(), "executor_replacement_owner", d.DeviceID, &owner); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("owner retained", owner, err)
	}
	var old contracts.NativeInput
	a.Store.Get(context.Background(), "input", original.InputID, &old)
	if !reflect.DeepEqual(old, original) {
		t.Fatal("old input rewritten", old)
	}
	if p.retired != 1 || p.prepared != 1 || !reflect.DeepEqual(p.order, []string{"close:native_launcher", "uninstall", "prepare"}) {
		t.Fatal(p.retired, p.prepared, p.order)
	}
	if again := executeReplacement(t, a, frozen.ReplacementID); again.State != "completed" || p.retired != 1 || p.prepared != 1 {
		t.Fatal(again, p.order)
	}
}
func TestExecutorReplacementUnknownQueriesOriginalWithoutReplay(t *testing.T) {
	a, p, d, artifact := replacementSetup(t)
	frozen := planReplacement(t, a, d, artifact, "replace-lost")
	p.lost = true
	unknown := executeReplacement(t, a, frozen.ReplacementID)
	if unknown.State != "unknown" {
		t.Fatal(unknown)
	}
	for i := 0; i < 2; i++ {
		if r := executeReplacement(t, a, frozen.ReplacementID); r.State != "unknown" {
			t.Fatal(r)
		}
	}
	if p.retired != 1 || p.prepared != 0 {
		t.Fatal(p.retired, p.prepared)
	}
	if _, err := a.Prepare(context.Background(), d.DeviceID, providers.Preparation{WorkspaceID: "w", Artifact: artifact}); err == nil {
		t.Fatal("normal prepare bypassed owner")
	}
	if _, err := a.ClosePreparationResources(context.Background(), "w", d.PreparationID); err == nil {
		t.Fatal("normal close stole owner")
	}
	p.lost = false
	a = New(a.Store, a.Evidence, []providers.Provider{p})
	p.a = a
	r, err := a.ExecutorReplacement(context.Background(), "w", "real-owner", frozen.ReplacementID)
	if err != nil || r.State != "retired" || p.retired != 1 || p.prepared != 0 {
		t.Fatal(r, err)
	}
	if r = executeReplacement(t, a, frozen.ReplacementID); r.State != "completed" || p.retired != 1 || p.prepared != 1 {
		t.Fatal(r, p.order)
	}
}
func TestExecutorReplacementRejectsChangedOwnerBeforeAnyEffect(t *testing.T) {
	for _, change := range []string{"preparation-revision", "user", "workspace", "hardware", "carrier", "connection-generation", "boot", "session", "epoch", "fence", "input-sequence", "kind", "os", "architectures", "preparation", "hold", "active-input", "artifact", "principal", "other-task"} {
		t.Run(change, func(t *testing.T) {
			a, p, d, artifact := replacementSetup(t)
			frozen := planReplacement(t, a, d, artifact, "replace-conflict")
			switch change {
			case "principal":
				if _, err := a.ExecuteExecutorReplacement(context.Background(), "w", "other-person", frozen.ReplacementID); err == nil {
					t.Fatal("cross principal")
				}
				return
			case "artifact":
				os.WriteFile(artifact, []byte("replaced bytes"), 0600)
			case "other-task":
				a.Store.Put(context.Background(), "executor_replacement_owner", d.DeviceID, "w", replacementOwner{"other-task", "other-person", "w"})
			case "preparation-revision", "user":
				var prior contracts.PreparationRecord
				if _, err := a.Store.Get(t.Context(), "preparation", d.PreparationID, &prior); err != nil {
					t.Fatal(err)
				}
				if change == "user" {
					prior.BindingProof = map[string]any{"androidUserId": "10"}
				} else {
					prior.Resources[0].Status = "unresolved"
					prior.Resources[0].Reason = "original host ownership changed"
				}
				if err := a.Store.Put(t.Context(), "preparation", prior.PreparationID, "w", prior); err != nil {
					t.Fatal(err)
				}
			case "workspace":
				var workspace contracts.Workspace
				if _, err := a.Store.Get(t.Context(), "workspace", "w", &workspace); err != nil {
					t.Fatal(err)
				}
				workspace.Apps["android"] = "different.authorized.app"
				if err := a.Store.Put(t.Context(), "workspace", "w", "w", workspace); err != nil {
					t.Fatal(err)
				}
			default:
				switch change {
				case "hardware":
					d.PlatformIdentityRef = "other-hardware"
				case "carrier":
					d.DebugTarget = "other-transport"
				case "connection-generation":
					d.ConnectionGeneration = "other-connection"
				case "boot":
					d.BootIdentity = "other-boot"
				case "session":
					d.SessionID = "other-session"
				case "epoch":
					d.Epoch = "other-epoch"
				case "fence":
					d.Fenced = !d.Fenced
				case "input-sequence":
					d.NativeSequence++
				case "kind":
					d.Kind = "physical"
				case "os":
					d.OSVersion = "changed OS"
				case "architectures":
					d.Architectures = []string{"changed-ABI"}
				case "preparation":
					d.PreparationID = "other-preparation"
				case "hold":
					d.HoldID = "other-hold"
				case "active-input":
					d.ActiveInputID = "other-input"
				}
				a.Store.Put(context.Background(), "device", d.DeviceID, "", d)
			}
			if _, err := a.ExecuteExecutorReplacement(context.Background(), "w", "real-owner", frozen.ReplacementID); err == nil {
				t.Fatal("changed scope accepted", change)
			}
			if p.retired != 0 || p.prepared != 0 || len(p.order) != 0 {
				t.Fatal("effects before rejection", p.order)
			}
		})
	}
}
func TestExecutorReplacementTerminalFailureDoesNotRetireOldProcess(t *testing.T) {
	a, p, d, artifact := replacementSetup(t)
	frozen := planReplacement(t, a, d, artifact, "replace-failed")
	p.terminal = providers.ExecutorRetirement{Terminal: true, ErrorCode: "ANDROID_EXECUTOR_UNINSTALL_FAILED"}
	result := executeReplacement(t, a, frozen.ReplacementID)
	if result.State != "failed" || result.ErrorCode != "ANDROID_EXECUTOR_UNINSTALL_FAILED" {
		t.Fatal(result)
	}
	for i := 0; i < 2; i++ {
		executeReplacement(t, a, frozen.ReplacementID)
	}
	if p.retired != 1 || p.prepared != 0 {
		t.Fatal(p.order)
	}
	var old contracts.PreparationRecord
	a.Store.Get(context.Background(), "preparation", d.PreparationID, &old)
	for _, r := range old.Resources {
		if r.Kind == "android_native_process" && r.Status == "closed" {
			t.Fatal("failed uninstall retired process", r)
		}
	}
}

func TestExecutorReplacementEveryAdmittedPhaseHasAnExplicitExit(t *testing.T) {
	for _, phase := range []string{"host", "resources", "prepare-no-child", "prepare-with-child"} {
		t.Run(phase, func(t *testing.T) {
			a, p, d, artifact := replacementSetup(t)
			if phase == "resources" {
				var old contracts.PreparationRecord
				rev, err := a.Store.Get(t.Context(), "preparation", d.PreparationID, &old)
				if err != nil {
					t.Fatal(err)
				}
				id := old.PreparationID + ":private_material"
				old.Resources = append(old.Resources, contracts.ResourceClosure{ResourceID: id, Kind: "private_material", OwnerScope: "studio", OwnerID: old.PreparationID, DeviceID: d.DeviceID, Status: "pending"})
				old.Steps[0].ResourceIDs = append(old.Steps[0].ResourceIDs, id)
				if err = a.Store.Batch(t.Context(), []store.Doc{{Kind: "preparation", ID: old.PreparationID, Workspace: "w", Expected: &rev, Value: old}}, "fixture.source_registered", d.DeviceID, nil); err != nil {
					t.Fatal(err)
				}
			}
			frozen := planReplacement(t, a, d, artifact, "replace-phase")
			p.failHost = phase == "host"
			p.failResource = phase == "resources"
			p.failPlan = phase == "prepare-no-child"
			p.failChild = phase == "prepare-with-child"
			first := executeReplacement(t, a, frozen.ReplacementID)
			if first.State != "failed" || first.ReleasedAt != "" {
				t.Fatal(first)
			}
			count := p.prepared
			p.failHost, p.failResource, p.failPlan, p.failChild = false, false, false, false
			second := executeReplacement(t, a, frozen.ReplacementID)
			if phase == "prepare-with-child" {
				if second.State != "failed" || second.ReleasedAt == "" || p.prepared != count || second.ErrorCode != "EXECUTOR_REPLACEMENT_CHILD_CLOSED" {
					t.Fatal(second, p.order)
				}
				if _, err := a.Prepare(t.Context(), d.DeviceID, providers.Preparation{WorkspaceID: "w", Artifact: artifact}); err != nil {
					t.Fatal("closed failed child blocked explicit fresh preparation", err)
				}
			} else if second.State != "completed" || second.ReleasedAt == "" {
				t.Fatal(second, p.order)
			}
			if p.retired != 1 {
				t.Fatal("uninstall replayed", p.order)
			}
		})
	}
}
func TestExecutorReplacementCancelledChildReceiptRetainsOwnerAndOriginalResult(t *testing.T) {
	a, p, d, artifact := replacementSetup(t)
	frozen := planReplacement(t, a, d, artifact, "replace-cancelled")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p.cancelChild = cancel
	result, err := a.ExecuteExecutorReplacement(ctx, "w", "real-owner", frozen.ReplacementID)
	if err != nil || result.State != "failed" {
		t.Fatal(result, err)
	}
	var child contracts.PreparationRecord
	if _, err = a.Store.Get(context.Background(), "preparation", frozen.NewPreparationID, &child); err != nil || child.Steps[0].State != "completed" || child.CandidateDevice.DeviceID != d.DeviceID {
		t.Fatal(child, err)
	}
	p.cancelChild = nil
	ended := executeReplacement(t, a, frozen.ReplacementID)
	if ended.ReleasedAt == "" || ended.State != "failed" || p.retired != 1 || p.prepared != 1 {
		t.Fatal(ended, p.order)
	}
}
func TestExecutorReplacementIDConflictAndCancelledAdmissionNeverDispatch(t *testing.T) {
	a, p, d, artifact := replacementSetup(t)
	frozen := planReplacement(t, a, d, artifact, "replace-fixed")
	if _, err := a.PlanExecutorReplacement(t.Context(), "w", "real-owner", frozen.ReplacementID, d.DeviceID, "other-preparation", artifact, ""); err == nil {
		t.Fatal("same ID accepted different scope")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := a.ExecuteExecutorReplacement(ctx, "w", "real-owner", frozen.ReplacementID); err == nil {
		t.Fatal("cancelled admission accepted")
	}
	if p.retired != 0 || p.prepared != 0 || len(p.order) != 0 {
		t.Fatal(p.order)
	}
}

func TestExecutorReplacementLaneCancellationCanResumeOriginalPlan(t *testing.T) {
	a, p, d, artifact := replacementSetup(t)
	frozen := planReplacement(t, a, d, artifact, "replace-queued")
	release, err := a.nativeTurn(t.Context(), d.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan contracts.ExecutorReplacement, 1)
	failed := make(chan error, 1)
	wake := a.Store.Wake()
	go func() {
		r, e := a.ExecuteExecutorReplacement(ctx, "w", "real-owner", frozen.ReplacementID)
		done <- r
		failed <- e
	}()
	select {
	case <-wake:
	case <-time.After(3 * time.Second):
		t.Fatal("admission did not reach its FULL checkpoint")
	}
	cancel()
	result := <-done
	if err = <-failed; err != nil || result.State != "failed" || result.Stage != "host" {
		t.Fatal(result, err)
	}
	release()
	if p.retired != 0 || len(p.order) != 0 {
		t.Fatal("queue cancellation dispatched", p.order)
	}
	if result = executeReplacement(t, a, frozen.ReplacementID); result.State != "completed" || p.retired != 1 {
		t.Fatal(result, p.order)
	}
}
func TestExecutorReplacementClosesOwnedInstallerBeforePackageRetirement(t *testing.T) {
	a, p, d, artifact := replacementSetup(t)
	var old contracts.PreparationRecord
	rev, err := a.Store.Get(t.Context(), "preparation", d.PreparationID, &old)
	if err != nil {
		t.Fatal(err)
	}
	id := old.PreparationID + ":package_install_session"
	old.Resources = append(old.Resources, contracts.ResourceClosure{ResourceID: id, Kind: "package_install_session", OwnerScope: "studio", OwnerID: old.PreparationID, DeviceID: d.DeviceID, Status: "pending"})
	old.Steps[0].ResourceIDs = append(old.Steps[0].ResourceIDs, id)
	if err = a.Store.Batch(t.Context(), []store.Doc{{Kind: "preparation", ID: old.PreparationID, Workspace: "w", Expected: &rev, Value: old}}, "fixture.installer_registered", d.DeviceID, nil); err != nil {
		t.Fatal(err)
	}
	frozen := planReplacement(t, a, d, artifact, "replace-with-installer")
	if result := executeReplacement(t, a, frozen.ReplacementID); result.State != "completed" {
		t.Fatal(result)
	}
	if !reflect.DeepEqual(p.order, []string{"close:native_launcher", "close:package_install_session", "uninstall", "prepare"}) {
		t.Fatal(p.order)
	}
}

func TestExecutorReplacementRetirementProofFailureIsAtomicAndRecoverableWithoutReplay(t *testing.T) {
	a, p, d, artifact := replacementSetup(t)
	frozen := planReplacement(t, a, d, artifact, "replace-proof-failed")
	if _, err := a.Store.DB.Exec(`CREATE TRIGGER replacement_proof_failure BEFORE UPDATE ON docs WHEN OLD.kind='executor_replacement' AND json_extract(NEW.body,'$.public.state')='retired' BEGIN SELECT RAISE(ABORT,'injected FULL proof failure'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ExecuteExecutorReplacement(t.Context(), "w", "real-owner", frozen.ReplacementID); err == nil {
		t.Fatal("proof failure hidden")
	}
	var private executorReplacement
	a.Store.Get(t.Context(), "executor_replacement", frozen.ReplacementID, &private)
	if private.Public.State != "uninstalling" || p.retired != 1 || p.prepared != 0 {
		t.Fatal(private.Public, p.order)
	}
	var old contracts.PreparationRecord
	a.Store.Get(t.Context(), "preparation", d.PreparationID, &old)
	for _, r := range old.Resources {
		if r.Kind == "android_native_process" && r.Status == "closed" {
			t.Fatal("failed FULL transaction published closure", r)
		}
	}
	if _, err := a.Store.DB.Exec(`DROP TRIGGER replacement_proof_failure`); err != nil {
		t.Fatal(err)
	}
	root := a.Store.Root
	if err := a.Store.Close(); err == nil || !strings.Contains(err.Error(), "STUDIO_DURABILITY_UNAVAILABLE") {
		t.Fatal("expected quarantined publisher shutdown receipt", err)
	}
	if err := a.Store.DB.PingContext(t.Context()); err == nil {
		t.Fatal("original SQLite writer was not closed")
	}
	if _, err := a.Store.Get(t.Context(), "preparation", d.PreparationID, &old); err == nil {
		t.Fatal("original SQLite reader was not closed")
	}
	reopened, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reopened.Close() })
	ev, err := evidence.New(reopened)
	if err != nil {
		t.Fatal(err)
	}
	a = New(reopened, ev, []providers.Provider{p})
	p.a = a
	result, err := a.ExecutorReplacement(t.Context(), "w", "real-owner", frozen.ReplacementID)
	if err != nil || result.State != "retired" || p.retired != 1 || p.prepared != 0 {
		t.Fatal(result, err, p.order)
	}
	if result = executeReplacement(t, a, frozen.ReplacementID); result.State != "completed" || p.retired != 1 || p.prepared != 1 {
		t.Fatal(result, p.order)
	}
}
