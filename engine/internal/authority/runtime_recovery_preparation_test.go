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

// Durable state-machine fixtures only, not simulator or device acceptance.
func preparationRuntimeSetup(t *testing.T) (*Authority, *recoveryFixture, contracts.Device, contracts.PreparationRecord) {
	t.Helper()
	a, p, input, d := harmonyRuntimeSetup(t)
	ctx := context.Background()
	hold := d.HoldID
	d.HoldID = ""
	d.ActiveInputID = ""
	d.ProviderInstance = ""
	d.ControllerBinding = ""
	d.JournalInstanceID = ""
	d.BootIdentity = ""
	old := contracts.PreparationRecord{PreparationID: d.PreparationID, WorkspaceID: "w", DeviceID: d.DeviceID, Kind: "native", State: "needs_attention", BaseDevice: d, Parameters: map[string]any{}, BindingProof: map[string]any{}, StudioInstance: "old-engine", CreatedAt: store.Now(), ErrorCode: "PREPARATION_EFFECT_UNCONFIRMED", Steps: []contracts.PreparationStep{
		{StepID: "snapshot", Kind: "snapshot", State: "completed", ResourceIDs: []string{"material"}},
		{StepID: "install", Kind: "install", State: "unknown", ErrorCode: "PREPARATION_EFFECT_UNCONFIRMED", ResourceIDs: []string{"installation"}},
		{StepID: "launch", Kind: "launch", State: "planned", ResourceIDs: []string{"not-started"}},
	}, Resources: []contracts.ResourceClosure{
		{ResourceID: "material", Kind: "private_material", OwnerID: d.PreparationID, DeviceID: d.DeviceID, Status: "pending", Critical: true},
		{ResourceID: "installation", Kind: "harmony_main_installation", OwnerID: d.PreparationID, DeviceID: d.DeviceID, Status: "unresolved", Critical: true},
		{ResourceID: "not-started", Kind: "harmony_native_process", OwnerID: d.PreparationID, DeviceID: d.DeviceID, Status: "pending", Critical: true},
	}}
	// New explicit simulator preparation persists its source before installation.
	old.BindingProof[providers.SimulatorRuntimeSourceBinding] = p.source(old, false)
	docs := []store.Doc{{Kind: "device", ID: d.DeviceID, Value: d}, {Kind: "preparation", ID: old.PreparationID, Workspace: "w", Value: old}}
	for _, key := range []struct{ kind, id string }{{"input", input.InputID}, {"hold", hold}, {"closure", hold}} {
		var discarded any
		revision, err := a.Store.GetScoped(ctx, key.kind, key.id, "w", &discarded)
		if errors.Is(err, store.ErrNotFound) && key.kind == "closure" {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		docs = append(docs, store.Doc{Kind: key.kind, ID: key.id, Workspace: "w", Expected: &revision, Delete: true})
	}
	if err := a.Store.Batch(ctx, docs, "fixture-preparation-only", d.DeviceID, nil); err != nil {
		t.Fatal(err)
	}

	return a, p, d, old
}
func preparationRuntimePlan(t *testing.T, a *Authority, p *recoveryFixture, d contracts.Device) RuntimeRecoveryIntent {
	t.Helper()
	v, err := a.PlanRuntimeRecovery(context.Background(), "w", d.DeviceID, providers.Preparation{Artifact: p.material.Artifact, TestArtifact: p.material.TestArtifact}, RuntimeRecoveryRequest{Subject: "preparation", PreparationID: d.PreparationID})
	if err != nil {
		t.Fatal(err)
	}
	return v
}
func TestPreparationRuntimeRecoveryWithoutBootHoldOrInputPreservesUnknown(t *testing.T) {
	a, p, d, old := preparationRuntimeSetup(t)
	plan := preparationRuntimePlan(t, a, p, d)
	if len(plan.Inputs) != 0 || plan.OldHold.HoldID != "" || plan.OldDevice.BootIdentity != "" || p.shutdowns+p.boots+p.closes != 0 {
		t.Fatal(plan)
	}
	result, err := a.RecoverRuntime(context.Background(), "w", plan.IntentID, plan.RoundID)
	if err != nil || result.Stage != "completed" {
		t.Fatal(result, err)
	}
	var actual contracts.PreparationRecord
	if _, err = a.Store.Get(context.Background(), "preparation", old.PreparationID, &actual); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(actual.Steps, old.Steps) || actual.ErrorCode != old.ErrorCode || runtimePreparationSnapshot(actual) != runtimePreparationSnapshot(old) {
		t.Fatal("historical result rewritten", actual)
	}
	if actual.State != "resources_closed" || actual.Resources[1].ProofRef != result.BoundaryProofID || actual.Resources[2].ProofRef != "not_dispatched" {
		t.Fatal(actual.Resources)
	}
	if err = a.validateRuntimeBoundaries(context.Background(), result); err != nil {
		t.Fatal(err)
	}
	var proof RuntimeRecoveryProof
	if _, err = a.Store.Get(context.Background(), "runtime_recovery_proof", result.ProofID, &proof); err != nil || proof.Subject != "preparation" || proof.OldHold.HoldID != "" || len(proof.Inputs) != 0 {
		t.Fatal(proof, err)
	}
	forged := contracts.NativeInput{InputID: "unrelated", DeviceID: d.DeviceID, ReleaseProofRef: proof.ProofID}
	if a.runtimeReleaseResolved(context.Background(), forged) {
		t.Fatal("preparation proof released a NativeInput")
	}
	current, _ := a.Device(context.Background(), d.DeviceID)
	if current.Fenced || current.HoldID != "" || current.ProviderInstance == "" {
		t.Fatal(current)
	}
}
func TestPreparationRecoveryRejectsAnyWorkspaceInputOrHold(t *testing.T) {
	for _, kind := range []string{"device-hold", "device-input", "foreign-hold", "foreign-input"} {
		t.Run(kind, func(t *testing.T) {
			a, p, d, _ := preparationRuntimeSetup(t)
			switch kind {
			case "device-hold":
				d.HoldID = "foreign"
				a.Store.Put(context.Background(), "device", d.DeviceID, "", d)
			case "device-input":
				d.ActiveInputID = "foreign"
				a.Store.Put(context.Background(), "device", d.DeviceID, "", d)
			case "foreign-hold":
				a.Store.Put(context.Background(), "hold", "foreign", "other", contracts.Hold{HoldID: "foreign", DeviceID: d.DeviceID, State: "active"})
			case "foreign-input":
				a.Store.Put(context.Background(), "input", "foreign", "other", contracts.NativeInput{InputID: "foreign", DeviceID: d.DeviceID, StudioState: "dispatching", Settlement: "unknown_in_flight"})
			}
			_, err := a.PlanRuntimeRecovery(context.Background(), "w", d.DeviceID, providers.Preparation{Artifact: p.material.Artifact, TestArtifact: p.material.TestArtifact}, RuntimeRecoveryRequest{Subject: "preparation", PreparationID: d.PreparationID})
			if err == nil || p.shutdowns+p.boots+p.closes != 0 {
				t.Fatal("busy device admitted", err)
			}
		})
	}
}
func TestPreparationRecoveryReplacementFailureNeedsExplicitNewRound(t *testing.T) {
	a, p, d, _ := preparationRuntimeSetup(t)
	ctx := context.Background()
	first := preparationRuntimePlan(t, a, p, d)
	p.failPrepare = true
	failed, err := a.RecoverRuntime(ctx, "w", first.IntentID, first.RoundID)
	if err == nil || failed.Stage != "preparing" || failed.NewPreparationID == "" {
		t.Fatal(failed, err)
	}
	count := p.preparations
	if _, err = a.RecoverRuntime(ctx, "w", first.IntentID, first.RoundID); err == nil || p.preparations != count {
		t.Fatal("unknown preparation replayed", err)
	}
	current, _ := a.Device(ctx, d.DeviceID)
	// An explicit new plan measures a current baseline, not the historical boot.
	p.before = p.after
	p.after.PID++
	p.after.StartSeconds++
	p.state = "Booted"
	retry, err := a.PlanRuntimeRecovery(ctx, "w", d.DeviceID, providers.Preparation{Artifact: p.material.Artifact, TestArtifact: p.material.TestArtifact}, RuntimeRecoveryRequest{Subject: "preparation", PreparationID: first.SourcePreparation.PreparationID, RoundID: first.RoundID, RetryPreparationID: current.PreparationID})
	if err != nil || retry.IntentID != first.IntentID || retry.RoundID == first.RoundID || len(retry.PreviousRounds) != 1 {
		t.Fatal(retry, err)
	}
	if _, err = a.RecoverRuntime(ctx, "w", first.IntentID, first.RoundID); err == nil {
		t.Fatal("stale page dispatched a new round")
	}
	if _, err = a.CancelRuntimeRecoveryPlan(ctx, "w", first.IntentID, first.RoundID); err == nil {
		t.Fatal("stale page cancelled a new round")
	}
	p.failPrepare = false
	result, err := a.RecoverRuntime(ctx, "w", retry.IntentID, retry.RoundID)
	if err != nil || result.Stage != "completed" || len(result.BoundaryProofIDs) != 2 || p.shutdowns != 2 || p.boots != 2 {
		t.Fatal(result, err)
	}
	if err = a.validateRuntimeBoundaries(ctx, result); err != nil {
		t.Fatal(err)
	}
}
func TestPreparationRuntimeBoundaryProvenanceIsChecked(t *testing.T) {
	for _, which := range []string{"hash", "round", "source", "service", "resource", "resource-owner", "unknown-result"} {
		t.Run(which, func(t *testing.T) {
			a, p, d, _ := preparationRuntimeSetup(t)
			ctx := context.Background()
			plan := preparationRuntimePlan(t, a, p, d)
			result, err := a.RecoverRuntime(ctx, "w", plan.IntentID, plan.RoundID)
			if err != nil {
				t.Fatal(err)
			}
			var proof RuntimeRecoveryBoundary
			a.Store.Get(ctx, "runtime_recovery_boundary", result.BoundaryProofID, &proof)
			switch which {
			case "hash":
				proof.PreparationHash = "foreign"
			case "round":
				proof.RoundID = "other-round"
			case "source":
				proof.SourceDevice.DebugTarget += "9"
			case "service":
				proof.Publication.Result = "not a BMS response"
			case "resource", "resource-owner", "unknown-result":
				var old contracts.PreparationRecord
				a.Store.Get(ctx, "preparation", d.PreparationID, &old)
				if which == "resource" {
					old.Resources[1].ProofRef = "hdc-install-completed:invented"
				} else if which == "resource-owner" {
					old.Resources[0].OwnerID = "foreign-preparation"
				} else {
					old.Steps[1].State = "completed"
				}
				a.Store.Put(ctx, "preparation", old.PreparationID, "w", old)
			}
			a.Store.Put(ctx, "runtime_recovery_boundary", proof.ProofID, "w", proof)
			if a.validateRuntimeBoundaries(ctx, result) == nil {
				t.Fatal("altered evidence accepted", which)
			}
		})
	}
}
func TestRuntimeRecoveryExplicitCancellationLeavesUnknownUntouched(t *testing.T) {
	a, p, input, d := runtimeSetup(t)
	ctx := context.Background()
	plan := runtimePlan(t, a, d)
	if _, err := a.CancelRuntimeRecoveryPlan(ctx, "w", plan.IntentID, ""); err == nil {
		t.Fatal("missing round cancelled a current plan")
	}
	cancelled, err := a.CancelRuntimeRecoveryPlan(ctx, "w", plan.IntentID, plan.RoundID)
	if err != nil || cancelled.Stage != "cancelled" {
		t.Fatal(cancelled, err)
	}
	var original contracts.NativeInput
	a.Store.Get(ctx, "input", input.InputID, &original)
	if !reflect.DeepEqual(original, input) || p.shutdowns+p.boots+p.closes != 0 {
		t.Fatal("cancel released unknown", original)
	}
	assertRuntimeFenced(t, a, d)
	if next := runtimePlan(t, a, d); next.IntentID == plan.IntentID || next.Subject != "native_inputs" {
		t.Fatal(next)
	}
}

func TestRuntimeRecoveryRejectsMalformedPlanWithoutMigrationOrCancellation(t *testing.T) {
	a, p, input, d := runtimeSetup(t)
	ctx := context.Background()
	plan := runtimePlan(t, a, d)
	plan.Subject = ""
	plan.RoundID = ""
	if err := a.Store.Put(ctx, "runtime_recovery_intent", plan.IntentID, "w", plan); err != nil {
		t.Fatal(err)
	}
	if _, err := a.RecoverRuntime(ctx, "w", plan.IntentID, ""); err == nil {
		t.Fatal("malformed plan executed")
	}
	if _, err := a.CancelRuntimeRecoveryPlan(ctx, "w", plan.IntentID, ""); err == nil {
		t.Fatal("malformed plan cancelled through an obsolete contract")
	}
	if _, err := a.PlanRuntimeRecovery(ctx, "w", d.DeviceID, providers.Preparation{}, RuntimeRecoveryRequest{Subject: "native_inputs"}); err == nil || err.Error() != "RUNTIME_RECOVERY_PLAN_INVALID" {
		t.Fatal("malformed owner migrated or used as a plan", err)
	}
	var stored RuntimeRecoveryIntent
	if _, err := a.Store.Get(ctx, "runtime_recovery_intent", plan.IntentID, &stored); err != nil || !reflect.DeepEqual(stored, plan) {
		t.Fatal("malformed plan mutated", err)
	}
	var original contracts.NativeInput
	if _, err := a.Store.Get(ctx, "input", input.InputID, &original); err != nil || !reflect.DeepEqual(original, input) || p.shutdowns+p.boots+p.closes != 0 {
		t.Fatal("invalid plan altered original native effects", err)
	}
	assertRuntimeFenced(t, a, d)
}
func TestPreparationRuntimeRecoveryReconcilesUnknownResetAfterEngineRestart(t *testing.T) {
	a, p, d, _ := preparationRuntimeSetup(t)
	ctx := context.Background()
	plan := preparationRuntimePlan(t, a, p, d)
	p.failBoot = true
	failed, err := a.RecoverRuntime(ctx, "w", plan.IntentID, plan.RoundID)
	if err == nil || failed.Stage != "boot_dispatching" {
		t.Fatal(failed, err)
	}
	p.state = "BootedNew"
	p.failBoot = false
	restarted := New(a.Store, a.Evidence, a.Privacy, nil)
	restarted.providers["harmony"] = p
	reconciled, err := restarted.RecoverRuntime(ctx, "w", plan.IntentID, plan.RoundID)
	if err != nil || reconciled.Stage != "boot_confirmed" || p.boots != 1 {
		t.Fatal(reconciled, err)
	}
	done, err := restarted.RecoverRuntime(ctx, "w", plan.IntentID, plan.RoundID)
	if err != nil || done.Stage != "completed" || p.boots != 1 {
		t.Fatal(done, err)
	}
}

func TestPreparationRecoveryPreflightFailureCanPlanNewRoundWithoutNewRecord(t *testing.T) {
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
	p.state = "Booted"
	retry, err := a.PlanRuntimeRecovery(ctx, "w", d.DeviceID, providers.Preparation{Artifact: p.material.Artifact, TestArtifact: p.material.TestArtifact}, RuntimeRecoveryRequest{Subject: "preparation", PreparationID: old.PreparationID, RoundID: first.RoundID, RetryPreparationID: current.PreparationID})
	if err != nil || retry.RoundID == first.RoundID || retry.SourcePreparation.PreparationID != old.PreparationID {
		t.Fatal(retry, err)
	}
	p.failPlan = false
	result, err := a.RecoverRuntime(ctx, "w", retry.IntentID, retry.RoundID)
	if err != nil || result.Stage != "completed" || len(result.BoundaryProofIDs) != 2 {
		t.Fatal(result, err)
	}
	if err = a.validateRuntimeBoundaries(ctx, result); err != nil {
		t.Fatal(err)
	}
	var original contracts.PreparationRecord
	if _, err = a.Store.Get(ctx, "preparation", old.PreparationID, &original); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(original.Steps, old.Steps) || original.Resources[1].ProofRef != failed.BoundaryProofID {
		t.Fatal("old unknown or first retirement proof rewritten", original)
	}
}

func TestNativeInputRuntimeRecoveryRetryKeepsOriginalInputAndReleaseProof(t *testing.T) {
	a, p, input, d := runtimeSetup(t)
	ctx := context.Background()
	first := runtimePlan(t, a, d)
	p.failPrepare = true
	failed, err := a.RecoverRuntime(ctx, "w", first.IntentID, first.RoundID)
	if err == nil || failed.Stage != "preparing" {
		t.Fatal(failed, err)
	}
	current, err := a.Device(ctx, d.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	p.before = p.after
	p.after.PID++
	p.after.StartSeconds++
	p.state = "Booted"
	retry, err := a.PlanRuntimeRecovery(ctx, "w", d.DeviceID, providers.Preparation{Artifact: p.material.Artifact}, RuntimeRecoveryRequest{Subject: "native_inputs", RoundID: first.RoundID, RetryPreparationID: current.PreparationID})
	if err != nil || retry.OldHold.HoldID != first.OldHold.HoldID || !reflect.DeepEqual(retry.Inputs, first.Inputs) {
		t.Fatal(retry, err)
	}
	p.failPrepare = false
	result, err := a.RecoverRuntime(ctx, "w", retry.IntentID, retry.RoundID)
	if err != nil || result.Stage != "completed" || len(result.BoundaryProofIDs) != 2 {
		t.Fatal(result, err)
	}
	var original contracts.NativeInput
	if _, err = a.Store.Get(ctx, "input", input.InputID, &original); err != nil {
		t.Fatal(err)
	}
	if runtimeInput(original) != runtimeInput(input) || original.StudioState != input.StudioState || original.Settlement != input.Settlement || !reflect.DeepEqual(original.Receipt, input.Receipt) || original.ReleaseProofRef != result.ProofID || !a.runtimeReleaseResolved(ctx, original) {
		t.Fatal("original unknown changed or release proof invalid", original)
	}
}
