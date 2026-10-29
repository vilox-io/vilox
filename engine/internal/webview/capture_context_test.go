package webview

import (
	"context"
	"testing"
	"time"
)

func TestDOMInputRejectsOwnerChangeDuringVerification(t *testing.T) {
	m, db, scope, d, observation, browser := managerFixture(t)
	_, inspection := bindAndInspect(t, m, scope, d, observation)
	d, command := admittedWebCommand(t, db, scope, d, observation, inspection)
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
		t.Fatal("owner verification was not reached")
	}
	browser.owner.ProcessStart = "new-process"
	close(release)
	got := <-done
	if got.err != nil || got.outcome != "rejected_before_effect" || got.basis != "App owner changed before DOM input" || browser.page.mutations != 0 {
		t.Fatalf("changed owner received input: %+v, mutations=%d", got, browser.page.mutations)
	}
}
