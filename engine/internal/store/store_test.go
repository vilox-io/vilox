package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestIdempotencyExpiryAndPending(t *testing.T) {
	ctx := context.Background()
	s, e := Open(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	id := fmt.Sprintf("%d:%s", time.Now().UnixMilli(), strings.Repeat("a", 20))
	_, fresh, e := s.BeginRequest(ctx, "p", "w", "run.start", id, "hash1")
	if e != nil || !fresh {
		t.Fatal(e, fresh)
	}
	if _, _, e = s.BeginRequest(ctx, "p", "w", "run.start", id, "hash1"); e == nil || e.Error() != "REQUEST_PENDING_RECONCILIATION" {
		t.Fatal(e)
	}
	if _, _, e = s.BeginRequest(ctx, "p", "w", "run.start", id, "hash2"); e == nil || e.Error() != "IDEMPOTENCY_CONFLICT" {
		t.Fatal(e)
	}
	if e = s.FinishRequest(ctx, "p", "w", "run.start", id, map[string]any{"runId": "one"}); e != nil {
		t.Fatal(e)
	}
	b, fresh, e := s.BeginRequest(ctx, "p", "w", "run.start", id, "hash1")
	if e != nil || fresh || !json.Valid(b) {
		t.Fatal(e, fresh, string(b))
	}
	old := fmt.Sprintf("%d:%s", time.Now().Add(-25*time.Hour).UnixMilli(), strings.Repeat("a", 20))
	if _, _, e = s.BeginRequest(ctx, "p", "w", "run.start", old, "hash"); e == nil || e.Error() != "REQUEST_EXPIRED" {
		t.Fatal(e)
	}
	future := fmt.Sprintf("%d:%s", time.Now().Add(time.Hour).UnixMilli(), strings.Repeat("a", 20))
	if _, _, e = s.BeginRequest(ctx, "p", "w", "run.start", future, "hash"); e == nil || e.Error() != "REQUEST_IN_FUTURE" {
		t.Fatal(e)
	}
}
func TestDurableEventsCASAndRestart(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	s, e := Open(root)
	if e != nil {
		t.Fatal(e)
	}
	if e = s.Put(ctx, "sample", "id", "w", map[string]any{"state": "planned"}); e != nil {
		t.Fatal(e)
	}
	var v map[string]any
	rev, e := s.Get(ctx, "sample", "id", &v)
	if e != nil {
		t.Fatal(e)
	}
	bad := rev + 1
	if e = s.Batch(ctx, []Doc{{Kind: "sample", ID: "id", Workspace: "w", Value: map[string]any{"state": "dispatching"}, Expected: &bad}}, "bad", "id", nil); e != ErrConflict {
		t.Fatal(e)
	}
	seq, _ := s.Seq(ctx)
	if seq != "1" {
		t.Fatal(seq)
	}
	s.Close()
	s, e = Open(root)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	if _, e = s.Get(ctx, "sample", "id", &v); e != nil || v["state"] != "planned" {
		t.Fatal(e, v)
	}
	events, e := s.Events(ctx, 0, "w", 100)
	if e != nil || len(events) != 1 || events[0].Seq != "1" {
		t.Fatal(events, e)
	}
}

func TestCreateOnlyNeverOverwritesExistingWorkspaceOwner(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	first := Doc{Kind: "definition", ID: "immutable", Workspace: "one", Value: map[string]any{"owner": "one"}, CreateOnly: true}
	if err = s.Batch(ctx, []Doc{first}, "created", "immutable", nil); err != nil {
		t.Fatal(err)
	}
	second := first
	second.Workspace = "two"
	second.Value = map[string]any{"owner": "two"}
	if err = s.Batch(ctx, []Doc{second}, "overwritten", "immutable", nil); err != ErrConflict {
		t.Fatal(err)
	}
	var stored map[string]any
	if _, err = s.Get(ctx, "definition", "immutable", &stored); err != nil || stored["owner"] != "one" {
		t.Fatal(stored, err)
	}
	if seq, err := s.Seq(ctx); err != nil || seq != "1" {
		t.Fatal("rejected creation published an event", seq, err)
	}
}
