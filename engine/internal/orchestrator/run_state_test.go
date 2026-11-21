package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
	"errors"
	"testing"
)

func runCellForTest(t *testing.T, run contracts.Run, device string) contracts.RunCellAssignment {
	t.Helper()
	for _, cell := range run.Assignments {
		if cell.DeviceID == device {
			return cell
		}
	}
	t.Fatalf("run %s has no assignment for device %s", run.RunID, device)
	return contracts.RunCellAssignment{}
}

func resetRunCellForTest(t *testing.T, o *Orchestrator, run contracts.Run, device, cellID string) (contracts.Run, contracts.RunCellAssignment) {
	t.Helper()
	_, err := o.Store.GetInWorkspace(t.Context(), "run", run.RunID, run.WorkspaceID, &run)
	if err != nil {
		t.Fatal(err)
	}
	current := run
	current.AssignmentRevision++
	cell := contracts.RunCellAssignment{CellID: cellID, DeviceID: device, State: "pending", AttemptIDs: []string{}, AssignmentRevision: current.AssignmentRevision}
	current.Assignments = []contracts.RunCellAssignment{cell}
	if err := o.Store.Put(t.Context(), "run", current.RunID, current.WorkspaceID, current); err != nil {
		t.Fatal(err)
	}
	return current, cell
}

func runAttemptForTest(t *testing.T, o *Orchestrator, ctx context.Context, run contracts.Run, definition workersup.Definition, test workersup.ManifestTest, device contracts.Device, hold contracts.Hold, network attemptNetwork, index int, previous, reason string, assignment contracts.RunCellAssignment) contracts.Attempt {
	t.Helper()
	attempt, err := o.runAttempt(ctx, run, definition, test, device, hold, network, index, previous, reason, assignment)
	if err != nil {
		t.Errorf("runAttempt(%s): %v", test.TestID, err)
	}
	return attempt
}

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
