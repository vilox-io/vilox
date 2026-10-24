package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	testdevice "dev.vilox/engine/internal/testsupport/device"
	"errors"
	"sync"
	"testing"
	"time"
)

type slowPreparation struct {
	*testdevice.Provider
	entered chan struct{}
	resume  chan struct{}
}

func (p *slowPreparation) ExecutePreparation(ctx context.Context, r contracts.PreparationRecord, index int) (providers.PreparationResult, error) {
	close(p.entered)
	<-p.resume
	return p.Provider.ExecutePreparation(ctx, r, index)
}
func TestStopWinsOverAsynchronousPreparation(t *testing.T) {
	for _, wireless := range []bool{false, true} {
		t.Run(map[bool]string{false: "prepare", true: "wireless"}[wireless], func(t *testing.T) {
			a, p, h := setup(t)
			ctx := context.Background()
			if e := a.Release(ctx, "w", h.HoldID); e != nil {
				t.Fatal(e)
			}
			if wireless {
				a.providers["android"] = &bindingLifecycleProvider{Provider: p}
				if _, e := a.Prepare(ctx, h.DeviceID, providers.Preparation{WorkspaceID: "w"}); e != nil {
					t.Fatal(e)
				}
			}
			slow := &slowPreparation{Provider: p, entered: make(chan struct{}), resume: make(chan struct{})}
			a.providers["android"] = slow
			done := make(chan error, 1)
			go func() {
				if wireless {
					_, e := a.ConnectWireless(ctx, "w", h.DeviceID, providers.WirelessRequest{})
					done <- e
				} else {
					_, e := a.Prepare(ctx, h.DeviceID, providers.Preparation{WorkspaceID: "w"})
					done <- e
				}
			}()
			waitRecoveryBoundary(t, slow.entered)
			if _, e := a.Stop(ctx, "w", capturedRecoveryDevice(t, a, ctx, h.DeviceID)); e != nil {
				t.Fatal(e)
			}
			stopped, _ := a.Device(ctx, h.DeviceID)
			close(slow.resume)
			if e := <-done; e == nil || e.Error() != "PREPARATION_STATE_CHANGED" {
				t.Fatal("stale preparation was not rejected", e)
			}
			after, _ := a.Device(ctx, h.DeviceID)
			if !after.Fenced || after.Epoch != stopped.Epoch {
				t.Fatal("preparation undid stop", after)
			}
			if _, e := a.completedPreparationBinding(ctx, after); e == nil {
				t.Fatal("interrupted preparation published a usable binding")
			}
		})
	}
}

type failedFence struct{ *testdevice.Provider }

func (p failedFence) Fence(context.Context, contracts.Device, string) (contracts.JournalProof, error) {
	return contracts.JournalProof{}, errors.New("device unavailable")
}

func TestDeviceFenceTransportFailureDoesNotPoisonHostDurability(t *testing.T) {
	a, p, h := setup(t)
	a.providers["android"] = failedFence{p}
	if _, e := a.Stop(context.Background(), "w", capturedRecoveryDevice(t, a, context.Background(), h.DeviceID)); e == nil {
		t.Fatal("transport failure hidden")
	}
	d, _ := a.Device(context.Background(), h.DeviceID)
	if !d.Fenced || a.poisoned.Load() {
		t.Fatal("device must remain fenced without poisoning other devices", d, a.poisoned.Load())
	}
}

type slowObservation struct {
	*testdevice.Provider
	entered chan struct{}
	resume  chan struct{}
	first   bool
}

func (p *slowObservation) Observe(ctx context.Context, d contracts.Device) (providers.RawObservation, error) {
	observation, err := p.Provider.Observe(ctx, d)
	if !p.first {
		p.first = true
		close(p.entered)
		select {
		case <-p.resume:
		case <-ctx.Done():
			return providers.RawObservation{}, ctx.Err()
		}
	}
	return observation, err
}

type lostInputResponse struct{ *testdevice.Provider }

func (p lostInputResponse) Input(ctx context.Context, d contracts.Device, c contracts.NativeCommand) (contracts.Receipt, error) {
	if _, err := p.Provider.Input(ctx, d, c); err != nil {
		return contracts.Receipt{}, err
	}
	return contracts.Receipt{}, errors.New("test transport lost the terminal response")
}

func TestInputReconciliationDuringCaptureCannotMakeObservationAfterSettled(t *testing.T) {
	a, p, h := setup(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// UI work cannot interleave with a native capture. Journal reconciliation
	// still uses the independent control path and may settle a prior input.
	a.providers["android"] = lostInputResponse{p}
	input, err := a.Input(ctx, "w", h.HoldID, "", "overlap", "launch", map[string]any{"app": "dev.vilox.fixture"}, "")
	if err == nil || input.Settlement != "unknown_maybe_dispatched" {
		t.Fatal("fixture did not lose the input response", input, err)
	}
	if _, err = a.Stop(ctx, "w", capturedRecoveryDevice(t, a, ctx, h.DeviceID)); err != nil {
		t.Fatal(err)
	}
	slow := &slowObservation{Provider: p, entered: make(chan struct{}), resume: make(chan struct{})}
	a.providers["android"] = slow
	done := make(chan contracts.Observation, 1)
	failure := make(chan error, 1)
	finished := make(chan struct{})
	var release sync.Once
	go func() {
		defer close(finished)
		observation, err := a.Observe(ctx, "w", h.HoldID)
		done <- observation
		failure <- err
	}()
	defer func() { release.Do(func() { close(slow.resume) }); cancel(); <-finished }()
	select {
	case <-slow.entered:
	case <-ctx.Done():
		t.Fatal("capture did not enter", ctx.Err())
	}
	if err := a.Reconcile(ctx, "w", capturedRecoveryDevice(t, a, ctx, h.DeviceID)); err != nil {
		t.Fatal(err)
	}
	var settled contracts.NativeInput
	if _, err = a.Store.Get(ctx, "input", "overlap", &settled); err != nil || settled.Settlement != "settled_ok" || len(settled.Reconciliations) != 1 {
		t.Fatal("independent journal reconciliation failed", settled, err)
	}
	release.Do(func() { close(slow.resume) })
	observation := <-done
	if err := <-failure; err != nil {
		t.Fatal(err)
	}
	if observation.AfterSettled {
		t.Fatal("capture preceding reconciliation became proof after settlement")
	}
}
