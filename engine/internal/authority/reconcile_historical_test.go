package authority

import (
	"context"
	"reflect"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

// A complete current-instance journal may still include the immutable rows of
// a producer closed by the existing measured runtime-recovery transition.
type historicalReconcileProvider struct{ *recoveryFixture }

func (p *historicalReconcileProvider) Journal(ctx context.Context, d contracts.Device) (contracts.JournalProof, error) {
	return p.Fence(ctx, d, d.Epoch)
}

func historicalReconcileSetup(t *testing.T) (*Authority, *recoveryFixture, contracts.NativeInput, contracts.NativeInput, contracts.Hold) {
	t.Helper()
	ctx := context.Background()
	a, provider, original, device := runtimeSetup(t)
	provider.journalEntries = []contracts.Receipt{original.Receipt}
	plan := runtimePlan(t, a, device)
	if recovered, err := a.RecoverRuntime(ctx, "w", plan.IntentID, plan.RoundID); err != nil || recovered.Stage != "completed" {
		t.Fatal("durable runtime recovery failed", recovered, err)
	}
	var old contracts.NativeInput
	if _, err := a.Store.GetScoped(ctx, "input", original.InputID, "w", &old); err != nil || old.ReleaseProofRef == "" || !a.runtimeReleaseResolved(ctx, old) {
		t.Fatal("completed transition lacks exact release proof", old, err)
	}
	a.providers["ios"] = &historicalReconcileProvider{provider}
	hold, err := a.Acquire(ctx, "w", device.DeviceID, "new-principal", "manual")
	if err != nil {
		t.Fatal(err)
	}
	next, err := a.Device(ctx, device.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	current := contracts.NativeInput{InputID: "current-input", OwnerID: hold.OwnerID, DeviceID: next.DeviceID, Epoch: hold.Epoch, ProviderInstance: next.ProviderInstance, JournalInstanceID: next.JournalInstanceID, PayloadHash: "current-payload-hash", Operation: "tap", StudioState: "dispatching", Settlement: "unknown_in_flight", CertaintyMode: "device_journal", CreatedAt: store.Now()}
	current.Receipt = contracts.Receipt{InputID: current.InputID, PayloadHash: current.PayloadHash, Epoch: current.Epoch, ProviderInstance: current.ProviderInstance, JournalInstanceID: current.JournalInstanceID, Source: "device_journal", Seq: "1", Outcome: "in_flight", At: store.Now()}
	settled := current.Receipt
	settled.Outcome = "native_settled_error"
	settled.TerminalBasis = "fixture completed native mutation with failed readback"
	provider.journalEntries = append(provider.journalEntries, settled)
	next.ActiveInputID = current.InputID
	if err = a.Store.Batch(ctx, []store.Doc{{Kind: "input", ID: current.InputID, Workspace: "w", Value: current}, {Kind: "device", ID: next.DeviceID, Value: next}}, "fixture.pending_input", current.InputID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err = a.Stop(ctx, "w", capturedRecoveryDevice(t, a, ctx, next.DeviceID)); err != nil {
		t.Fatal(err)
	}
	return a, provider, old, current, hold
}

func TestReconcileHistoricalRuntimeProofPreservesOldUnknownAndSettlesCurrent(t *testing.T) {
	a, _, old, current, hold := historicalReconcileSetup(t)
	ctx := context.Background()
	if err := a.Reconcile(ctx, "w", capturedRecoveryDevice(t, a, ctx, current.DeviceID)); err != nil {
		t.Fatal("exact historical producer proof blocked current settlement", err)
	}
	var oldAfter, currentAfter contracts.NativeInput
	if _, err := a.Store.GetScoped(ctx, "input", old.InputID, "w", &oldAfter); err != nil || !reflect.DeepEqual(old, oldAfter) {
		t.Fatal("historical unknown was rewritten", oldAfter, err)
	}
	if _, err := a.Store.GetScoped(ctx, "input", current.InputID, "w", &currentAfter); err != nil || currentAfter.Settlement != "settled_error" || len(currentAfter.Reconciliations) != 1 || currentAfter.Receipt.Outcome != "native_settled_error" {
		t.Fatal("current terminal journal result not reconciled", currentAfter, err)
	}
	device, err := a.Device(ctx, current.DeviceID)
	if err != nil || device.Fenced || device.HoldID != "" || device.ActiveInputID != "" {
		t.Fatal("current device did not release", device, err)
	}
	released, err := a.Hold(ctx, hold.HoldID, "w")
	if err != nil || released.State != "released" {
		t.Fatal("current hold did not release", released, err)
	}
}

func TestReconcileHistoricalInflightRequiresExactRuntimeProof(t *testing.T) {
	for _, which := range []string{"current-provider", "current-inflight", "current-active-contact", "missing-input", "other-workspace", "other-device", "not-pending", "payload", "epoch", "provider", "journal", "missing-reference", "missing-proof", "boot-proof-only", "changed-input-snapshot", "incomplete-intent", "invalid-runtime-proof"} {
		t.Run(which, func(t *testing.T) {
			a, provider, old, current, hold := historicalReconcileSetup(t)
			ctx := context.Background()
			receipt := &provider.journalEntries[0]
			workspace := "w"
			switch which {
			case "current-provider":
				receipt.ProviderInstance = current.ProviderInstance
			case "current-inflight":
				provider.journalEntries[1].Outcome = "in_flight"
				provider.journalEntries[1].TerminalBasis = ""
			case "current-active-contact":
				provider.journalEntries[1].ActiveContact = true
			case "missing-input":
				receipt.InputID = "unrecorded-input"
			case "other-workspace":
				workspace = "other"
				revision, err := a.Store.GetScoped(ctx, "input", old.InputID, "w", &old)
				if err != nil {
					t.Fatal(err)
				}
				if err = a.Store.Batch(ctx, []store.Doc{{Kind: "input", ID: old.InputID, Workspace: "w", Expected: &revision, Delete: true}}, "fixture.input_scope", old.InputID, nil); err != nil {
					t.Fatal(err)
				}
			case "other-device":
				old.DeviceID = "another-device"
			case "not-pending":
				old.Settlement = "settled_error"
			case "payload":
				receipt.PayloadHash = "different-payload"
			case "epoch":
				receipt.Epoch = "999"
			case "provider":
				receipt.ProviderInstance = "unproven-provider"
			case "journal":
				receipt.JournalInstanceID = "unproven-journal"
			case "missing-reference":
				old.ReleaseProofRef = ""
			case "missing-proof":
				old.ReleaseProofRef = "nonexistent-proof"
			case "boot-proof-only":
				old.ReleaseProofRef = "weak-boot-proof"
				proof := BootProof{ProofID: old.ReleaseProofRef, DeviceID: old.DeviceID, OldBoot: "old", NewBoot: "new", OldProducerClosure: "closed"}
				if err := a.Store.Put(ctx, "boot_proof", proof.ProofID, "w", proof); err != nil {
					t.Fatal(err)
				}
			case "changed-input-snapshot":
				old.CreatedAt = "changed-snapshot"
			case "incomplete-intent":
				var proof RuntimeRecoveryProof
				if _, err := a.Store.Get(ctx, "runtime_recovery_proof", old.ReleaseProofRef, &proof); err != nil {
					t.Fatal(err)
				}
				var intent RuntimeRecoveryIntent
				if _, err := a.Store.GetScoped(ctx, "runtime_recovery_intent", proof.IntentID, "w", &intent); err != nil {
					t.Fatal(err)
				}
				intent.Stage = "needs_attention"
				if err := a.Store.Put(ctx, "runtime_recovery_intent", intent.IntentID, "w", intent); err != nil {
					t.Fatal(err)
				}
			case "invalid-runtime-proof":
				var proof RuntimeRecoveryProof
				if _, err := a.Store.Get(ctx, "runtime_recovery_proof", old.ReleaseProofRef, &proof); err != nil {
					t.Fatal(err)
				}
				proof.After = proof.Before
				if err := a.Store.Put(ctx, "runtime_recovery_proof", proof.ProofID, "w", proof); err != nil {
					t.Fatal(err)
				}
			}
			if err := a.Store.Put(ctx, "input", old.InputID, workspace, old); err != nil {
				t.Fatal(err)
			}
			if which == "boot-proof-only" && a.releaseResolved(ctx, old) {
				t.Fatal("incomplete boot proof fixture was accepted as a real release")
			}
			if err := a.Reconcile(ctx, "w", capturedRecoveryDevice(t, a, ctx, current.DeviceID)); err == nil || err.Error() != "NATIVE_STILL_IN_FLIGHT" {
				t.Fatal("uncovered nonterminal producer was admitted", err)
			}
			var oldAfter, currentAfter contracts.NativeInput
			if _, err := a.Store.GetScoped(ctx, "input", old.InputID, workspace, &oldAfter); err != nil || !reflect.DeepEqual(old, oldAfter) {
				t.Fatal("blocked reconciliation changed historical input", oldAfter, err)
			}
			if _, err := a.Store.GetScoped(ctx, "input", current.InputID, "w", &currentAfter); err != nil || !reflect.DeepEqual(current, currentAfter) {
				t.Fatal("blocked reconciliation changed current unknown", currentAfter, err)
			}
			device, err := a.Device(ctx, current.DeviceID)
			if err != nil || !device.Fenced || device.HoldID != hold.HoldID || device.ActiveInputID != current.InputID {
				t.Fatal("blocked reconciliation released device ownership", device, err)
			}
			active, err := a.Hold(ctx, hold.HoldID, "w")
			if err != nil || active.State == "released" {
				t.Fatal("blocked reconciliation released hold", active, err)
			}
		})
	}
}
