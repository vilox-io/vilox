package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"errors"
	"reflect"
	"testing"
)

type sourcePersistenceFixture struct {
	*recoveryFixture
	store *store.Store
	seen  bool
}

func (p *sourcePersistenceFixture) ExecutePreparation(ctx context.Context, r contracts.PreparationRecord, index int) (providers.PreparationResult, error) {
	var durable contracts.PreparationRecord
	if _, err := p.store.GetScoped(ctx, "preparation", r.PreparationID, r.WorkspaceID, &durable); err != nil {
		return providers.PreparationResult{}, err
	}
	source, err := providers.PreparationRuntimeSource(durable, false)
	if err != nil || source.Runtime != p.before || durable.Steps[index].State != "dispatching" {
		return providers.PreparationResult{}, errors.New("source was not durable before first effect")
	}
	p.seen = true
	return p.recoveryFixture.ExecutePreparation(ctx, r, index)
}

func TestRuntimeSourceIsDurableBeforeEffectAndBoundBeforeReady(t *testing.T) {
	a, p, _, d := harmonyRuntimeSetup(t)
	ctx := context.Background()
	// A fresh preparation has no prior native input or owner.
	for _, key := range []struct{ kind, id string }{{"input", d.ActiveInputID}, {"hold", d.HoldID}, {"preparation", d.PreparationID}} {
		var value any
		revision, err := a.Store.Get(ctx, key.kind, key.id, &value)
		if err != nil {
			t.Fatal(err)
		}
		if err = a.Store.Batch(ctx, []store.Doc{{Kind: key.kind, ID: key.id, Workspace: "w", Expected: &revision, Delete: true}}, "fixture", d.DeviceID, nil); err != nil {
			t.Fatal(err)
		}
	}
	d.HoldID, d.ActiveInputID, d.PreparationID = "", "", ""
	d.ProviderInstance, d.JournalInstanceID, d.ControllerBinding = "", "", ""
	d.Fenced = false
	p.disk.Inode = 1<<60 + 3
	if err := a.Store.Put(ctx, "device", d.DeviceID, "", d); err != nil {
		t.Fatal(err)
	}
	fixture := &sourcePersistenceFixture{recoveryFixture: p, store: a.Store}
	a.providers["harmony"] = fixture
	prepared, err := a.Prepare(ctx, d.DeviceID, providers.Preparation{WorkspaceID: "w", Artifact: p.material.Artifact, TestArtifact: p.material.TestArtifact})
	if err != nil || !fixture.seen {
		t.Fatal(prepared, err)
	}
	var saved contracts.PreparationRecord
	if _, err = a.Store.Get(ctx, "preparation", prepared.Device.PreparationID, &saved); err != nil {
		t.Fatal(err)
	}
	source, err := providers.PreparationRuntimeSource(saved, true)
	if err != nil || saved.State != "completed" || source.ProviderInstance != prepared.Device.ProviderInstance || source.Runtime != p.before {
		t.Fatal(source, err)
	}
}

func offlineRuntimePlan(t *testing.T, a *Authority, p *recoveryFixture, d contracts.Device) RuntimeRecoveryIntent {
	t.Helper()
	plan, err := a.PlanRuntimeRecovery(context.Background(), "w", d.DeviceID, providers.Preparation{Artifact: p.material.Artifact, TestArtifact: p.material.TestArtifact}, RuntimeRecoveryRequest{Subject: "native_inputs"})
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

func TestRuntimeRecoveryPlansAlreadyStoppedSourceAndDefersMaterial(t *testing.T) {
	a, p, original, d := harmonyRuntimeSetup(t)
	ctx := context.Background()
	var old contracts.PreparationRecord
	if _, err := a.Store.Get(ctx, "preparation", d.PreparationID, &old); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"harmony_uitest_process", "harmony_uitest_material", "native_launcher", "native_forward"} {
		id := "owned-" + kind
		old.Resources = append(old.Resources, contracts.ResourceClosure{ResourceID: id, Kind: kind, OwnerID: old.PreparationID, DeviceID: d.DeviceID, Status: "pending", Critical: true})
		old.Steps = append(old.Steps, contracts.PreparationStep{StepID: id, Kind: kind, State: "completed", ResourceIDs: []string{id}})
	}
	if err := a.Store.Put(ctx, "preparation", old.PreparationID, "w", old); err != nil {
		t.Fatal(err)
	}
	p.state = "Shutdown"
	plan := offlineRuntimePlan(t, a, p, d)
	if !runtimeStoppedSource(plan) || plan.Before != p.before || p.shutdowns+p.boots+p.closes != 0 {
		t.Fatal(plan)
	}
	p.failMaterialClose = true
	blocked, err := a.RecoverRuntime(ctx, "w", plan.IntentID, plan.RoundID)
	if err == nil || blocked.Stage != "boundary_observed" || p.shutdowns != 0 || p.boots != 1 || p.preparations != 0 {
		t.Fatal(blocked, err, p)
	}
	var pending contracts.PreparationRecord
	if _, err = a.Store.Get(ctx, "preparation", old.PreparationID, &pending); err != nil {
		t.Fatal(err)
	}
	if pending.Resources[0].Status != "closed" || pending.Resources[2].Status == "closed" {
		t.Fatal("absence fabricated file deletion", pending.Resources)
	}
	var input contracts.NativeInput
	if _, err = a.Store.Get(ctx, "input", original.InputID, &input); err != nil || !reflect.DeepEqual(input, original) {
		t.Fatal(input, err)
	}
	p.failMaterialClose = false
	for range 2 {
		blocked, err = a.RecoverRuntime(ctx, "w", plan.IntentID, plan.RoundID)
		if err != nil {
			t.Fatal(blocked, err)
		}
	}
	if blocked.Stage != "completed" || p.shutdowns != 0 || p.boots != 1 || p.closes != 2 {
		t.Fatal(blocked, p)
	}
	if _, err = a.Store.Get(ctx, "input", original.InputID, &input); err != nil {
		t.Fatal(err)
	}
	ref := input.ReleaseProofRef
	input.ReleaseProofRef = ""
	if ref == "" || !reflect.DeepEqual(input, original) {
		t.Fatal("unknown rewritten", input)
	}
	input.ReleaseProofRef = ref
	if !a.runtimeReleaseResolved(ctx, input) {
		t.Fatal("source-bound release refused")
	}
}

