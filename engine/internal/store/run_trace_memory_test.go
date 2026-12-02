package store

import (
	"context"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func TestRunTraceReadsMemorySubjects(t *testing.T) {
	ctx := context.Background()
	db := openClosureTestStore(t)
	const (
		workspace = "workspace_trace_memory"
		runID     = "run_trace_memory"
		attemptID = "attempt_trace_memory"
		holdID    = "hold_trace_memory"
		deviceID  = "device_trace_memory"
		inputID   = "input_trace_memory"
		operation = "operation_trace_memory"
	)
	docs := []Doc{
		{Kind: "attempt", ID: attemptID, Workspace: workspace, Value: contracts.Attempt{
			AttemptID: attemptID, RunID: runID, DeviceID: deviceID, HoldID: holdID, Lifecycle: "active", CellID: "cell_trace_memory",
		}},
		{Kind: "hold", ID: holdID, Workspace: workspace, Value: contracts.Hold{
			HoldID: holdID, DeviceID: deviceID, WorkspaceID: workspace, OwnerID: runID, OwnerKind: "run", State: "active",
		}},
		{Kind: "input", ID: inputID, Workspace: workspace, Value: contracts.NativeInput{
			InputID: inputID, OwnerID: runID, DeviceID: deviceID, AttemptID: attemptID, HoldID: holdID, Operation: "act",
		}},
		{Kind: "native_operation", ID: operation, Workspace: workspace, Value: contracts.NativeOperationJournal{
			OperationID: operation, WorkspaceID: workspace, HoldID: holdID, AttemptID: attemptID, DeviceID: deviceID, Kind: "act",
		}},
	}
	if err := db.Batch(ctx, docs, "input.settled", inputID, map[string]any{"inputId": inputID}); err != nil {
		t.Fatal(err)
	}

	inputs, more, err := db.TraceInputPage(ctx, workspace, runID, attemptID, "", 50)
	if err != nil {
		t.Fatal(err)
	}
	if more || len(inputs) != 1 || inputs[0].InputID != inputID {
		t.Fatalf("trace inputs = %#v, more = %v", inputs, more)
	}

	asOf, err := db.Seq(ctx)
	if err != nil {
		t.Fatal(err)
	}
	events, more, err := db.TraceEventPage(ctx, workspace, runID, attemptID, "", asOf, 50)
	if err != nil {
		t.Fatal(err)
	}
	if more || len(events) != 1 || events[0].Kind != "input.settled" || events[0].SubjectID != inputID {
		t.Fatalf("trace events = %#v, more = %v", events, more)
	}
}
