package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/testsupport/device"
	"errors"
	"testing"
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
		<-p.resume
	}
	return observation, err
}

func TestInputSettlingDuringCaptureCannotMakeObservationAfterSettled(t *testing.T) {
	a, p, h := setup(t)
	ctx := context.Background()
	slow := &slowObservation{Provider: p, entered: make(chan struct{}), resume: make(chan struct{})}
	a.providers["android"] = slow
	done := make(chan contracts.Observation, 1)
	failure := make(chan error, 1)
	go func() {
		observation, err := a.Observe(ctx, "w", h.HoldID)
		done <- observation
		failure <- err
	}()
	<-slow.entered
	if _, err := a.Input(ctx, "w", h.HoldID, "", "overlap", "launch", map[string]any{"app": "dev.vilox.fixture"}, ""); err != nil {
		t.Fatal(err)
	}
	close(slow.resume)
	observation := <-done
	if err := <-failure; err != nil {
		t.Fatal(err)
	}
	if observation.AfterSettled {
		t.Fatal("screenshot captured before input was called proof after settlement")
	}
}
