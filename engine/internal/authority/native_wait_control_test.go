package authority

import (
	"context"
	"errors"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

func setCandidateControl(t *testing.T, a *Authority, device string, change func(*contracts.DeviceControl)) int64 {
	t.Helper()
	lane := a.lane(device)
	lane.Lock()
	defer lane.Unlock()
	var current contracts.Device
	if _, err := a.Store.Get(context.Background(), "device", device, &current); err != nil {
		t.Fatal(err)
	}
	change(&current.Control)
	if err := a.Store.Put(context.Background(), "device", device, "", current); err != nil {
		t.Fatal(err)
	}
	revision, err := a.Store.Get(context.Background(), "device", device, &current)
	if err != nil {
		t.Fatal(err)
	}
	return revision
}

func TestNativeCandidateRefreshesAReadCrossingControlLifetime(t *testing.T) {
	a, p, h := compoundFixture(t)
	checked := time.Now().Add(-controlFactLifetime + 2*time.Second)
	setCandidateControl(t, a, h.DeviceID, func(c *contracts.DeviceControl) { c.CheckedAt = checked.Format(time.RFC3339Nano) })
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	scope, err := a.nativeScope(ctx, "w", h.HoldID, "")
	if err != nil {
		t.Fatal(err)
	}
	p.candidate = func(ctx context.Context, _ int, _ *contracts.NativeCandidate) error {
		timer := time.NewTimer(time.Until(checked.Add(controlFactLifetime + 20*time.Millisecond)))
		defer timer.Stop()
		select {
		case <-timer.C:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	candidate, err := scope.readFacts(ctx, false, providers.CaptureOptions{})
	if err != nil || candidate.ObsID != "" || time.Since(checked) <= controlFactLifetime {
		t.Fatal("matching live response was rejected at the old fact deadline", candidate, err)
	}
	current, err := a.Device(ctx, h.DeviceID)
	if err != nil || RequireControl(current) != nil || current.Control.CheckedAt == checked.Format(time.RFC3339Nano) {
		t.Fatal("valid candidate did not refresh pinned control", current.Control, err)
	}
	if p.full.Load() != 0 || len(p.inputs()) != 0 || len(scope.observations) != 0 || len(scope.evidence) != 0 {
		t.Fatal("candidate refresh published evidence or admitted input")
	}
}

func TestNativeCandidateCannotOverwriteLaterControlFailure(t *testing.T) {
	a, p, h := compoundFixture(t)
	ctx := context.Background()
	scope, err := a.nativeScope(ctx, "w", h.HoldID, "")
	if err != nil {
		t.Fatal(err)
	}
	// The candidate has already been received and validated. A failure saved
	// before its lane recheck is a later host fact and must remain authoritative.
	candidate, err := p.ObserveCandidate(ctx, scope.device, providers.CaptureOptions{})
	if err != nil {
		t.Fatal(err)
	}
	received := time.Now()
	if err = providers.ValidateCandidate(candidate, scope.device, providers.CaptureOptions{}); err != nil {
		t.Fatal(err)
	}
	revision := setCandidateControl(t, a, h.DeviceID, func(c *contracts.DeviceControl) {
		c.Status, c.CheckedAt, c.Basis = "disconnected", time.Now().Format(time.RFC3339Nano), "later actual probe failed"
	})
	if _, err = scope.candidateState(ctx, received); err == nil {
		t.Fatal("older response overrode the later failure")
	}
	var rejected *Error
	if !errors.As(err, &rejected) || rejected.Code != "DEVICE_CONTROL_UNAVAILABLE" {
		t.Fatal(err)
	}
	var current contracts.Device
	after, err := a.Store.Get(ctx, "device", h.DeviceID, &current)
	if err != nil || after != revision || current.Control.Status != "disconnected" || current.Control.Basis != "later actual probe failed" {
		t.Fatal("later failure was rewritten", current.Control, revision, after, err)
	}
}

func TestNativeCandidateRefreshIsNotOneDeviceWritePerPoll(t *testing.T) {
	a, p, h := compoundFixture(t)
	ctx := context.Background()
	initial := setCandidateControl(t, a, h.DeviceID, func(c *contracts.DeviceControl) {
		c.CheckedAt = time.Now().Add(-monitorRefreshInterval - time.Second).Format(time.RFC3339Nano)
	})
	scope, err := a.nativeScope(ctx, "w", h.HoldID, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = scope.readFacts(ctx, false, providers.CaptureOptions{}); err != nil {
		t.Fatal(err)
	}
	var first contracts.Device
	firstRevision, err := a.Store.Get(ctx, "device", h.DeviceID, &first)
	if err != nil || firstRevision != initial+1 {
		t.Fatal("due control fact was not refreshed once", initial, firstRevision, err)
	}
	for range 10 {
		if _, err = scope.readFacts(ctx, false, providers.CaptureOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	var last contracts.Device
	lastRevision, err := a.Store.Get(ctx, "device", h.DeviceID, &last)
	if err != nil || lastRevision != firstRevision || last.Control.CheckedAt != first.Control.CheckedAt {
		t.Fatal("readiness polls caused high-frequency fact writes", firstRevision, lastRevision, err)
	}
	if p.full.Load() != 0 || len(p.inputs()) != 0 || len(scope.observations) != 0 {
		t.Fatal("candidate refresh became an input capture")
	}
}
