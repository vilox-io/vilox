package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"errors"
	"testing"
)

func TestAttemptRegistrationIsAtomicBeforeAnyEffect(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	r := contracts.Run{RunID: "run", WorkspaceID: "w", DefinitionHash: "definition", DeviceIDs: []string{"device"}, AttemptIDs: []string{}, Lifecycle: "running"}
	if err = s.Put(ctx, "run", r.RunID, "w", r); err != nil {
		t.Fatal(err)
	}
	o := &Orchestrator{Store: s}
	a := contracts.Attempt{AttemptID: "a", RunID: r.RunID, DeviceID: "device", DefinitionHash: r.DefinitionHash, Lifecycle: "running"}
	if _, err = s.DB.Exec("PRAGMA query_only=ON"); err != nil {
		t.Fatal(err)
	}
	if err = o.registerAttempt(ctx, r, a); err == nil {
		t.Fatal("write failure hidden")
	}
	var saved contracts.Run
	if _, err = s.Get(ctx, "run", r.RunID, &saved); err != nil || len(saved.AttemptIDs) != 0 {
		t.Fatal(saved, err)
	}
	var attempt contracts.Attempt
	if _, err = s.Get(ctx, "attempt", a.AttemptID, &attempt); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("partial registration", attempt, err)
	}
	if s.DispatchError() == nil {
		t.Fatal("storage failure did not close dispatch admission")
	}
}
