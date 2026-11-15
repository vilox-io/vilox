package authority

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

type replacementPlanningGate struct {
	*replacementFixture
	entered chan struct{}
	resume  chan struct{}
}

func (p *replacementPlanningGate) PlanPreparation(ctx context.Context, r contracts.PreparationRecord, request providers.Preparation) (contracts.PreparationRecord, error) {
	close(p.entered)
	select {
	case <-p.resume:
		return p.replacementFixture.PlanPreparation(ctx, r, request)
	case <-ctx.Done():
		return r, ctx.Err()
	}
}

func TestExecutorReplacementAcceptsFactsRefreshDuringPreflightAndBeforeExecute(t *testing.T) {
	a, p, d, artifact := replacementSetup(t)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var before contracts.Device
	initialRevision, err := a.Store.Get(ctx, "device", d.DeviceID, &before)
	if err != nil {
		t.Fatal(err)
	}
	gate := &replacementPlanningGate{replacementFixture: p, entered: make(chan struct{}), resume: make(chan struct{})}
	a.providers["android"] = gate
	type result struct {
		plan contracts.ExecutorReplacement
		err  error
	}
	done := make(chan result, 1)
	go func() {
		plan, err := a.PlanExecutorReplacement(ctx, "w", "real-owner", "replace-facts", d.DeviceID, d.PreparationID, artifact, "")
		done <- result{plan, err}
	}()
	<-gate.entered
	// These are the production discovery/control writers, not a synthetic
	// revision bump. Both publish facts while the artifact preflight is open.
	_, discoveryErr := a.List(ctx, true)
	controlErr := a.ProbeControls(ctx)
	_, aliasErr := a.SetAlias(ctx, d.DeviceID, "display-only change during preflight")
	close(gate.resume)
	planned := <-done
	if discoveryErr != nil || controlErr != nil || aliasErr != nil || planned.err != nil {
		t.Fatal(discoveryErr, controlErr, aliasErr, planned.plan, planned.err)
	}
	a.providers["android"] = p
	var frozen executorReplacement
	if _, err := a.Store.Get(ctx, "executor_replacement", planned.plan.ReplacementID, &frozen); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(frozen.Device, d) || !reflect.DeepEqual(frozen.Scope.Device, d) {
		t.Fatal("observation adopted another scope instead of retaining the frozen plan", frozen)
	}
	if _, err := a.List(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err := a.ProbeControls(ctx); err != nil {
		t.Fatal(err)
	}
	current, err := a.SetAlias(ctx, d.DeviceID, "display-only change before execute")
	if err != nil {
		t.Fatal(err)
	}
	var persisted contracts.Device
	revision, err := a.Store.Get(ctx, "device", d.DeviceID, &persisted)
	if err != nil || revision <= initialRevision || current.Presence.CheckedAt == d.Presence.CheckedAt || current.Control.CheckedAt == d.Control.CheckedAt {
		t.Fatal("the real observation writers did not advance facts/revision", current, revision, initialRevision, err)
	}
	finished := executeReplacement(t, a, planned.plan.ReplacementID)
	if finished.State != "completed" || p.retired != 1 || p.prepared != 1 || !reflect.DeepEqual(p.order, []string{"close:native_launcher", "uninstall", "prepare"}) {
		t.Fatal("observation facts blocked or repeated the frozen lifecycle", finished, p.order)
	}
}

func TestExecutorReplacementRejectsScopeChangeWhilePreflightIsOpen(t *testing.T) {
	for _, change := range []string{"carrier", "input-sequence", "other-owner"} {
		t.Run(change, func(t *testing.T) {
			a, p, d, artifact := replacementSetup(t)
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			gate := &replacementPlanningGate{replacementFixture: p, entered: make(chan struct{}), resume: make(chan struct{})}
			a.providers["android"] = gate
			done := make(chan error, 1)
			go func() {
				_, err := a.PlanExecutorReplacement(ctx, "w", "real-owner", "replace-changing", d.DeviceID, d.PreparationID, artifact, "")
				done <- err
			}()
			<-gate.entered
			var writeErr error
			if change == "other-owner" {
				writeErr = a.Store.Put(ctx, "executor_replacement_owner", d.DeviceID, "w", replacementOwner{"another-plan", "another-principal", "w"})
			} else {
				if change == "carrier" {
					d.DebugTarget = "a different pinned transport"
				} else {
					d.NativeSequence++
				}
				writeErr = a.Store.Put(ctx, "device", d.DeviceID, "", d)
			}
			close(gate.resume)
			err := <-done
			if writeErr != nil || err == nil {
				t.Fatal("changed scope was planned", writeErr, err)
			}
			var plan executorReplacement
			if _, err = a.Store.Get(ctx, "executor_replacement", "replace-changing", &plan); !errors.Is(err, store.ErrNotFound) {
				t.Fatal("invalid plan escaped admission", plan, err)
			}
			if p.retired != 0 || p.prepared != 0 || len(p.order) != 0 {
				t.Fatal("preflight dispatched an effect", p.order)
			}
		})
	}
}

func TestExecutorReplacementInputBetweenPlanAndExecuteInvalidatesPlan(t *testing.T) {
	a, p, d, artifact := replacementSetup(t)
	ctx := t.Context()
	d.Fenced = false
	if err := a.Store.Put(ctx, "device", d.DeviceID, "", d); err != nil {
		t.Fatal(err)
	}
	frozen := planReplacement(t, a, d, artifact, "replace-before-input")
	hold, err := a.Acquire(ctx, "w", d.DeviceID, "real-owner", "manual")
	if err != nil {
		t.Fatal(err)
	}
	input, err := a.Input(ctx, "w", hold.HoldID, "", "intervening-input", "launch", map[string]any{"app": "dev.vilox.fixture"}, "")
	if err != nil || input.Settlement != "settled_ok" {
		t.Fatal(input, err)
	}
	if err = a.Release(ctx, "w", hold.HoldID); err != nil {
		t.Fatal(err)
	}
	current := capturedDevice(t, a, ctx, d.DeviceID)
	if !sameControlIdentity(d, current) || current.NativeSequence != d.NativeSequence+1 {
		t.Fatal("fixture failed to isolate a real input within the same released owner/generation", d, current)
	}
	if _, err = a.ExecuteExecutorReplacement(ctx, "w", "real-owner", frozen.ReplacementID); err == nil || err.Error() != "EXECUTOR_REPLACEMENT_REVISION_CHANGED" {
		t.Fatal("an intervening completed input was treated as observation noise", err)
	}
	if p.retired != 0 || p.prepared != 0 || len(p.order) != 0 {
		t.Fatal("invalid plan dispatched replacement effects", p.order)
	}
}

func TestExecutorReplacementKeepsDeviceCASAtBothFullAdmissionBarriers(t *testing.T) {
	for _, phase := range []string{"plan", "execute"} {
		t.Run(phase, func(t *testing.T) {
			a, p, d, artifact := replacementSetup(t)
			ctx := t.Context()
			id := "replace-late-cas"
			if phase == "execute" {
				planReplacement(t, a, d, artifact, id)
			}
			operation := "INSERT"
			if phase == "execute" {
				operation = "UPDATE"
			}
			// Change the real revision after the replacement write, before the
			// device guard in the same FULL SQLite transaction. No retry or
			// generation projection may bypass this last atomic admission gate.
			if _, err := a.Store.DB.Exec(`CREATE TRIGGER late_replacement_device AFTER ` + operation + ` ON docs WHEN NEW.kind='executor_replacement' BEGIN UPDATE docs SET revision=revision+1 WHERE kind='device'; END;`); err != nil {
				t.Fatal(err)
			}
			var err error
			if phase == "plan" {
				_, err = a.PlanExecutorReplacement(ctx, "w", "real-owner", id, d.DeviceID, d.PreparationID, artifact, "")
			} else {
				_, err = a.ExecuteExecutorReplacement(ctx, "w", "real-owner", id)
			}
			if !errors.Is(err, store.ErrConflict) || p.retired != 0 || p.prepared != 0 || len(p.order) != 0 {
				t.Fatal("late revision escaped FULL CAS before effects", phase, err, p.order)
			}
			var replacement executorReplacement
			_, err = a.Store.Get(ctx, "executor_replacement", id, &replacement)
			if phase == "plan" && !errors.Is(err, store.ErrNotFound) || phase == "execute" && (err != nil || replacement.Public.State != "planned") {
				t.Fatal("failed admission partially committed", phase, replacement, err)
			}
			var owner replacementOwner
			if _, err = a.Store.Get(ctx, "executor_replacement_owner", d.DeviceID, &owner); !errors.Is(err, store.ErrNotFound) {
				t.Fatal("failed admission installed an owner", owner, err)
			}
		})
	}
}
