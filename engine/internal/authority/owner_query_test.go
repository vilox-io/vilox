package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"reflect"
	"testing"
)

type bootBoundaryProvider struct {
	providers.Provider
	next contracts.Device
}

func (p *bootBoundaryProvider) Boot(context.Context, contracts.Device) (string, error) {
	return p.next.BootIdentity, nil
}
func (p *bootBoundaryProvider) ExecutePreparation(_ context.Context, r contracts.PreparationRecord, _ int) (providers.PreparationResult, error) {
	next := p.next
	next.HoldID, next.ActiveInputID = r.BaseDevice.HoldID, r.BaseDevice.ActiveInputID
	return providers.PreparationResult{Device: next}, nil
}
func (p *bootBoundaryProvider) Fence(_ context.Context, d contracts.Device, epoch string) (contracts.JournalProof, error) {
	proof := contracts.JournalProof{Complete: true, AtomicFence: true, UniquePath: true, ProviderInstance: d.ProviderInstance, JournalInstanceID: d.JournalInstanceID, FenceEpoch: epoch, FenceSeq: "1", Entries: []contracts.Receipt{}}
	proof.Checksum = contracts.JournalChecksum(proof)
	return proof, nil
}
func (p *bootBoundaryProvider) Journal(ctx context.Context, d contracts.Device) (contracts.JournalProof, error) {
	return p.Fence(ctx, d, d.Epoch)
}