func TestRuntimeRecoveryRejectsMissingOrDriftedPreparedSource(t *testing.T) {
	for _, which := range []string{"missing", "unknown-version", "candidate-only", "provider", "journal", "controller", "generation", "disk", "runtime", "unclassified"} {
		t.Run(which, func(t *testing.T) {
			a, p, _, d := harmonyRuntimeSetup(t)
			ctx := context.Background()
			var old contracts.PreparationRecord
			if _, err := a.Store.Get(ctx, "preparation", d.PreparationID, &old); err != nil {
				t.Fatal(err)
			}
			source, err := providers.PreparationRuntimeSource(old, true)
			if err != nil {
				t.Fatal(err)
			}
			switch which {
			case "missing":
				delete(old.BindingProof, providers.SimulatorRuntimeSourceBinding)
			case "unknown-version":
				source.Version++
			case "candidate-only":
				source.ProviderInstance, source.JournalInstanceID, source.ControllerBinding = "", "", ""
			case "provider":
				source.ProviderInstance = "foreign"
			case "journal":
				source.JournalInstanceID = "foreign"
			case "controller":
				source.ControllerBinding = "foreign"
			case "generation":
				source.ConnectionGeneration = "foreign"
			case "disk":
				p.disk.Inode++
			case "runtime":
				p.before.StartMicroseconds++
			case "unclassified":
				old.BaseDevice.Kind = "unknown"
			}
			if which != "missing" {
				old.BindingProof[providers.SimulatorRuntimeSourceBinding] = source
			}
			if err := a.Store.Put(ctx, "preparation", old.PreparationID, "w", old); err != nil {
				t.Fatal(err)
			}
			_, err = a.PlanRuntimeRecovery(ctx, "w", d.DeviceID, providers.Preparation{Artifact: p.material.Artifact, TestArtifact: p.material.TestArtifact}, RuntimeRecoveryRequest{Subject: "native_inputs"})
			if err == nil || p.shutdowns+p.boots+p.freezes+p.closes != 0 {
				t.Fatal("unproved source admitted", err)
			}
		})
	}
}

func TestRuntimeRecoveryStopsIfProducerReturnsBeforeOfflineRecovery(t *testing.T) {
	a, p, _, d := harmonyRuntimeSetup(t)
	p.state = "Shutdown"
	plan := offlineRuntimePlan(t, a, p, d)
	p.state = "Booted"
	result, err := a.RecoverRuntime(context.Background(), "w", plan.IntentID, plan.RoundID)
	if err == nil || result.Stage != "planned" || p.shutdowns+p.boots+p.closes != 0 {
		t.Fatal(result, err)
	}
}

func TestRuntimeRecoveryRejectsHarmonyIntentWithoutDurableSource(t *testing.T) {
	a, p, _, d := harmonyRuntimeSetup(t)
	ctx := context.Background()
	plan := offlineRuntimePlan(t, a, p, d)
	plan.Source = nil
	if err := a.Store.Put(ctx, "runtime_recovery_intent", plan.IntentID, "w", plan); err != nil {
		t.Fatal(err)
	}
	result, err := a.RecoverRuntime(ctx, "w", plan.IntentID, plan.RoundID)
	if err == nil || result.Stage != "planned" || p.shutdowns+p.boots+p.closes != 0 {
		t.Fatal("missing persisted source fell through to online recovery", result, err)
	}
}

func TestPreparationRecoveryReplansStoppedPublishedVMWithoutNewRecord(t *testing.T) {
	a, p, d, old := preparationRuntimeSetup(t)
	ctx := context.Background()
	first := preparationRuntimePlan(t, a, p, d)
	p.failPlan = true
	failed, err := a.RecoverRuntime(ctx, "w", first.IntentID, first.RoundID)
	if err == nil || failed.Stage != "preparing" || failed.NewPreparationID != "" {
		t.Fatal(failed, err)
	}
	current, err := a.Device(ctx, d.DeviceID)
	if err != nil || current.PreparationID != old.PreparationID {
		t.Fatal(current, err)
	}
	p.before = p.after
	p.after.PID++
	p.after.StartSeconds++
	p.state = "Shutdown"
	retry, err := a.PlanRuntimeRecovery(ctx, "w", d.DeviceID, providers.Preparation{Artifact: p.material.Artifact, TestArtifact: p.material.TestArtifact}, RuntimeRecoveryRequest{Subject: "preparation", PreparationID: old.PreparationID, RoundID: first.RoundID, RetryPreparationID: current.PreparationID})
	if err != nil || retry.Before != failed.After || retry.SourceBoundaryID != failed.BoundaryProofID || !runtimeStoppedSource(retry) {
		t.Fatal(retry, err)
	}
	p.failPlan = false
	shutdowns := p.shutdowns
	result, err := a.RecoverRuntime(ctx, "w", retry.IntentID, retry.RoundID)
	if err != nil || result.Stage != "completed" || len(result.BoundaryProofIDs) != 2 || p.shutdowns != shutdowns {
		t.Fatal(result, err)
	}
	if err = a.validateRuntimeBoundaries(ctx, result); err != nil {
		t.Fatal(err)
	}
}
