package authority

import (
	"context"
	"testing"
)

func TestShutdownCheckPreservesActiveOwners(t *testing.T) {
	a := New(nil, nil, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	call := a.registerCall("device", "input", cancel)
	if err := a.CheckShutdown(); err == nil || err.Error() != "STUDIO_INPUT_PRODUCER_STILL_ACTIVE" {
		t.Fatal(err)
	}
	if ctx.Err() != nil {
		t.Fatal("read-only shutdown check cancelled a native owner")
	}
	a.finishCall("device", "input", call)
	preparation := &preparationCall{cancel: cancel, done: make(chan struct{})}
	a.mu.Lock()
	a.preparations["preparation"] = preparation
	a.mu.Unlock()
	if err := a.CheckShutdown(); err == nil || err.Error() != "AUTHORITY_PREPARATION_STILL_ACTIVE" {
		t.Fatal(err)
	}
	if ctx.Err() != nil {
		t.Fatal("read-only shutdown check cancelled preparation")
	}
	a.finishPreparation("preparation", preparation)
	if err := a.CheckShutdown(); err != nil {
		t.Fatal("finished producers still block shutdown", err)
	}
}
