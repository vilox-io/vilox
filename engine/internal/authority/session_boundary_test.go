package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
	"sync"
	"testing"
	"time"
)

type unsentProvider struct {
	providers.Provider
	calls int
}

func (p *unsentProvider) Execute(context.Context, contracts.Device, contracts.NativeCommand) (contracts.NativeExecutionReply, error) {
	p.calls++
	return contracts.NativeExecutionReply{}, &providers.TransportError{Written: false, Cause: errors.New("carrier unavailable before write")}
}
func TestUnsentNativeRequestIsQueryableWithoutDispatchOrAutomaticRetry(t *testing.T) {
	a, base, h := setup(t)
	p := &unsentProvider{Provider: base}
	a.providers["android"] = p
	ctx := context.Background()
	params := map[string]any{"app": "dev.vilox.fixture"}
	first, e := a.Input(ctx, "w", h.HoldID, "", "not-sent", "launch", params, "")
	var typed *Error
	if !errors.As(e, &typed) || !typed.NotAdmitted || first.Settlement != "not_sent" {
		t.Fatal(first, e)
	}
	again, _ := a.Input(ctx, "w", h.HoldID, "", "not-sent", "launch", params, "")
	if again.Settlement != "not_sent" || p.calls != 1 || len(base.Commands()) != 0 {
		t.Fatal("unsent request was retried", again, p.calls)
	}
	d := capturedDevice(t, a, ctx, h.DeviceID)
	if d.Fenced || d.ActiveInputID != "" {
		t.Fatal("known not-sent request retained SDK ownership", d)
	}
}

type blockedSDKProvider struct {
	providers.Provider
	mu                            sync.Mutex
	active, stopping              bool
	calls                         int
	entered, release, stopEntered chan struct{}
	once                          sync.Once
}

func (p *blockedSDKProvider) Execute(_ context.Context, _ contracts.Device, c contracts.NativeCommand) (contracts.NativeExecutionReply, error) {
	p.mu.Lock()
	p.active = true
	p.calls++
	p.mu.Unlock()
	close(p.entered)
	<-p.release // The controlled SDK call has really not returned before this.
	p.mu.Lock()
	p.active = false
	stopped := p.stopping
	p.mu.Unlock()
	status := "completed"
	if stopped {
		status = "interrupted"
	}
	return contracts.NativeExecutionReply{RequestID: c.RequestID, SessionID: c.SessionID, Status: status, Code: "SDK_RETURNED"}, nil
}
func (p *blockedSDKProvider) StopSession(_ context.Context, d contracts.Device) (contracts.NativeSessionStopResult, error) {
	p.mu.Lock()
	p.stopping = true
	active := p.active
	p.mu.Unlock()
	p.once.Do(func() { close(p.stopEntered) })
	state := "stopped"
	if active {
		state = "stopping"
	}
	return contracts.NativeSessionStopResult{SessionID: d.SessionID, State: state}, nil
}
func (p *blockedSDKProvider) SessionStatus(_ context.Context, d contracts.Device) (contracts.NativeExecutionStatus, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	state := "idle"
	if p.stopping {
		state = "stopped"
	}
	if p.active {
		if p.stopping {
			state = "stopping"
		} else {
			state = "running"
		}
	}
	return contracts.NativeExecutionStatus{SessionID: d.SessionID, State: state}, nil
}
func TestStopAcknowledgementCannotReleaseTheSdkTaskOrAdmitAnotherInput(t *testing.T) {
	a, base, h := setup(t)
	ctx := context.Background()
	p := &blockedSDKProvider{Provider: base, entered: make(chan struct{}), release: make(chan struct{}), stopEntered: make(chan struct{})}
	a.providers["android"] = p
	a.SetSettleTimeoutForTest(5 * time.Second)
	inputDone := make(chan error, 1)
	go func() {
		_, e := a.Input(ctx, "w", h.HoldID, "", "blocked", "launch", map[string]any{"app": "dev.vilox.fixture"}, "")
		inputDone <- e
	}()
	waitRecoveryBoundary(t, p.entered)
	var released sync.Once
	defer released.Do(func() { close(p.release) })
	expected := capturedDevice(t, a, ctx, h.DeviceID)
	stopDone := make(chan error, 1)
	go func() { _, e := a.Stop(ctx, "w", expected); stopDone <- e }()
	waitRecoveryBoundary(t, p.stopEntered)
	select {
	case e := <-stopDone:
		t.Fatal("stopping ACK released active SDK call", e)
	default:
	}
	if e := a.Release(ctx, "w", h.HoldID); e == nil {
		t.Fatal("active SDK source released hold")
	}
	if _, e := a.Input(ctx, "w", h.HoldID, "", "later", "launch", map[string]any{"app": "dev.vilox.fixture"}, ""); e == nil {
		t.Fatal("input entered stopping session")
	}
	released.Do(func() { close(p.release) })
	select {
	case e := <-stopDone:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("actual SDK return did not complete stop")
	}
	select {
	case <-inputDone:
	case <-time.After(5 * time.Second):
		t.Fatal("original handler did not drain")
	}
	if p.calls != 1 {
		t.Fatal("stopped session dispatched another task", p.calls)
	}
	var original contracts.NativeInput
	a.Store.Get(ctx, "input", "blocked", &original)
	if original.Settlement != "interrupted" {
		t.Fatal("stopped task became successful", original)
	}
}
