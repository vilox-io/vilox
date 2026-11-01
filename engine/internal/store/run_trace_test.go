package store

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func traceFixture(t *testing.T, s *Store) {
	t.Helper()
	docs := []Doc{}
	for _, scope := range []struct{ workspace, run, attempt, hold, binding, flow string }{
		{"w", "run", "a", "h", "b", "f"}, {"w", "run", "a2", "h2", "b2", "f2"},
		{"w", "neighbor", "other-a", "other-h", "other-b", "other-f"}, {"other", "foreign", "foreign-a", "foreign-h", "foreign-b", "foreign-f"},
	} {
		q := scope
		docs = append(docs,
			Doc{Kind: "run", ID: q.run, Workspace: q.workspace, Value: contracts.Run{RunID: q.run, WorkspaceID: q.workspace}},
			Doc{Kind: "attempt", ID: q.attempt, Workspace: q.workspace, Value: contracts.Attempt{AttemptID: q.attempt, RunID: q.run, DeviceID: "same-device", HoldID: q.hold, BindingID: q.binding}},
			Doc{Kind: "hold", ID: q.hold, Workspace: q.workspace, Value: contracts.Hold{HoldID: q.hold, WorkspaceID: q.workspace, OwnerKind: "run", OwnerID: q.run, DeviceID: "same-device"}},
			Doc{Kind: "input", ID: q.attempt + "-input", Workspace: q.workspace, Value: contracts.NativeInput{InputID: q.attempt + "-input", OwnerID: q.run, AttemptID: q.attempt, HoldID: q.hold, DeviceID: "same-device", Operation: "sdk.call", Settlement: "running", SessionID: "native"}},
			Doc{Kind: "binding", ID: q.binding, Workspace: q.workspace, Value: contracts.Binding{BindingID: q.binding, OwnerScope: "run", OwnerID: q.run, AttemptID: q.attempt, DeviceID: "same-device", SessionID: "borrowed-manual-session"}},
			Doc{Kind: "flow", ID: q.flow, Workspace: q.workspace, Value: contracts.Flow{FlowID: q.flow, BindingID: q.binding, SessionID: "borrowed-manual-session"}},
			Doc{Kind: "closure", ID: q.attempt + ":worker", Workspace: q.workspace, Value: contracts.ResourceClosure{ResourceID: q.attempt + ":worker", OwnerScope: "attempt", OwnerID: q.attempt}},
			Doc{Kind: "native_operation", ID: q.attempt + "-native", Workspace: q.workspace, Value: contracts.NativeOperationJournal{OperationID: q.attempt + "-native", WorkspaceID: q.workspace, HoldID: q.hold, AttemptID: q.attempt, DeviceID: "same-device"}},
			Doc{Kind: "app_sdk_session", ID: q.attempt + "-sdk", Workspace: q.workspace, Value: map[string]any{"sessionId": q.attempt + "-sdk", "workspaceId": q.workspace, "holdId": q.hold, "attemptId": q.attempt, "deviceId": "same-device"}},
			Doc{Kind: "network_endpoint", ID: q.attempt + "-endpoint", Workspace: q.workspace, Value: contracts.NetworkAttemptEndpoint{EndpointID: q.attempt + "-endpoint", WorkspaceID: q.workspace, RunID: q.run, AttemptID: q.attempt, DeviceID: "same-device"}},
			Doc{Kind: "proxy_route", ID: q.attempt + "-route", Workspace: q.workspace, Value: contracts.ProxyRoute{RouteID: q.attempt + "-route", WorkspaceID: q.workspace, RunID: q.run, AttemptID: q.attempt, DeviceID: "same-device"}},
			Doc{Kind: "network_recording", ID: q.attempt + "-recording", Workspace: q.workspace, Value: contracts.NetworkRecording{RecordingID: q.attempt + "-recording", BindingID: q.binding, AttemptID: q.attempt}},
		)
	}
	if err := s.Batch(t.Context(), docs, "fixture.setup", "unowned", nil); err != nil {
		t.Fatal(err)
	}
}

func traceRead(t *testing.T, s *Store, workspace, run, attempt, after string, limit int) ([]contracts.Event, string, bool) {
	t.Helper()
	var more bool
	value, high, err := s.Snapshot(t.Context(), func(ctx context.Context) (any, error) {
		high, err := s.Seq(ctx)
		if err != nil {
			return nil, err
		}
		events, next, err := s.TraceEventPage(ctx, workspace, run, attempt, after, high, limit)
		more = next
		return events, err
	})
	if err != nil {
		t.Fatal(err)
	}
	return value.([]contracts.Event), high, more
}

