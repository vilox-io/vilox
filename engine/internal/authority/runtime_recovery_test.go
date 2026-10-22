package authority

import (
	"context"
	"crypto/sha256"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"encoding/hex"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// Isolated durable-transition tests; these are not device acceptance evidence.
type recoveryFixture struct {
	journalEntries []contracts.Receipt
	inspectHook    func()
	providers.Provider
	before, after                                             providers.SimulatorRuntime
	state                                                     string
	shutdowns, boots, freezes, closes, preparations           int
	failShutdown, failBoot, failPrepare, missingOld, wrongNew bool
	material                                                  providers.RuntimeRecoveryMaterial
	omitTestSource                                            bool
	failPlan                                                  bool
	wrongPublication                                          bool
	disk                                                      providers.RuntimeDiskIdentity
	materialCloses                                            int
	failMaterialClose                                         bool
}

func (p *recoveryFixture) InspectRuntimeSource(ctx context.Context, d contracts.Device, source providers.SimulatorRuntimeSource) (providers.RuntimeSnapshot, error) {
	snapshot, err := p.InspectRuntimeRecovery(ctx, d, &source.Runtime)
	if snapshot.State == "Shutdown" {
		snapshot.Instance = providers.SimulatorRuntime{}
	}
	snapshot.DiskIdentity = p.disk
	snapshot.HostBootUUID = p.before.HostBootUUID
	if source.Disk != p.disk {
		return snapshot, errors.New("disk replaced")
	}
	return snapshot, err
}
func (p *recoveryFixture) ShutdownRuntimeSource(ctx context.Context, d contracts.Device, source providers.SimulatorRuntimeSource) error {
	return p.ShutdownRecoveryRuntime(ctx, d, source.Runtime)
}
func (p *recoveryFixture) BootRuntimeSource(ctx context.Context, d contracts.Device, source providers.SimulatorRuntimeSource) error {
	return p.BootRecoveryRuntime(ctx, d, source.Runtime)
}
func (p *recoveryFixture) CloseRuntimeSourceMaterial(context.Context, contracts.PreparationRecord, contracts.ResourceClosure, providers.SimulatorRuntimeSource, providers.SimulatorRuntime) (string, error) {
	p.materialCloses++
	if p.failMaterialClose {
		return "", errors.New("material still present")
	}
	return "exact owned guest material removed", nil
}

func (p *recoveryFixture) source(r contracts.PreparationRecord, connected bool) providers.SimulatorRuntimeSource {
	s := providers.SimulatorRuntimeSource{Version: 1, PreparationID: r.PreparationID, DeviceID: r.DeviceID, Runtime: p.before, Disk: p.disk}
	if p.state == "BootedNew" {
		s.Runtime = p.after
	}
	if connected {
		d := r.CandidateDevice
		s.ProviderInstance, s.JournalInstanceID, s.ControllerBinding, s.ConnectionGeneration = d.ProviderInstance, d.JournalInstanceID, d.ControllerBinding, d.ConnectionGeneration
	}
	return s
}

func (p *recoveryFixture) InspectRuntimeRecovery(_ context.Context, _ contracts.Device, old *providers.SimulatorRuntime) (providers.RuntimeSnapshot, error) {
	if p.inspectHook != nil {
		p.inspectHook()
	}
	instance := p.before
	if p.state == "BootedNew" {
		instance = p.after
	}
	state := p.state
	if state == "BootedNew" {
		state = "Booted"
	}
	absent := old != nil && (state == "Shutdown" || instance != *old) && !p.missingOld
	return providers.RuntimeSnapshot{State: state, Instance: instance, OldInstanceAbsent: absent, RunnerAbsent: true}, nil
}
func (p *recoveryFixture) VerifyRuntimePublication(_ context.Context, _ contracts.Device, before, after providers.SimulatorRuntime) (providers.RuntimePublicationBarrier, error) {
	if before == after || p.state != "BootedNew" {
		return providers.RuntimePublicationBarrier{}, errors.New("publication unconfirmed")
	}
	raw := "ID: 100:\n\tdev.vilox.demo\n"
	sum := sha256.Sum256([]byte(raw))
	if p.wrongPublication {
		after = before
	}
	return providers.RuntimePublicationBarrier{Kind: "harmony_vm_bms_rpc", Runtime: &after, ResultHash: hex.EncodeToString(sum[:]), Result: raw}, nil
}
func (p *recoveryFixture) PlanRuntimeRecoveryMaterial(_ context.Context, _ contracts.Device, prep providers.Preparation) (providers.RuntimeRecoveryMaterial, error) {
	if prep.Artifact != p.material.Artifact || prep.TestArtifact != p.material.TestArtifact {
		return p.material, errors.New("explicit source required")
	}
	return p.material, nil
}
func (p *recoveryFixture) FreezeRuntimeRecoveryMaterial(_ context.Context, _ contracts.Device, _ string, m providers.RuntimeRecoveryMaterial) (providers.RuntimeRecoveryMaterial, error) {
	p.freezes++
	return m, nil
}
func (p *recoveryFixture) VerifyRuntimeRecoveryMaterial(context.Context, contracts.Device, providers.RuntimeRecoveryMaterial) error {
	return nil
}
func (p *recoveryFixture) ShutdownRecoveryRuntime(context.Context, contracts.Device, providers.SimulatorRuntime) error {
	p.shutdowns++
	if p.failShutdown {
		return errors.New("shutdown result unknown")
	}
	p.state = "Shutdown"
	return nil
}
func (p *recoveryFixture) BootRecoveryRuntime(context.Context, contracts.Device, providers.SimulatorRuntime) error {
	p.boots++
	if p.failBoot {
		return errors.New("boot result unknown")
	}
	p.state = "BootedNew"
	if p.wrongNew {
		p.after = p.before
	}
	return nil
}
func (p *recoveryFixture) ClosePreparationResource(context.Context, contracts.PreparationRecord, contracts.ResourceClosure) (string, error) {
	p.closes++
	return "fixture exact producer closed", nil
}
func (p *recoveryFixture) PlanPreparation(_ context.Context, r contracts.PreparationRecord, prep providers.Preparation) (contracts.PreparationRecord, error) {
	p.preparations++
	if p.failPlan {
		return r, errors.New("candidate preflight failed")
	}
	r.Parameters["artifact"] = prep.Artifact
	r.Parameters["artifactHash"] = p.material.FrozenHash
	r.Parameters["productEntries"] = p.material.FrozenProducts
	if !p.omitTestSource && prep.TestArtifact != "" {
		r.Parameters["testArtifact"] = prep.TestArtifact
		r.Parameters["testArtifactHash"] = p.material.FrozenTestHash
	}
	providers.AddStep(&r, "fixture_bind")
	if r.BaseDevice.Platform == "harmony" {
		r.BindingProof = map[string]any{providers.SimulatorRuntimeSourceBinding: p.source(r, false)}
	}
	return r, nil
}
func (p *recoveryFixture) ExecutePreparation(_ context.Context, r contracts.PreparationRecord, _ int) (providers.PreparationResult, error) {
	if p.failPrepare {
		return providers.PreparationResult{}, errors.New("binding unknown")
	}
	d := r.BaseDevice
	d.ProviderInstance = "new-provider"
	d.ControllerBinding = "new-controller"
	d.JournalInstanceID = "new-journal"
	result := providers.PreparationResult{Device: d}
	if d.Platform == "harmony" {
		r.CandidateDevice = d
		result.Binding = map[string]any{"nativeIdentityVerified": true, providers.SimulatorRuntimeSourceBinding: p.source(r, true)}
	}
	return result, nil
}
func (p *recoveryFixture) Fence(_ context.Context, d contracts.Device, epoch string) (contracts.JournalProof, error) {
	j := contracts.JournalProof{Complete: true, AtomicFence: true, UniquePath: true, ProviderInstance: d.ProviderInstance, JournalInstanceID: d.JournalInstanceID, FenceEpoch: epoch, FenceSeq: "1", Entries: append([]contracts.Receipt{}, p.journalEntries...)}
	j.Checksum = contracts.JournalChecksum(j)
	return j, nil
}
func runtimeSetup(t *testing.T) (*Authority, *recoveryFixture, contracts.NativeInput, contracts.Device) {
	t.Helper()
	a, p, h := setup(t)
	ctx := context.Background()
	d, _ := a.Device(ctx, h.DeviceID)
	d.Platform = "ios"
	d.Kind = "simulator"
	d.DebugTarget = "C341D1E4-D9A3-4336-BBF0-891F2AE0D3F4"
	d.PlatformIdentityRef = providers.IOSSimulatorPrefix + d.DebugTarget
	d.OSVersion = "27.0"
	d.BootIdentity = ""
	d.Fenced = true
	d.PreparationID = "old-preparation"
	d.ActiveInputID = "old-input"
	input := contracts.NativeInput{InputID: "old-input", OwnerID: h.OwnerID, DeviceID: d.DeviceID, Epoch: h.Epoch, ProviderInstance: d.ProviderInstance, JournalInstanceID: d.JournalInstanceID, PayloadHash: "original-payload-hash", Operation: "background", StudioState: "dispatching", Settlement: "unknown_in_flight", CreatedAt: store.Now(), Receipt: contracts.Receipt{InputID: "old-input", Outcome: "in_flight", Source: "device_journal", Epoch: h.Epoch, ProviderInstance: d.ProviderInstance, PayloadHash: "original-payload-hash", JournalInstanceID: d.JournalInstanceID, Seq: "1", At: store.Now()}}
	before := providers.SimulatorRuntime{PlatformIdentity: d.PlatformIdentityRef, HostBootUUID: "2E6619CF-8D42-47DC-9EC5-C1B6C478195D", PID: 60201, StartSeconds: 1792292843, StartMicroseconds: 581978, Executable: "/Simulator/iOS.simruntime/Contents/Resources/RuntimeRoot/sbin/launchd_sim"}
	after := before
	after.PID++
	after.StartSeconds++
	material := providers.RuntimeRecoveryMaterial{Artifact: "/candidate/current.xctestrun", ArtifactHash: "source", Products: []providers.ProductEntry{{Path: "current.xctestrun", Hash: "source"}}, RunnerHash: "runner", FrozenArtifact: "/frozen/current.xctestrun", FrozenHash: "frozen", FrozenProducts: []providers.ProductEntry{{Path: "current.xctestrun", Hash: "frozen"}}}
	f := &recoveryFixture{Provider: p, before: before, after: after, state: "Booted", material: material}
	a.providers["ios"] = f
	old := contracts.PreparationRecord{PreparationID: d.PreparationID, WorkspaceID: "w", DeviceID: d.DeviceID, BaseDevice: d, CandidateDevice: d, State: "completed", Kind: "native", StudioInstance: "old-engine", Parameters: map[string]any{}, Steps: []contracts.PreparationStep{{StepID: "old-step", Kind: "native", State: "completed", ResourceIDs: []string{"old-resource"}}}, Resources: []contracts.ResourceClosure{{ResourceID: "old-resource", Kind: "ios_simulator_process", OwnerID: d.PreparationID, DeviceID: d.DeviceID, Status: "pending", Critical: true}}}
	if err := a.Store.Batch(ctx, []store.Doc{{Kind: "device", ID: d.DeviceID, Value: d}, {Kind: "input", ID: input.InputID, Workspace: "w", Value: input}, {Kind: "preparation", ID: old.PreparationID, Workspace: "w", Value: old}}, "fixture", d.DeviceID, nil); err != nil {
		t.Fatal(err)
	}
	return a, f, input, d
}
func runtimePlan(t *testing.T, a *Authority, d contracts.Device) RuntimeRecoveryIntent {
	t.Helper()
	v, e := a.PlanRuntimeRecovery(context.Background(), "w", d.DeviceID, providers.Preparation{Artifact: "/candidate/current.xctestrun"}, RuntimeRecoveryRequest{Subject: "native_inputs"})
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func assertRuntimeFenced(t *testing.T, a *Authority, d contracts.Device) {
	t.Helper()
	v, e := a.Device(context.Background(), d.DeviceID)
	if e != nil || !v.Fenced || v.HoldID != d.HoldID {
		t.Fatal("recovery released original owner", v, e)
	}
}
func TestRuntimeRecoveryPlanIsReadOnlyAndScoped(t *testing.T) {
	a, p, input, d := runtimeSetup(t)
	plan := runtimePlan(t, a, d)
	if p.shutdowns+p.boots+p.closes+p.preparations+p.freezes != 0 || plan.Before != p.before || plan.OldDevice.BootIdentity != "" || len(plan.Inputs) != 1 || plan.Inputs[0] != runtimeInput(input) {
		t.Fatal(plan, p)
	}
	again := runtimePlan(t, a, d)
	if again.IntentID != plan.IntentID {
		t.Fatal("duplicate intent", again)
	}
	if _, e := a.PlanRuntimeRecovery(context.Background(), "other", d.DeviceID, providers.Preparation{Artifact: p.material.Artifact}, RuntimeRecoveryRequest{Subject: "native_inputs"}); e == nil {
		t.Fatal("cross workspace intent leaked")
	}
	if _, e := a.RecoverRuntime(context.Background(), "other", plan.IntentID, plan.RoundID); e == nil {
		t.Fatal("cross workspace recovery admitted")
	}
	assertRuntimeFenced(t, a, d)
}
func TestRuntimeRecoveryKeepsHistoricalUnknownAndExactReleaseCoverage(t *testing.T) {
	a, p, original, d := runtimeSetup(t)
	plan := runtimePlan(t, a, d)
	result, e := a.RecoverRuntime(context.Background(), "w", plan.IntentID, plan.RoundID)
	if e != nil {
		t.Fatal(e, result)
	}
	if result.Stage != "completed" || p.shutdowns != 1 || p.boots != 1 || p.closes != 1 || p.preparations != 1 {
		t.Fatal(result, p)
	}
	var input contracts.NativeInput
	if _, e = a.Store.GetScoped(context.Background(), "input", original.InputID, "w", &input); e != nil {
		t.Fatal(e)
	}
	ref := input.ReleaseProofRef
	input.ReleaseProofRef = ""
	if !reflect.DeepEqual(original, input) || ref == "" {
		t.Fatal("unknown rewritten", original, input)
	}
	input.ReleaseProofRef = ref
	if !a.releaseResolved(context.Background(), input) {
		t.Fatal("valid exact proof refused")
	}
	for _, mutate := range []func(*contracts.NativeInput){func(i *contracts.NativeInput) { i.InputID = "another" }, func(i *contracts.NativeInput) { i.PayloadHash = "changed" }, func(i *contracts.NativeInput) { i.OwnerID = "another" }, func(i *contracts.NativeInput) { i.Epoch = "999" }, func(i *contracts.NativeInput) { i.Receipt.Outcome = "settled_ok" }} {
		copy := input
		mutate(&copy)
		if a.releaseResolved(context.Background(), copy) {
			t.Fatal("proof covered changed input", copy)
		}
	}
	current, _ := a.Device(context.Background(), d.DeviceID)
	if current.Fenced || current.HoldID != "" || current.ProviderInstance == d.ProviderInstance || current.BootIdentity != "" {
		t.Fatal("runtime reset fabricated boot or failed release", current)
	}
	_, e = a.RecoverRuntime(context.Background(), "w", plan.IntentID, plan.RoundID)
	if e != nil || p.shutdowns != 1 || p.boots != 1 {
		t.Fatal("completed intent replayed", e, p)
	}
}
func TestRuntimeRecoveryAmbiguousResetNeverReplays(t *testing.T) {
	for _, stage := range []string{"shutdown", "boot"} {
		t.Run(stage, func(t *testing.T) {
			a, p, _, d := runtimeSetup(t)
			plan := runtimePlan(t, a, d)
			p.failShutdown = stage == "shutdown"
			p.failBoot = stage == "boot"
			result, e := a.RecoverRuntime(context.Background(), "w", plan.IntentID, plan.RoundID)
			if e == nil || result.Status != "needs_attention" {
				t.Fatal(result, e)
			}
			shutdowns, boots := p.shutdowns, p.boots
			_, e = a.RecoverRuntime(context.Background(), "w", plan.IntentID, plan.RoundID)
			if e == nil || p.shutdowns != shutdowns || p.boots != boots {
				t.Fatal("ambiguous reset repeated", e, p)
			}
			assertRuntimeFenced(t, a, d)
			if stage == "shutdown" {
				p.state = "Shutdown"
			} else {
				p.state = "BootedNew"
			}
			result, e = a.RecoverRuntime(context.Background(), "w", plan.IntentID, plan.RoundID)
			if e != nil || p.shutdowns != shutdowns || p.boots != boots || result.Status != "ready" {
				t.Fatal(result, e, p)
			}
			assertRuntimeFenced(t, a, d)
		})
	}
}
func TestRuntimeRecoveryMissingOldOrUnchangedNewNeverReleases(t *testing.T) {
	for _, which := range []string{"old", "new", "prepare"} {
		t.Run(which, func(t *testing.T) {
			a, p, _, d := runtimeSetup(t)
			plan := runtimePlan(t, a, d)
			p.missingOld = which == "old"
			p.wrongNew = which == "new"
			p.failPrepare = which == "prepare"
			if _, e := a.RecoverRuntime(context.Background(), "w", plan.IntentID, plan.RoundID); e == nil {
				t.Fatal("incomplete proof accepted")
			}
			assertRuntimeFenced(t, a, d)
		})
	}
}
func TestRuntimeRecoveryChangedInputAndCrossWorkspaceUnknownRefused(t *testing.T) {
	for _, which := range []string{"changed", "cross-workspace"} {
		t.Run(which, func(t *testing.T) {
			a, p, input, d := runtimeSetup(t)
			if which == "cross-workspace" {
				input.InputID = "other-input"
				if e := a.Store.Put(context.Background(), "input", input.InputID, "other", input); e != nil {
					t.Fatal(e)
				}
				if _, e := a.PlanRuntimeRecovery(context.Background(), "w", d.DeviceID, providers.Preparation{Artifact: p.material.Artifact}, RuntimeRecoveryRequest{Subject: "native_inputs"}); e == nil {
					t.Fatal("foreign unresolved input ignored")
				}
			} else {
				plan := runtimePlan(t, a, d)
				input.PayloadHash = "changed"
				if e := a.Store.Put(context.Background(), "input", input.InputID, "w", input); e != nil {
					t.Fatal(e)
				}
				if _, e := a.RecoverRuntime(context.Background(), "w", plan.IntentID, plan.RoundID); e == nil {
					t.Fatal("changed payload accepted")
				}
			}
			if p.shutdowns+p.boots+p.closes != 0 {
				t.Fatal("scope rejection had native effect", p)
			}
			assertRuntimeFenced(t, a, d)
		})
	}
}
func TestRuntimeRecoveryDurabilityFailureCannotResetOrRelease(t *testing.T) {
	a, p, _, d := runtimeSetup(t)
	plan := runtimePlan(t, a, d)
	if _, e := a.Store.DB.Exec("PRAGMA query_only=ON"); e != nil {
		t.Fatal(e)
	}
	if _, e := a.RecoverRuntime(context.Background(), "w", plan.IntentID, plan.RoundID); e == nil {
		t.Fatal("failed write hidden")
	}
	if p.shutdowns+p.boots+p.closes != 0 {
		t.Fatal("effect preceded durable stage", p)
	}
	assertRuntimeFenced(t, a, d)
}

func TestRuntimeRecoveryFailedAtomicCommitRetainsFenceAndOriginalInput(t *testing.T) {
	a, p, input, d := runtimeSetup(t)
	plan := runtimePlan(t, a, d)
	p.inspectHook = func() {
		if p.preparations > 0 {
			p.inspectHook = nil
			if _, e := a.Store.DB.Exec("PRAGMA query_only=ON"); e != nil {
				t.Fatal(e)
			}
		}
	}
	if _, e := a.RecoverRuntime(context.Background(), "w", plan.IntentID, plan.RoundID); e == nil {
		t.Fatal("failed final commit hidden")
	}
	assertRuntimeFenced(t, a, d)
	var after contracts.NativeInput
	if _, e := a.Store.Get(context.Background(), "input", input.InputID, &after); e != nil || !reflect.DeepEqual(input, after) {
		t.Fatal("partial release committed", after, e)
	}
	proofs, e := a.Store.List(context.Background(), "runtime_recovery_proof", "")
	if e != nil || len(proofs) != 0 {
		t.Fatal("partial proof published", proofs, e)
	}
}
func TestRuntimeRecoveryInterruptedBindingAndClosureNeverReplay(t *testing.T) {
	t.Run("binding", func(t *testing.T) {
		a, p, _, d := runtimeSetup(t)
		plan := runtimePlan(t, a, d)
		p.failPrepare = true
		if _, e := a.RecoverRuntime(context.Background(), "w", plan.IntentID, plan.RoundID); e == nil {
			t.Fatal("binding error hidden")
		}
		count := p.preparations
		p.failPrepare = false
		if _, e := a.RecoverRuntime(context.Background(), "w", plan.IntentID, plan.RoundID); e == nil || p.preparations != count {
			t.Fatal("unknown preparation replayed", e, p.preparations)
		}
		assertRuntimeFenced(t, a, d)
	})
	t.Run("closing", func(t *testing.T) {
		a, p, _, d := runtimeSetup(t)
		plan := runtimePlan(t, a, d)
		if e := a.saveRuntimeRecovery(context.Background(), &plan, "closing_producers", "running", ""); e != nil {
			t.Fatal(e)
		}
		var old contracts.PreparationRecord
		if _, e := a.Store.Get(context.Background(), "preparation", d.PreparationID, &old); e != nil {
			t.Fatal(e)
		}
		old.State = "resources_closed"
		if e := a.Store.Put(context.Background(), "preparation", old.PreparationID, "w", old); e != nil {
			t.Fatal(e)
		}
		cancelled := false
		call := a.registerCall(d.DeviceID, "old-live", func() { cancelled = true })
		defer a.finishCall(d.DeviceID, "old-live", call)
		if _, e := a.RecoverRuntime(context.Background(), "w", plan.IntentID, plan.RoundID); e == nil || cancelled || p.shutdowns+p.boots+p.closes != 0 {
			t.Fatal("interrupted closure mutated or ignored live producer", e, cancelled, p)
		}
		assertRuntimeFenced(t, a, d)
	})
}

func TestRuntimeRecoveryPreservesPersistentOldJournalRows(t *testing.T) {
	a, p, input, d := runtimeSetup(t)
	p.journalEntries = []contracts.Receipt{input.Receipt}
	plan := runtimePlan(t, a, d)
	result, err := a.RecoverRuntime(context.Background(), "w", plan.IntentID, plan.RoundID)
	if err != nil || result.Stage != "completed" {
		t.Fatal("proven terminated historical producer blocked new binding", result, err)
	}
	var original contracts.NativeInput
	if _, err = a.Store.Get(context.Background(), "input", input.InputID, &original); err != nil {
		t.Fatal(err)
	}
	if original.Settlement != input.Settlement || !reflect.DeepEqual(original.Receipt, input.Receipt) || len(original.Reconciliations) != 0 {
		t.Fatal("historical journal row invented terminal result", original)
	}
	// The exact released old entry remains in the native database on subsequent
	// normal preparations too. Its independent proof survives a new binding.
	if _, err = a.ClosePreparationResources(context.Background(), "w", result.NewPreparationID); err != nil {
		t.Fatal(err)
	}
	if _, err = a.Prepare(context.Background(), d.DeviceID, providers.Preparation{WorkspaceID: "w", Artifact: p.material.FrozenArtifact}); err != nil {
		t.Fatal("normal preparation lost historical closure proof", err)
	}
}
func TestRuntimeRecoveryHistoricalFenceRejectsAnyUncoveredJournalRow(t *testing.T) {
	for _, which := range []string{"extra", "hash", "epoch", "provider", "journal", "source", "invalid-sequence"} {
		t.Run(which, func(t *testing.T) {
			a, p, input, d := runtimeSetup(t)
			receipt := input.Receipt
			switch which {
			case "extra":
				receipt.InputID = "unowned-input"
			case "hash":
				receipt.PayloadHash = "different"
			case "epoch":
				receipt.Epoch = "999"
			case "provider":
				receipt.ProviderInstance = "new-provider"
			case "journal":
				receipt.JournalInstanceID = "different"
			case "source":
				receipt.Source = "wrong"
			}
			p.journalEntries = []contracts.Receipt{receipt}
			plan := runtimePlan(t, a, d)
			if which == "invalid-sequence" {
				p.journalEntries[0].Seq = "2"
			} // sequence exceeds complete snapshot fence
			if _, err := a.RecoverRuntime(context.Background(), "w", plan.IntentID, plan.RoundID); err == nil {
				t.Fatal("uncovered native pending row admitted", which)
			}
			assertRuntimeFenced(t, a, d)
		})
	}
}
func TestNormalPreparationRequiresExactCompletedRuntimeProof(t *testing.T) {
	a, p, input, d := runtimeSetup(t)
	p.journalEntries = []contracts.Receipt{input.Receipt}
	plan := runtimePlan(t, a, d)
	result, err := a.RecoverRuntime(context.Background(), "w", plan.IntentID, plan.RoundID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.ClosePreparationResources(context.Background(), "w", result.NewPreparationID); err != nil {
		t.Fatal(err)
	}
	var proof RuntimeRecoveryProof
	if _, err = a.Store.Get(context.Background(), "runtime_recovery_proof", result.ProofID, &proof); err != nil {
		t.Fatal(err)
	}
	proof.Inputs[0].PayloadHash = "different"
	if err = a.Store.Put(context.Background(), "runtime_recovery_proof", proof.ProofID, "w", proof); err != nil {
		t.Fatal(err)
	}
	if _, err = a.Prepare(context.Background(), d.DeviceID, providers.Preparation{WorkspaceID: "w", Artifact: p.material.FrozenArtifact}); err == nil {
		t.Fatal("ordinary prepare ignored foreign row without valid exact proof")
	}
	current, _ := a.Device(context.Background(), d.DeviceID)
	if !current.Fenced {
		t.Fatal("unproven row unlocked binding", current)
	}
}

func TestRuntimeRecoveryReleaseProofCannotBeRetargeted(t *testing.T) {
	a, _, input, d := runtimeSetup(t)
	plan := runtimePlan(t, a, d)
	done, err := a.RecoverRuntime(context.Background(), "w", plan.IntentID, plan.RoundID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.Store.Get(context.Background(), "input", input.InputID, &input); err != nil {
		t.Fatal(err)
	}
	var original RuntimeRecoveryProof
	if _, err = a.Store.Get(context.Background(), "runtime_recovery_proof", done.ProofID, &original); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*RuntimeRecoveryProof){func(p *RuntimeRecoveryProof) { p.DeviceID = "other-device" }, func(p *RuntimeRecoveryProof) { p.OldHold.OwnerID = "other-owner" }, func(p *RuntimeRecoveryProof) { p.OldHold.Epoch = "999" }, func(p *RuntimeRecoveryProof) { p.NewDevice.ProviderInstance = "unproven-new-provider" }, func(p *RuntimeRecoveryProof) { p.NewDevice.PreparationID = "unrelated-preparation" }, func(p *RuntimeRecoveryProof) { p.Before.HostBootUUID = "00000000-0000-0000-0000-000000000000" }} {
		proof := original
		change(&proof)
		if err = a.Store.Put(context.Background(), "runtime_recovery_proof", proof.ProofID, "w", proof); err != nil {
			t.Fatal(err)
		}
		if a.releaseResolved(context.Background(), input) {
			t.Fatal("retargeted proof accepted", proof)
		}
	}
	if err = a.Store.Put(context.Background(), "runtime_recovery_proof", original.ProofID, "w", original); err != nil {
		t.Fatal(err)
	}
	if !a.releaseResolved(context.Background(), input) {
		t.Fatal("restored exact proof rejected")
	}
}

func harmonyRuntimeSetup(t *testing.T) (*Authority, *recoveryFixture, contracts.NativeInput, contracts.Device) {
	t.Helper()
	a, p, input, d := runtimeSetup(t)
	d.Platform = "harmony"
	d.DebugTarget = "127.0.0.1:13580"
	d.PlatformIdentityRef = "harmony:" + strings.Repeat("A", 64)
	d.OSVersion = "6.1.0"
	p.before = providers.SimulatorRuntime{PlatformIdentity: d.PlatformIdentityRef, HostBootUUID: p.before.HostBootUUID, PID: 60201, HostUID: 503, StartSeconds: 1792292843, StartMicroseconds: 581978, Executable: "/Official/emulator/Emulator", VMUUID: "d906cfe2-9650-4959-9880-2f54faf31b82", VMName: "Mate X7", InstancePath: "/Simulators/Mate X7", DebugTarget: d.DebugTarget}
	p.after = p.before
	p.after.PID++
	p.after.StartSeconds++
	p.material = providers.RuntimeRecoveryMaterial{Artifact: "/candidate/main.hap", ArtifactHash: "source-main", TestArtifact: "/candidate/test.hap", TestArtifactHash: "source-test", Products: []providers.ProductEntry{{Path: "artifact.hap", Hash: "source-main"}, {Path: "test-artifact.hap", Hash: "source-test"}}, RunnerHash: "source-test", FrozenArtifact: "/frozen/main.hap", FrozenHash: "source-main", FrozenTestArtifact: "/frozen/test.hap", FrozenTestHash: "source-test", FrozenProducts: []providers.ProductEntry{{Path: "artifact.hap", Hash: "source-main"}, {Path: "test-artifact.hap", Hash: "source-test"}}}
	a.providers["harmony"] = p
	var old contracts.PreparationRecord
	if _, err := a.Store.Get(context.Background(), "preparation", d.PreparationID, &old); err != nil {
		t.Fatal(err)
	}
	old.BaseDevice = d
	old.CandidateDevice = d
	old.Resources[0].Kind = "harmony_native_process"
	p.disk = providers.RuntimeDiskIdentity{Device: 1, Inode: 2, BirthSeconds: 1792292840, BirthNanoseconds: 1}
	old.BindingProof = map[string]any{"nativeIdentityVerified": true, providers.SimulatorRuntimeSourceBinding: p.source(old, true)}
	if err := a.Store.Batch(context.Background(), []store.Doc{{Kind: "device", ID: d.DeviceID, Value: d}, {Kind: "preparation", ID: old.PreparationID, Workspace: "w", Value: old}}, "fixture-harmony", d.DeviceID, nil); err != nil {
		t.Fatal(err)
	}
	return a, p, input, d
}
func TestHarmonyRuntimeRecoveryReusesOwnerAndKeepsOriginalUnknown(t *testing.T) {
	a, p, original, d := harmonyRuntimeSetup(t)
	p.journalEntries = []contracts.Receipt{original.Receipt}
	plan, err := a.PlanRuntimeRecovery(context.Background(), "w", d.DeviceID, providers.Preparation{Artifact: p.material.Artifact, TestArtifact: p.material.TestArtifact}, RuntimeRecoveryRequest{Subject: "native_inputs"})
	if err != nil {
		t.Fatal(err)
	}
	if p.shutdowns+p.boots+p.closes+p.preparations+p.freezes != 0 {
		t.Fatal("plan dispatched effects")
	}
	result, err := a.RecoverRuntime(context.Background(), "w", plan.IntentID, plan.RoundID)
	if err != nil || result.Stage != "completed" {
		t.Fatal(result, err)
	}
	if p.shutdowns != 1 || p.boots != 1 || p.freezes != 1 || p.preparations != 1 {
		t.Fatal("duplicate lifecycle", p)
	}
	var input contracts.NativeInput
	if _, err := a.Store.Get(context.Background(), "input", original.InputID, &input); err != nil {
		t.Fatal(err)
	}
	ref := input.ReleaseProofRef
	input.ReleaseProofRef = ""
	if ref == "" || !reflect.DeepEqual(input, original) {
		t.Fatal("unknown result changed", input)
	}
	input.ReleaseProofRef = ref
	if !a.runtimeReleaseResolved(context.Background(), input) {
		t.Fatal("exact Harmony proof refused")
	}
	// Even the completed historical release keeps both frozen product identities.
	var prep contracts.PreparationRecord
	if _, err := a.Store.Get(context.Background(), "preparation", result.NewPreparationID, &prep); err != nil {
		t.Fatal(err)
	}
	prep.Parameters["testArtifactHash"] = "foreign-test"
	if err := a.Store.Put(context.Background(), "preparation", prep.PreparationID, "w", prep); err != nil {
		t.Fatal(err)
	}
	if a.runtimeReleaseResolved(context.Background(), input) {
		t.Fatal("proof accepted a foreign test HAP")
	}
}
func TestHarmonyRuntimeRecoveryNeverAdmitsHalfNewPreparation(t *testing.T) {
	for _, historical := range []bool{false, true} {
		t.Run(strconv.FormatBool(historical), func(t *testing.T) {
			a, p, input, d := harmonyRuntimeSetup(t)
			p.omitTestSource = true
			if historical {
				p.journalEntries = []contracts.Receipt{input.Receipt}
			}
			plan, err := a.PlanRuntimeRecovery(context.Background(), "w", d.DeviceID, providers.Preparation{Artifact: p.material.Artifact, TestArtifact: p.material.TestArtifact}, RuntimeRecoveryRequest{Subject: "native_inputs"})
			if err != nil {
				t.Fatal(err)
			}
			result, err := a.RecoverRuntime(context.Background(), "w", plan.IntentID, plan.RoundID)
			if err == nil || result.Stage == "completed" {
				t.Fatal("half preparation released owner", result, err)
			}
			assertRuntimeFenced(t, a, d)
			var actual contracts.NativeInput
			if _, err := a.Store.Get(context.Background(), "input", input.InputID, &actual); err != nil {
				t.Fatal(err)
			}
			if actual.ReleaseProofRef != "" || !reflect.DeepEqual(input, actual) {
				t.Fatal("historical unknown modified", actual)
			}
		})
	}
}

func TestHarmonyRuntimeRecoveryRejectsForeignPublicationBeforeCommit(t *testing.T) {
	a, p, original, d := harmonyRuntimeSetup(t)
	p.wrongPublication = true
	ctx := context.Background()
	plan, err := a.PlanRuntimeRecovery(ctx, "w", d.DeviceID, providers.Preparation{Artifact: p.material.Artifact, TestArtifact: p.material.TestArtifact}, RuntimeRecoveryRequest{Subject: "native_inputs"})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		result, err := a.RecoverRuntime(ctx, "w", plan.IntentID, plan.RoundID)
		if err == nil || err.Error() != "RUNTIME_RECOVERY_PUBLICATION_UNCONFIRMED" || result.Stage != "boot_confirmed" || result.BoundaryProofID != "" || p.preparations != 0 || p.shutdowns != 1 || p.boots != 1 {
			t.Fatal("foreign publication committed or replayed", result, err, p.preparations, p.shutdowns, p.boots)
		}
	}
	assertRuntimeFenced(t, a, d)
	var input contracts.NativeInput
	if _, err := a.Store.Get(ctx, "input", original.InputID, &input); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(input, original) {
		t.Fatal("historical unknown changed", input)
	}
}

func TestHarmonyRuntimeReleaseRevalidatesExactPublicationRuntime(t *testing.T) {
	a, p, original, d := harmonyRuntimeSetup(t)
	p.journalEntries = []contracts.Receipt{original.Receipt}
	ctx := context.Background()
	plan, err := a.PlanRuntimeRecovery(ctx, "w", d.DeviceID, providers.Preparation{Artifact: p.material.Artifact, TestArtifact: p.material.TestArtifact}, RuntimeRecoveryRequest{Subject: "native_inputs"})
	if err != nil {
		t.Fatal(err)
	}
	result, err := a.RecoverRuntime(ctx, "w", plan.IntentID, plan.RoundID)
	if err != nil || result.Stage != "completed" {
		t.Fatal(result, err)
	}
	var input contracts.NativeInput
	if _, err := a.Store.Get(ctx, "input", original.InputID, &input); err != nil {
		t.Fatal(err)
	}
	if !a.runtimeReleaseResolved(ctx, input) {
		t.Fatal("initial exact proof refused")
	}
	var boundary RuntimeRecoveryBoundary
	if _, err := a.Store.GetScoped(ctx, "runtime_recovery_boundary", result.BoundaryProofID, "w", &boundary); err != nil {
		t.Fatal(err)
	}
	boundary.Publication.Runtime.StartMicroseconds++
	if err := a.Store.Put(ctx, "runtime_recovery_boundary", boundary.ProofID, "w", boundary); err != nil {
		t.Fatal(err)
	}
	if a.runtimeReleaseResolved(ctx, input) {
		t.Fatal("release accepted publication from a different VM incarnation")
	}
}
func TestHarmonyRuntimeRecoveryAmbiguousColdBootDoesNotReplay(t *testing.T) {
	a, p, _, d := harmonyRuntimeSetup(t)
	p.failBoot = true
	plan, err := a.PlanRuntimeRecovery(context.Background(), "w", d.DeviceID, providers.Preparation{Artifact: p.material.Artifact, TestArtifact: p.material.TestArtifact}, RuntimeRecoveryRequest{Subject: "native_inputs"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.RecoverRuntime(context.Background(), "w", plan.IntentID, plan.RoundID); err == nil {
		t.Fatal("unknown boot succeeded")
	}
	if _, err := a.RecoverRuntime(context.Background(), "w", plan.IntentID, plan.RoundID); err == nil || p.boots != 1 || p.shutdowns != 1 {
		t.Fatal("unknown boot repeated", p.boots, p.shutdowns, err)
	}
	assertRuntimeFenced(t, a, d)
}
