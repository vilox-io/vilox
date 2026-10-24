package webview

import (
	"context"
	"testing"
	"time"
)

func TestOwnerReadCannotExtendDOMCaptureInputLifetime(t *testing.T) {
	m, db, scope, d, observation, browser := managerFixture(t)
	_, inspection := bindAndInspect(t, m, scope, d, observation)
	d, command := admittedWebCommand(t, db, scope, d, observation, inspection)
	entry := m.bindings[inspection.Binding.ContextID]
	// The captured permission is valid when Execute begins, but expires while
	// the actual asynchronous owner verification is still waiting.
	expires := time.Now().Add(captureInputLifetime)
	capture := entry.captures[inspection.CaptureID]
	capture.at = expires.Add(-captureInputLifetime)
	entry.captures[inspection.CaptureID] = capture
	entered, release := make(chan struct{}), make(chan struct{})
	browser.verifyHook = func() error { close(entered); <-release; return nil }
	type result struct {
		outcome, basis string
		err            error
	}
	done := make(chan result, 1)
	go func() {
		receipt, err := m.Execute(context.Background(), d, command, observation)
		done <- result{receipt.Outcome, receipt.TerminalBasis, err}
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("owner read was not reached while capture was valid")
	}
	timer := time.NewTimer(time.Until(expires) + time.Millisecond)
	<-timer.C
	close(release)
	got := <-done
	if got.err != nil || got.outcome != "rejected_before_effect" || got.basis != "web capture expired before DOM input" || browser.page.mutations != 0 {
		t.Fatalf("expired capture sent input: %+v, mutations=%d", got, browser.page.mutations)
	}
}
