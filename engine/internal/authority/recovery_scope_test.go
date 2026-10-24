package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	testdevice "dev.vilox/engine/internal/testsupport/device"
	"errors"
	"testing"
)

func TestAttemptCriticalBackendRetainsItsRunDeviceOwner(t *testing.T) {
	a, _, manual := setup(t)
	ctx := context.Background()
	if err := a.Release(ctx, "w", manual.HoldID); err != nil {
		t.Fatal(err)
	}
	hold, err := a.Acquire(ctx, "w", manual.DeviceID, "run", "run")
	if err != nil {
		t.Fatal(err)
	}
	if err = a.Store.Put(ctx, "run", "run", "w", contracts.Run{RunID: "run", WorkspaceID: "w", AttemptIDs: []string{"attempt"}}); err != nil {
		t.Fatal(err)
	}
	if err = a.Store.Put(ctx, "attempt", "attempt", "w", contracts.Attempt{AttemptID: "attempt", RunID: "run", DeviceID: hold.DeviceID}); err != nil {
		t.Fatal(err)
	}
	if err = a.Store.Put(ctx, "closure", "backend", "w", contracts.ResourceClosure{ResourceID: "backend", OwnerScope: "attempt", OwnerID: "attempt", DeviceID: hold.DeviceID, Kind: "backend_request", Critical: true, Status: "unresolved"}); err != nil {
		t.Fatal(err)
	}
	if err = a.Release(ctx, "w", hold.HoldID); err == nil {
		t.Fatal("run hold ignored attempt-owned critical backend")
	}
	if clear, err := a.ClosuresClearDevice(ctx, "run", "another-device"); err != nil || !clear {
		t.Fatal("unrelated device was blocked", clear, err)
	}
	if _, err = a.Stop(ctx, "w", capturedRecoveryDevice(t, a, ctx, hold.DeviceID)); err != nil {
		t.Fatal(err)
	}
	if err = a.Reconcile(ctx, "w", capturedRecoveryDevice(t, a, ctx, hold.DeviceID)); err == nil {
		t.Fatal("P-a bypassed related critical backend")
	}
}

type delayedInputReply struct {
	*testdevice.Provider
	finished chan struct{}
	reply    chan struct{}
}

func (p *delayedInputReply) Input(ctx context.Context, d contracts.Device, command contracts.NativeCommand) (contracts.Receipt, error) {
	_, err := p.Provider.Input(ctx, d, command)
	close(p.finished)
	<-p.reply
	if err != nil {
		return contracts.Receipt{}, err
	}
	return contracts.Receipt{}, errors.New("lost reply after native terminal")
}

func TestLateLostReplyCannotUndoPaOrFenceTheNewOwner(t *testing.T) {
	a, p, hold := setup(t)
	ctx := context.Background()
	delayed := &delayedInputReply{Provider: p, finished: make(chan struct{}), reply: make(chan struct{})}
	a.providers["android"] = delayed
	done := make(chan error, 1)
	go func() {
		_, err := a.Input(ctx, "w", hold.HoldID, "", "late", "launch", map[string]any{"app": "dev.vilox.fixture"}, "")
		done <- err
	}()
	<-delayed.finished
	if _, err := a.Stop(ctx, "w", capturedRecoveryDevice(t, a, ctx, hold.DeviceID)); err != nil {
		t.Fatal(err)
	}
	if err := a.Reconcile(ctx, "w", capturedRecoveryDevice(t, a, ctx, hold.DeviceID)); err != nil {
		t.Fatal(err)
	}
	next, err := a.Acquire(ctx, "w", hold.DeviceID, "new-owner", "manual")
	if err != nil {
		t.Fatal(err)
	}
	close(delayed.reply)
	if err = <-done; err != nil {
		t.Fatal("trusted terminal reconciliation was discarded", err)
	}
	d, err := a.Device(ctx, hold.DeviceID)
	if err != nil || d.Fenced || d.HoldID != next.HoldID {
		t.Fatal("late reply overwrote new owner", d, err)
	}
	var input contracts.NativeInput
	if _, err = a.Store.Get(ctx, "input", "late", &input); err != nil || input.Settlement != "settled_ok" || len(input.Reconciliations) != 1 {
		t.Fatal(input, err)
	}
}

func TestPaCannotInferNotSentFromAnotherNativeInstance(t *testing.T) {
	a, _, hold := setup(t)
	ctx := context.Background()
	old := contracts.NativeInput{InputID: "old", OwnerID: "previous-owner", DeviceID: hold.DeviceID, ProviderInstance: "old-provider", JournalInstanceID: "old-journal", Epoch: "1", Settlement: "unknown_maybe_dispatched", CertaintyMode: "device_journal"}
	if err := a.Store.Put(ctx, "input", old.InputID, "w", old); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Stop(ctx, "w", capturedRecoveryDevice(t, a, ctx, hold.DeviceID)); err != nil {
		t.Fatal(err)
	}
	if err := a.Reconcile(ctx, "w", capturedRecoveryDevice(t, a, ctx, hold.DeviceID)); err == nil || err.Error() != "INPUT_INSTANCE_PROOF_MISMATCH" {
		t.Fatal("foreign journal absence was trusted", err)
	}
	old.ReleaseProofRef = "boot-release"
	if err := a.Store.Put(ctx, "boot_proof", "boot-release", "w", BootProof{ProofID: "boot-release", DeviceID: hold.DeviceID, OldBoot: "old", NewBoot: "new", OldProducerClosure: "trusted-old-producers-closed"}); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.Put(ctx, "input", old.InputID, "w", old); err != nil {
		t.Fatal(err)
	}
	if err := a.Reconcile(ctx, "w", capturedRecoveryDevice(t, a, ctx, hold.DeviceID)); err == nil || err.Error() != "INPUT_INSTANCE_PROOF_MISMATCH" {
		t.Fatal("unverified boot claim was trusted", err)
	}
	var after contracts.NativeInput
	if _, err := a.Store.Get(ctx, "input", "old", &after); err != nil || after.Settlement != "unknown_maybe_dispatched" || len(after.Reconciliations) != 0 {
		t.Fatal("history rewritten by unverified P-b", after, err)
	}
}

func TestPaPreservesGenuinelyBootReleasedHistoricalInput(t *testing.T) {
	a, old, previous := bootOwnerSetup(t)
	ctx := context.Background()
	hold, err := a.Acquire(ctx, "w", previous.DeviceID, "new-owner", "manual")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Stop(ctx, "w", capturedRecoveryDevice(t, a, ctx, hold.DeviceID)); err != nil {
		t.Fatal(err)
	}
	if err := a.Reconcile(ctx, "w", capturedRecoveryDevice(t, a, ctx, hold.DeviceID)); err != nil {
		t.Fatal(err)
	}
	var after contracts.NativeInput
	if _, err := a.Store.Get(ctx, "input", old.InputID, &after); err != nil || after.Settlement != old.Settlement || len(after.Reconciliations) != 0 {
		t.Fatal("P-b history rewritten by later P-a", after, err)
	}
}
