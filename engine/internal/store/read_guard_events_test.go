package store

import (
	"context"
	"errors"
	"testing"
)

func TestPureReadOnlyGuardPreservesCASWithoutPublishingChange(t *testing.T) {
	ctx := context.Background()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Put(ctx, "workspace", "w", "w", map[string]any{"value": "original"}); err != nil {
		t.Fatal(err)
	}
	var original map[string]any
	revision, err := s.Get(ctx, "workspace", "w", &original)
	if err != nil {
		t.Fatal(err)
	}
	before, err := s.Seq(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wake := s.Wake()
	guard := Doc{Kind: "workspace", ID: "w", Workspace: "w", Expected: &revision, ReadOnly: true}
	if err := s.BatchEvents(ctx, []Doc{guard}, "", "", nil, []string{"w", "other"}); err != nil {
		t.Fatal(err)
	}
	after, err := s.Seq(ctx)
	if err != nil || after != before || s.Wake() != wake {
		t.Fatal("read-only validation published a change", before, after, err)
	}
	select {
	case <-wake:
		t.Fatal("read-only validation woke subscribers")
	default:
	}
	var current map[string]any
	actualRevision, err := s.Get(ctx, "workspace", "w", &current)
	if err != nil || actualRevision != revision || current["value"] != "original" {
		t.Fatal("read-only validation rewrote the document", actualRevision, current, err)
	}
	for _, invalid := range []Doc{
		{Kind: "workspace", ID: "missing", Workspace: "w", Expected: &revision, ReadOnly: true},
		{Kind: "workspace", ID: "w", Workspace: "other", Expected: &revision, ReadOnly: true},
	} {
		if err := s.Batch(ctx, []Doc{invalid}, "", "", nil); !errors.Is(err, ErrConflict) {
			t.Fatal("read-only validation ignored identity conflict", err)
		}
	}
	if err := s.Batch(ctx, []Doc{guard}, "", "", make(chan int)); err == nil {
		t.Fatal("read-only validation swallowed invalid event data")
	}
	if err := s.Put(ctx, "workspace", "w", "w", map[string]any{"value": "changed"}); err != nil {
		t.Fatal(err)
	}
	changedSeq, err := s.Seq(ctx)
	if err != nil {
		t.Fatal(err)
	}
	changedWake := s.Wake()
	if err := s.Batch(ctx, []Doc{guard}, "", "", nil); !errors.Is(err, ErrConflict) {
		t.Fatal("stale revision passed the silent guard", err)
	}
	if seq, err := s.Seq(ctx); err != nil || seq != changedSeq || s.Wake() != changedWake {
		t.Fatal("failed guard published a change", seq, changedSeq, err)
	}
}

func TestRealWritesAndExplicitEventsStillPublishAndWake(t *testing.T) {
	ctx := context.Background()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Put(ctx, "workspace", "w", "w", map[string]any{"value": "original"}); err != nil {
		t.Fatal(err)
	}
	var current map[string]any
	revision, err := s.Get(ctx, "workspace", "w", &current)
	if err != nil {
		t.Fatal(err)
	}
	guard := Doc{Kind: "workspace", ID: "w", Workspace: "w", Expected: &revision, ReadOnly: true}
	for _, scenario := range []struct {
		name  string
		docs  []Doc
		event string
	}{
		{"explicit_event", []Doc{guard}, "policy.checked"},
		{"real_write_empty_kind", []Doc{guard, {Kind: "sample", ID: "one", Workspace: "w", Value: map[string]any{"value": true}}}, ""},
		{"explicit_no_docs", nil, "audit.checked"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			before, err := s.Seq(ctx)
			if err != nil {
				t.Fatal(err)
			}
			wake := s.Wake()
			if err := s.Batch(ctx, scenario.docs, scenario.event, "one", nil); err != nil {
				t.Fatal(err)
			}
			after, err := s.Seq(ctx)
			if err != nil || after == before || s.Wake() == wake {
				t.Fatal("real change did not publish", before, after, err)
			}
			select {
			case <-wake:
			default:
				t.Fatal("real change did not wake subscribers")
			}
		})
	}
}
