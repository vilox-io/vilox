package runtimecontrol

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func lifecycleFixture(t *testing.T, inventory func(context.Context) ([]Resource, error)) *Lifecycle {
	t.Helper()
	c, err := NewLifecycle(Paths{Root: filepath.Join(t.TempDir(), "runtime")}, Instance{RuntimeID: "exact-runtime", StoreID: "one-store"}, inventory)
	if err != nil {
		t.Fatal(err)
	}
	return c
}
func TestStopRequiresExactInstanceAndPreservesBusyWork(t *testing.T) {
	c := lifecycleFixture(t, func(context.Context) ([]Resource, error) {
		return []Resource{{Kind: "network_session", ID: "active"}}, nil
	})
	if _, err := c.Stop(context.Background(), "another", true); err == nil || err.Error() != "RUNTIME_ID_MISMATCH" {
		t.Fatal(err)
	}
	if _, err := c.Stop(context.Background(), "exact-runtime", false); err == nil || err.Error() != "ENGINE_BUSY" {
		t.Fatal(err)
	}
	if s, _ := c.Status(context.Background()); s.Phase != "ready" || len(s.Resources) != 1 {
		t.Fatal(s)
	}
	s, err := c.Stop(context.Background(), "exact-runtime", true)
	if err != nil || s.Phase != "closing" || s.ShutdownID == "" {
		t.Fatal(s, err)
	}
	if _, err = c.Begin(false); err == nil {
		t.Fatal("new work admitted after stop")
	}
	end, err := c.Begin(true)
	if err != nil {
		t.Fatal("resource closure denied", err)
	}
	end()
	next, err := c.Stop(context.Background(), "exact-runtime", true)
	if err != nil || next.ShutdownID != s.ShutdownID {
		t.Fatal("shutdown owner changed", next, err)
	}
}
func TestDrainWaitsForAdmittedResponseBeforeClosingServices(t *testing.T) {
	c := lifecycleFixture(t, nil)
	finish, err := c.Begin(false)
	if err != nil {
		t.Fatal(err)
	}
	defer finish()
	var responseRetired atomic.Bool
	closed := make(chan bool, 1)
	exited := make(chan struct{})
	c.SetShutdown(func(context.Context) error {
		closed <- responseRetired.Load()
		return nil
	}, func() { close(exited) })
	if _, err = c.Stop(context.Background(), "exact-runtime", true); err != nil {
		t.Fatal(err)
	}
	c.StartStop()
	if _, err = c.Begin(false); err == nil {
		t.Fatal("drain admitted new work")
	}
	if s, _ := c.Status(context.Background()); s.InFlight != 1 {
		t.Fatal(s)
	}
	responseRetired.Store(true)
	finish()
	select {
	case retired := <-closed:
		if !retired {
			t.Fatal("services closed while an admitted response was still owned")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("drained services did not close")
	}
	select {
	case <-exited:
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown did not finish preserving its recovery receipt")
	}
}

func TestFinalServiceClosureSealsDomainAdmission(t *testing.T) {
	c := lifecycleFixture(t, nil)
	closing, release, exited := make(chan struct{}), make(chan struct{}), make(chan struct{})
	c.SetShutdown(func(ctx context.Context) error {
		close(closing)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}, func() { close(exited) })
	defer func() {
		close(release)
		select {
		case <-exited:
		case <-time.After(3 * time.Second):
			t.Error("shutdown callback did not retire")
		}
	}()
	if _, err := c.Stop(context.Background(), "exact-runtime", true); err != nil {
		t.Fatal(err)
	}
	// Cleanup can still enter during draining. It owns its complete response.
	finish, err := c.Begin(true)
	if err != nil {
		t.Fatal(err)
	}
	defer finish()
	c.StartStop()
	if status, _ := c.Status(context.Background()); status.InFlight != 1 {
		t.Fatal(status)
	}
	select {
	case <-closing:
		t.Fatal("services closed before cleanup retired")
	default:
	}
	finish()
	select {
	case <-closing:
	case <-time.After(3 * time.Second):
		t.Fatal("services did not begin closing")
	}
	for _, closure := range []bool{false, true} {
		finish, err := c.Begin(closure)
		if err == nil {
			finish()
			t.Fatal("late domain request entered final service closure", closure)
		}
		if err.Error() != "ENGINE_CLOSING" {
			t.Fatal(err)
		}
	}
	// A repeated stop must not start a second service shutdown.
	c.StartStop()
}

func TestFailedServiceClosureReopensOnlyCleanup(t *testing.T) {
	c := lifecycleFixture(t, nil)
	c.SetShutdown(func(context.Context) error { return errors.New("unclosed resource") }, nil)
	if _, err := c.Stop(context.Background(), "exact-runtime", true); err != nil {
		t.Fatal(err)
	}
	c.StartStop()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	timer := time.NewTicker(time.Millisecond)
	defer timer.Stop()
	for {
		status, err := c.Status(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if status.Phase == "needs_attention" {
			break
		}
		select {
		case <-timer.C:
		case <-ctx.Done():
			t.Fatal("failed shutdown did not preserve its recovery state")
		}
	}
	if finish, err := c.Begin(false); err == nil {
		finish()
		t.Fatal("new work entered after failed shutdown")
	}
	finish, err := c.Begin(true)
	if err != nil {
		t.Fatal("cleanup remained sealed after failed shutdown", err)
	}
	finish()
}

func TestShutdownObservationTimeoutCanResumeTheSameOwner(t *testing.T) {
	c := lifecycleFixture(t, nil)
	c.ShutdownTimeout = 20 * time.Millisecond
	completed, exited := make(chan struct{}), make(chan struct{})
	var observations atomic.Int32
	c.SetShutdown(func(ctx context.Context) error {
		observations.Add(1)
		select {
		case <-completed:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}, func() { close(exited) })
	first, err := c.Stop(context.Background(), "exact-runtime", true)
	if err != nil {
		t.Fatal(err)
	}
	c.StartStop()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		status, err := c.Status(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if status.Phase == "needs_attention" {
			break
		}
		select {
		case <-tick.C:
		case <-deadline.C:
			t.Fatal("expired observation did not retain its recovery state")
		}
	}
	close(completed)
	next, err := c.Stop(context.Background(), "exact-runtime", true)
	if err != nil || next.ShutdownID != first.ShutdownID {
		t.Fatal("retry replaced the shutdown owner", first, next, err)
	}
	c.StartStop()
	select {
	case <-exited:
	case <-deadline.C:
		t.Fatal("retry could not observe completed domain shutdown")
	}
	if observations.Load() != 2 {
		t.Fatal("unexpected number of shutdown observations", observations.Load())
	}
}