// Runs the actual Authority preparation, uncertain dispatch and boot recovery
// transitions against an isolated provider. It is not device acceptance.
func bootOwnerSetup(t *testing.T) (*Authority, contracts.NativeInput, contracts.Hold) {
	t.Helper()
	a, provider, initial := setup(t)
	ctx := context.Background()
	if err := a.Release(ctx, "w", initial.HoldID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Prepare(ctx, initial.DeviceID, providers.Preparation{WorkspaceID: "w"}); err != nil {
		t.Fatal(err)
	}
	hold, err := a.Acquire(ctx, "w", initial.DeviceID, "boot-owner", "manual")
	if err != nil {
		t.Fatal(err)
	}
	if err := provider.SetInputFault("boot-unknown", "disconnect"); err != nil {
		t.Fatal(err)
	}
	observation, err := a.Observe(ctx, "w", hold.HoldID)
	if err != nil {
		t.Fatal(err)
	}
	input, err := a.Input(ctx, "w", hold.HoldID, "", "boot-unknown", "tap", map[string]any{"app": "dev.vilox.fixture", "selector": map[string]any{"id": "login"}}, observation.ObsID)
	if err == nil || !pending(input) {
		t.Fatal("unknown dispatch fixture not reached", input, err)
	}
	d, err := a.Device(ctx, hold.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	d.Capabilities["boot.identity"] = contracts.Capability{Operation: "boot.identity", Status: "available", Basis: "isolated boot fixture"}
	if err := a.Store.Put(ctx, "device", d.DeviceID, "", d); err != nil {
		t.Fatal(err)
	}
	next := d
	next.BootIdentity += "-next"
	next.ProviderInstance += "-next"
	next.JournalInstanceID += "-next"
	next.ControllerBinding += "-next"
	a.providers["android"] = &bootBoundaryProvider{Provider: provider, next: next}
	if _, err := a.RecoverBoot(ctx, "w", d.DeviceID, providers.Preparation{WorkspaceID: "w"}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Store.Get(ctx, "input", input.InputID, &input); err != nil {
		t.Fatal(err)
	}
	return a, input, hold
}

func TestOwnerDeviceClosedUsesMeasuredBootProofWithoutRewritingUnknown(t *testing.T) {
	a, input, hold := bootOwnerSetup(t)
	before, _ := json.Marshal(input)
	if !a.releaseResolved(context.Background(), input) {
		t.Fatal("real boot transition not recognized")
	}
	clear, err := a.OwnerDeviceClosed(context.Background(), "w", hold.OwnerID, hold.DeviceID)
	if err != nil || !clear {
		t.Fatal("measured boot failed owner query", clear, err)
	}
	var after contracts.NativeInput
	if _, err := a.Store.Get(context.Background(), "input", input.InputID, &after); err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(after)
	if string(before) != string(encoded) || !pending(after) {
		t.Fatal("closure query rewrote historical uncertainty")
	}
}

func TestOwnerDeviceClosedRejectsMissingRetargetedOrPartialBootProof(t *testing.T) {
	for _, field := range []string{"missing-reference", "missing-proof", "proof-id", "device", "old-boot", "new-boot", "new-provider", "closure", "old-preparation", "hold", "hold-closure", "new-preparation", "input-identity", "workspace"} {
		t.Run(field, func(t *testing.T) {
			a, input, hold := bootOwnerSetup(t)
			ctx := context.Background()
			var proof BootProof
			proofRevision, err := a.Store.Get(ctx, "boot_proof", input.ReleaseProofRef, &proof)
			if err != nil {
				t.Fatal(err)
			}
			originalID := proof.ProofID
			switch field {
			case "missing-reference":
				input.ReleaseProofRef = ""
			case "missing-proof":
				input.ReleaseProofRef = "nonexistent"
			case "proof-id":
				proof.ProofID = "foreign-proof"
			case "device":
				proof.DeviceID = "foreign-device"
			case "old-boot":
				proof.OldBoot = proof.NewBoot
			case "new-boot":
				proof.NewBoot += "-unproven"
			case "new-provider":
				proof.NewProvider += "-unproven"
			case "closure":
				proof.OldProducerClosure = "someone-says-closed"
			case "old-preparation":
				rows, err := a.Preparations(ctx, "w", input.DeviceID)
				if err != nil {
					t.Fatal(err)
				}
				for _, p := range rows {
					if p.Kind != "boot" {
						p.State = "needs_attention"
						if err := a.Store.Put(ctx, "preparation", p.PreparationID, "w", p); err != nil {
							t.Fatal(err)
						}
					}
				}
			case "hold":
				var current contracts.Hold
				if _, err := a.Store.Get(ctx, "hold", hold.HoldID, &current); err != nil {
					t.Fatal(err)
				}
				current.ReleaseProof = "unrelated-proof"
				if err := a.Store.Put(ctx, "hold", hold.HoldID, "w", current); err != nil {
					t.Fatal(err)
				}
			case "hold-closure":
				var closure contracts.ResourceClosure
				if _, err := a.Store.Get(ctx, "closure", hold.HoldID, &closure); err != nil {
					t.Fatal(err)
				}
				closure.OwnerID = "other-owner"
				if err := a.Store.Put(ctx, "closure", hold.HoldID, "w", closure); err != nil {
					t.Fatal(err)
				}
			case "new-preparation":
				rows, err := a.Preparations(ctx, "w", input.DeviceID)
				if err != nil {
					t.Fatal(err)
				}
				for _, p := range rows {
					if p.Kind == "boot" {
						p.CandidateDevice.BootIdentity = "unproven"
						if err := a.Store.Put(ctx, "preparation", p.PreparationID, "w", p); err != nil {
							t.Fatal(err)
						}
					}
				}
			case "input-identity":
				input.PayloadHash = "foreign-hash"
			case "workspace":
				if err := a.Store.Batch(ctx, []store.Doc{{Kind: "boot_proof", ID: proof.ProofID, Workspace: "w", Expected: &proofRevision, Delete: true}}, "test.proof.removed", proof.ProofID, nil); err != nil {
					t.Fatal(err)
				}
				if err := a.Store.Put(ctx, "boot_proof", proof.ProofID, "other", proof); err != nil {
					t.Fatal(err)
				}
			}
			if field != "workspace" {
				if err := a.Store.Put(ctx, "boot_proof", originalID, "w", proof); err != nil {
					t.Fatal(err)
				}
			}
			if field == "missing-reference" || field == "missing-proof" {
				if err := a.Store.Put(ctx, "input", input.InputID, "w", input); err != nil {
					t.Fatal(err)
				}
			}
			if a.releaseResolved(ctx, input) {
				t.Fatal("invalid boot chain covered unknown", field)
			}
		})
	}
}

func TestOwnerDeviceClosedAcceptsExactRuntimeProofAndRejectsUncoveredUnknown(t *testing.T) {
	a, _, input, d := runtimeSetup(t)
	ctx := context.Background()
	var hold contracts.Hold
	if _, err := a.Store.Get(ctx, "hold", d.HoldID, &hold); err != nil {
		t.Fatal(err)
	}
	if clear, err := a.OwnerDeviceClosed(ctx, "w", hold.OwnerID, d.DeviceID); err != nil || clear {
		t.Fatal("unknown without proof was covered", clear, err)
	}
	plan := runtimePlan(t, a, d)
	if _, err := a.RecoverRuntime(ctx, "w", plan.IntentID, plan.RoundID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Store.Get(ctx, "input", input.InputID, &input); err != nil {
		t.Fatal(err)
	}
	original := input
	if clear, err := a.OwnerDeviceClosed(ctx, "w", hold.OwnerID, d.DeviceID); err != nil || !clear {
		t.Fatal("strict runtime proof was ignored", clear, err)
	}
	var proof RuntimeRecoveryProof
	if _, err := a.Store.Get(ctx, "runtime_recovery_proof", input.ReleaseProofRef, &proof); err != nil {
		t.Fatal(err)
	}
	proof.OldHold.OwnerID = "unrelated-owner"
	if err := a.Store.Put(ctx, "runtime_recovery_proof", proof.ProofID, "w", proof); err != nil {
		t.Fatal(err)
	}
	if clear, err := a.OwnerDeviceClosed(ctx, "w", hold.OwnerID, d.DeviceID); err != nil || clear {
		t.Fatal("fake runtime proof was accepted", clear, err)
	}
	if _, err := a.Store.Get(ctx, "input", input.InputID, &input); err != nil || !reflect.DeepEqual(original, input) {
		t.Fatal("owner query changed old input", input, err)
	}
}