func TestRunTraceEventsRetainOriginalPayloadAndSequenceAcrossSQLiteReopen(t *testing.T) {
	root := t.TempDir()
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	traceFixture(t, s)
	wanted := []struct{ kind, subject string }{
		{"run.start", "run"}, {"run.register_attempt", "run"}, {"attempt.updated", "a"}, {"hold.acquired", "h"},
		{"input.updated", "a-input"}, {"input.dispatching", "a-input"}, {"input.settled", "a-input"},
		{"network.activated", "b"}, {"flow.updated", "f"}, {"network.stream_committed", "f"},
		{"worker.context_planned", "a"}, {"closure.updated", "a:worker"}, {"native.operation_started", "a-native"}, {"app_sdk.updated", "a-sdk"},
		{"network.endpoint_planned", "a-endpoint"}, {"network.route_updated", "a-route"}, {"network.recording_stopped", "a-recording"},
		{"debug.paused", "old-checkpoint"}, {"debug.resumed", "old-checkpoint"},
	}
	for _, event := range wanted {
		data := map[string]any{"original": event.kind, "number": json.Number("9007199254740993")}
		if event.kind == "run.register_attempt" || strings.HasPrefix(event.kind, "debug.") {
			data["runId"], data["attemptId"], data["checkpointId"] = "run", "a", event.subject
		}
		if err := s.Append(t.Context(), "w", event.kind, event.subject, data); err != nil {
			t.Fatal(err)
		}
	}
	// Equal and misleading timestamps never establish ownership or order.
	if _, err := s.DB.Exec("UPDATE events SET at='2026-10-31T00:00:00Z'"); err != nil {
		t.Fatal(err)
	}
	for _, event := range []struct{ workspace, kind, subject string }{
		{"w", "run.start", "neighbor"}, {"w", "input.settled", "other-a-input"}, {"w", "flow.updated", "other-f"},
		{"w", "network.endpoint_planned", "other-a-endpoint"}, {"w", "network.route_updated", "other-a-route"}, {"w", "network.recording_stopped", "other-a-recording"},
		{"other", "input.settled", "a-input"}, {"w", "device.session_stopped", "same-device"},
		{"w", "network.closed", "borrowed-manual-session"}, {"w", "debug.paused", "unbound-checkpoint"},
	} {
		if err := s.Append(t.Context(), event.workspace, event.kind, event.subject, map[string]any{"foreign": true}); err != nil {
			t.Fatal(err)
		}
	}
	// One neighboring burst must not become a global event scan on every page.
	tx, err := s.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for index := 0; index < 2000; index++ {
		if _, err := tx.Exec("INSERT INTO events(workspace,kind,subject,body,at) VALUES('w','flow.updated','other-f','{}','same-time')"); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	all, high, more := traceRead(t, s, "w", "run", "", "", 100)
	if len(all) != len(wanted) || more {
		t.Fatal("unowned events entered the run", len(all), more, all)
	}
	for index, event := range all {
		if event.Kind != wanted[index].kind || event.SubjectID != wanted[index].subject || event.At != "2026-10-31T00:00:00Z" {
			t.Fatal("event order or original timestamp changed", index, event)
		}
		if data := event.Data.(map[string]any); data["original"] != event.Kind || data["number"] != json.Number("9007199254740993") || data["settlement"] != nil {
			t.Fatal("history was replaced with current facts", event)
		}
	}
	before, _ := json.Marshal(all)
	var current contracts.NativeInput
	if _, err := s.Get(t.Context(), "input", "a-input", &current); err != nil {
		t.Fatal(err)
	}
	current.Settlement = "settled_ok"
	if err := s.Put(t.Context(), "input", current.InputID, "w", current); err != nil {
		t.Fatal(err)
	}
	// Replace the latest debug document entirely: old event linkage is durable.
	if err := s.Put(t.Context(), "debug_checkpoint", "a", "w", contracts.DebugCheckpoint{RunID: "run", AttemptID: "a", CheckpointID: "new-checkpoint"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(root)
	if err != nil {
		t.Fatal(err)
	}
	page := []contracts.Event{}
	after := ""
	for {
		items, more, err := s.TraceEventPage(t.Context(), "w", "run", "", after, high, 3)
		if err != nil || len(items) == 0 {
			t.Fatal(items, err)
		}
		page = append(page, items...)
		after = items[len(items)-1].Seq
		if !more {
			break
		}
	}
	afterBytes, _ := json.Marshal(page)
	if !reflect.DeepEqual(before, afterBytes) {
		t.Fatal("SQLite reopen/current facts changed original history", string(before), string(afterBytes))
	}
	inputs, _, err := s.TraceInputPage(t.Context(), "w", "run", "a", "", 100)
	if err != nil || len(inputs) != 1 || inputs[0].Settlement != "settled_ok" {
		t.Fatal("current facts stopped reflecting settlement", inputs, err)
	}
}

func TestRunTraceScopeIndexesRejectForgedInputAndAttemptLinks(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	traceFixture(t, s)
	for _, input := range []contracts.NativeInput{
		{InputID: "foreign-attempt", OwnerID: "run", AttemptID: "other-a", DeviceID: "same-device"},
		{InputID: "foreign-hold", OwnerID: "run", AttemptID: "a", HoldID: "other-h", DeviceID: "same-device"},
		{InputID: "foreign-device", OwnerID: "run", AttemptID: "a", HoldID: "h", DeviceID: "different-device"},
	} {
		if err := s.Put(t.Context(), "input", input.InputID, "w", input); err != nil {
			t.Fatal(err)
		}
	}
	for _, forged := range []Doc{
		{Kind: "native_operation", ID: "wrong-hold-native", Workspace: "w", Value: contracts.NativeOperationJournal{OperationID: "wrong-hold-native", WorkspaceID: "w", HoldID: "h2", AttemptID: "a", DeviceID: "same-device"}},
		{Kind: "app_sdk_session", ID: "wrong-hold-sdk", Workspace: "w", Value: map[string]any{"sessionId": "wrong-hold-sdk", "workspaceId": "w", "holdId": "h2", "attemptId": "a", "deviceId": "same-device"}},
		{Kind: "network_endpoint", ID: "wrong-run-endpoint", Workspace: "w", Value: contracts.NetworkAttemptEndpoint{EndpointID: "wrong-run-endpoint", WorkspaceID: "w", RunID: "run", AttemptID: "other-a", DeviceID: "same-device"}},
		{Kind: "proxy_route", ID: "wrong-device-route", Workspace: "w", Value: contracts.ProxyRoute{RouteID: "wrong-device-route", WorkspaceID: "w", RunID: "run", AttemptID: "a", DeviceID: "different-device"}},
		{Kind: "network_recording", ID: "wrong-binding-recording", Workspace: "w", Value: contracts.NetworkRecording{RecordingID: "wrong-binding-recording", BindingID: "b", AttemptID: "other-a"}},
	} {
		if err := s.Put(t.Context(), forged.Kind, forged.ID, forged.Workspace, forged.Value); err != nil {
			t.Fatal(err)
		}
		if kind := map[string]string{"native_operation": "native.operation_updated", "app_sdk_session": "app_sdk.updated"}[forged.Kind]; kind != "" {
			if err := s.Append(t.Context(), "w", kind, forged.ID, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := s.Append(t.Context(), "w", "attempt.updated", "a2", map[string]any{"second": true}); err != nil {
		t.Fatal(err)
	}
	events, _, _ := traceRead(t, s, "w", "run", "a", "", 100)
	if len(events) != 0 {
		t.Fatal("forged subject or foreign attempt entered history", events)
	}
	events, _, _ = traceRead(t, s, "w", "run", "", "", 100)
	for _, event := range events {
		if strings.HasPrefix(event.SubjectID, "wrong-") || strings.HasPrefix(event.SubjectID, "foreign-") {
			t.Fatal("contradictory identity entered run history", event)
		}
	}
	inputs, _, err := s.TraceInputPage(t.Context(), "w", "run", "a", "", 100)
	if err != nil || len(inputs) != 1 || inputs[0].InputID != "a-input" {
		t.Fatal(inputs, err)
	}
	for _, cursor := range []string{"-1", "+1", "01", "no-sequence", "9223372036854775808"} {
		if _, _, err := s.TraceEventPage(t.Context(), "w", "run", "", cursor, "100", 10); err == nil {
			t.Fatal("invalid timeline cursor accepted", cursor)
		}
	}
	plan, err := s.DB.Query("EXPLAIN QUERY PLAN "+runTraceEventsSQL, "w", "run", "a", 0, 100, 11)
	if err != nil {
		t.Fatal(err)
	}
	defer plan.Close()
	details := ""
	for plan.Next() {
		var id, parent, unused int
		var detail string
		if err := plan.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		details += detail + "\n"
	}
	for _, required := range []string{"SEARCH docs USING INDEX docs_trace_attempt", "SEARCH docs USING INDEX docs_trace_hold", "SEARCH i USING INDEX docs_input_trace", "SEARCH b USING INDEX docs_trace_binding", "SEARCH p USING INDEX docs_endpoint_run", "SEARCH p USING INDEX docs_trace_route", "SEARCH r USING INDEX docs_trace_recording", "SEARCH i USING INDEX network_binding_page", "SEARCH e USING INDEX events_trace_subject", "SEARCH e USING INDEX events_trace_debug"} {
		if !strings.Contains(details, required) {
			t.Fatal("run trace lost its scoped index seek", required, details)
		}
	}
	if strings.Contains(details, "SCAN e") || strings.Contains(details, "SCAN docs") || strings.Contains(details, "SCAN i USING INDEX network_") {
		t.Fatal("run trace scanned unrelated history", details)
	}
	if err := plan.Err(); err != nil {
		t.Fatal(err)
	}
	// A watermark ahead of this read snapshot cannot become a valid page.
	high, _ := s.Seq(t.Context())
	sequence, _ := strconv.ParseInt(high, 10, 64)
	if _, _, err := s.TraceEventPage(t.Context(), "w", "run", "", fmt.Sprint(sequence+1), high, 10); err == nil {
		t.Fatal("future cursor accepted")
	}
}

func TestRunTraceBindingAdmissionDoesNotWaitForCurrentAttemptBinding(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	traceFixture(t, s)
	var attempt contracts.Attempt
	if _, err := s.Get(t.Context(), "attempt", "a", &attempt); err != nil {
		t.Fatal(err)
	}
	attempt.BindingID = ""
	if err := s.Put(t.Context(), "attempt", attempt.AttemptID, "w", attempt); err != nil {
		t.Fatal(err)
	}
	if err := s.Append(t.Context(), "w", "network.activation_planned", "b", nil); err != nil {
		t.Fatal(err)
	}
	before, high, _ := traceRead(t, s, "w", "run", "a", "", 100)
	if len(before) != 2 || before[1].Kind != "network.activation_planned" || before[1].SubjectID != "b" {
		t.Fatal("committed binding admission was hidden behind a later attempt update", before)
	}
	attempt.BindingID = "b"
	if err := s.Put(t.Context(), "attempt", attempt.AttemptID, "w", attempt); err != nil {
		t.Fatal(err)
	}
	after, _, err := s.TraceEventPage(t.Context(), "w", "run", "a", "", high, 100)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("later current binding changed already-visible history", before, after, err)
	}
}

func TestRunTraceHistoryAndCurrentFactsShareTheCallerSQLiteSnapshot(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	traceFixture(t, s)
	if err := s.Append(t.Context(), "w", "input.dispatching", "a-input", map[string]any{"original": "dispatch"}); err != nil {
		t.Fatal(err)
	}
	write, done := make(chan struct{}), make(chan error, 1)
	go func() {
		<-write
		var input contracts.NativeInput
		if _, err := s.Get(t.Context(), "input", "a-input", &input); err != nil {
			done <- err
			return
		}
		input.Settlement = "settled_ok"
		done <- s.Batch(t.Context(), []Doc{{Kind: "input", ID: input.InputID, Workspace: "w", Value: input}}, "input.settled", input.InputID, nil)
	}()
	_, high, err := s.Snapshot(t.Context(), func(ctx context.Context) (any, error) {
		sequence, err := s.Seq(ctx)
		if err != nil {
			return nil, err
		}
		close(write)
		if err := <-done; err != nil {
			return nil, err
		}
		events, _, err := s.TraceEventPage(ctx, "w", "run", "a", "", sequence, 100)
		if err != nil {
			return nil, err
		}
		inputs, _, err := s.TraceInputPage(ctx, "w", "run", "a", "", 100)
		if err != nil {
			return nil, err
		}
		if len(events) != 1 || events[0].Kind != "input.dispatching" || len(inputs) != 1 || inputs[0].Settlement != "running" {
			t.Fatal("trace mixed historical/current facts from different snapshots", events, inputs)
		}
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	late, _, _ := traceRead(t, s, "w", "run", "a", high, 100)
	if len(late) != 1 || late[0].Kind != "input.settled" {
		t.Fatal("late committed event was lost after the prior watermark", late)
	}
}
