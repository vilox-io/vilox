package api

import (
	"encoding/json"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func TestRunTraceUsesExplicitOwnershipAndProducerEvidence(t *testing.T) {
	s, token := testAPI(t)
	for _, workspace := range []string{"w", "other"} {
		if err := s.Store.Put(t.Context(), "workspace", workspace, workspace, contracts.Workspace{WorkspaceID: workspace}); err != nil {
			t.Fatal(err)
		}
	}
	for _, run := range []contracts.Run{{RunID: "run", WorkspaceID: "w", AttemptIDs: []string{"a", "b"}}, {RunID: "other-run", WorkspaceID: "w", AttemptIDs: []string{"c"}}} {
		if err := s.Store.Put(t.Context(), "run", run.RunID, "w", run); err != nil {
			t.Fatal(err)
		}
	}
	for _, a := range []contracts.Attempt{{AttemptID: "a", RunID: "run", DeviceID: "d"}, {AttemptID: "b", RunID: "run", DeviceID: "d2"}, {AttemptID: "c", RunID: "other-run", DeviceID: "d"}} {
		if err := s.Store.Put(t.Context(), "attempt", a.AttemptID, "w", a); err != nil {
			t.Fatal(err)
		}
	}
	for _, input := range []contracts.NativeInput{{InputID: "one", OwnerID: "run", AttemptID: "a", DeviceID: "d"}, {InputID: "two", OwnerID: "run", AttemptID: "b", DeviceID: "d2"}, {InputID: "foreign", OwnerID: "other-run", AttemptID: "c", DeviceID: "d"}} {
		if err := s.Store.Put(t.Context(), "input", input.InputID, "w", input); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Store.DB.Exec("UPDATE docs SET created='2026-10-31T00:00:00Z' WHERE kind='input'"); err != nil {
		t.Fatal(err)
	}
	linked, err := s.Evidence.Put(t.Context(), "w", "screenshot", []byte("linked fixture"))
	if err != nil {
		t.Fatal(err)
	}
	linked.AfterInput = "one"
	if err := s.Store.Put(t.Context(), "evidence", linked.EvidenceID, "w", linked); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Evidence.Put(t.Context(), "w", "screenshot", []byte("same-time unrelated fixture")); err != nil {
		t.Fatal(err)
	}
	read := func(params map[string]any) contracts.RunTracePage {
		t.Helper()
		status, response := request(t, s, token, "run.trace", "w", "", params)
		if status != 200 || response.Error.Code != "" {
			t.Fatal(status, response.Error)
		}
		raw, _ := json.Marshal(response.Result)
		var page contracts.RunTracePage
		if err := json.Unmarshal(raw, &page); err != nil {
			t.Fatal(err)
		}
		if response.AsOf != page.AsOf || page.Events == nil {
			t.Fatal("trace envelope lost its original snapshot watermark", response.AsOf, page)
		}
		return page
	}
	first := read(map[string]any{"runId": "run", "limit": 1})
	if len(first.Entries) != 1 || first.Entries[0].Input.InputID != "one" || len(first.Entries[0].Evidence) != 1 || first.Entries[0].Evidence[0].EvidenceID != linked.EvidenceID || first.InputNext != "one" || first.AsOf == "" || len(first.Events) != 1 || first.Next == "" || first.Next == first.InputNext {
		t.Fatal(first)
	}
	second := read(map[string]any{"runId": "run", "inputAfter": first.InputNext, "after": first.Next})
	if len(second.Entries) != 1 || second.Entries[0].Input.InputID != "two" || len(second.Entries[0].Evidence) != 0 || second.InputNext != "" || len(second.Events) == 0 || second.Events[0].Seq == first.Events[0].Seq {
		t.Fatal(second)
	}
	filtered := read(map[string]any{"runId": "run", "attemptId": "a"})
	if len(filtered.Entries) != 1 || filtered.Entries[0].Input.InputID != "one" {
		t.Fatal(filtered)
	}
	for _, params := range []map[string]any{{"runId": "run", "inputAfter": "foreign"}, {"runId": "run", "attemptId": "c"}, {"runId": "run", "attemptId": "a", "inputAfter": "two"}, {"runId": "run", "after": "one"}} {
		_, response := request(t, s, token, "run.trace", "w", "", params)
		if response.Error.Code == "" {
			t.Fatal("scope crossing accepted", params, response)
		}
	}
	_, response := request(t, s, token, "run.trace", "other", "", map[string]any{"runId": "run"})
	if response.Error.Code == "" {
		t.Fatal("foreign workspace accepted")
	}
	// Reading trace never publishes an input or changes its settlement.
	var original contracts.NativeInput
	if _, err := s.Store.Get(t.Context(), "input", "one", &original); err != nil || original.Settlement != "" {
		t.Fatal(original, err)
	}
	// A write after the page's read transaction must not move the envelope's
	// watermark beyond the snapshot used for its events and current facts.
	if err := s.Store.Append(t.Context(), "w", "run.updated", "run", nil); err != nil {
		t.Fatal(err)
	}
	if response := s.response(first, nil); response.AsOf != first.AsOf {
		t.Fatal("later write changed the published page watermark", first.AsOf, response.AsOf)
	}
}
