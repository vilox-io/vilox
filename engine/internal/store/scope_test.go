package store

import (
	"context"
	"errors"
	"testing"
)

func TestDocumentScopeCannotMoveByUpsertOrExpectedRevision(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	for _, original := range []string{"", "project-a"} {
		id := "immutable-scope-" + original
		if err := s.Put(ctx, "fact", id, original, map[string]any{"value": "owner"}); err != nil {
			t.Fatal(err)
		}
		var existing map[string]any
		revision, err := s.Get(ctx, "fact", id, &existing)
		if err != nil {
			t.Fatal(err)
		}
		for _, expected := range []*int64{nil, &revision} {
			for _, readOnly := range []bool{false, true} {
				if readOnly && expected == nil {
					continue
				}
				var value any = map[string]any{"value": "foreign"}
				if readOnly {
					value = nil
				}
				doc := Doc{Kind: "fact", ID: id, Workspace: "project-b", Value: value, Expected: expected, ReadOnly: readOnly}
				if err := s.Batch(ctx, []Doc{doc}, "must-not-notify", id, nil); !errors.Is(err, ErrConflict) {
					t.Fatal("cross-scope collision did not conflict", original, expected, readOnly, err)
				}
				var after map[string]any
				current, err := s.GetInWorkspace(ctx, "fact", id, original, &after)
				if err != nil || current != revision || after["value"] != "owner" || s.DispatchError() != nil {
					t.Fatal("scope collision mutated the owner or poisoned writes", current, after, err, s.DispatchError())
				}
			}
		}
		if err := s.Put(ctx, "fact", id, original, map[string]any{"value": "same-owner"}); err != nil {
			t.Fatal("same-scope update was rejected", err)
		}
	}
}

func TestEvidenceGroupScopeCollisionRollsBackOnlyItsOwnStage(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if err := s.Put(ctx, "flow", "collision", "project-a", map[string]any{"value": "owner"}); err != nil {
		t.Fatal(err)
	}
	groups := []EvidenceCommit{
		{Docs: []Doc{{Kind: "flow", ID: "collision", Workspace: "project-b", Value: map[string]any{"value": "foreign"}}}, Events: []EventData{{Workspace: "project-b", Kind: "must-not-notify"}}, Guard: EvidenceGuard{Workspace: "project-b"}},
		{Docs: []Doc{{Kind: "flow", ID: "neighbor", Workspace: "project-b", Value: map[string]any{"value": "committed"}}}, Events: []EventData{{Workspace: "project-b", Kind: "neighbor-committed"}}, Guard: EvidenceGuard{Workspace: "project-b"}},
	}
	s.evidence.Gate.Lock()
	results, err := s.CommitEvidenceGroups(ctx, groups)
	s.evidence.Gate.Unlock()
	if err != nil || len(results) != 2 || !errors.Is(results[0].Err, ErrConflict) || results[1].Err != nil || s.DispatchError() != nil {
		t.Fatal(results, err, s.DispatchError())
	}
	var owner, neighbor map[string]any
	if _, err := s.GetInWorkspace(ctx, "flow", "collision", "project-a", &owner); err != nil || owner["value"] != "owner" {
		t.Fatal(owner, err)
	}
	if _, err := s.GetInWorkspace(ctx, "flow", "neighbor", "project-b", &neighbor); err != nil || neighbor["value"] != "committed" {
		t.Fatal(neighbor, err)
	}
	events, err := s.Events(ctx, 0, "project-b", 10)
	if err != nil || len(events) != 1 || events[0].Kind != "neighbor-committed" {
		t.Fatal(events, err)
	}
}
