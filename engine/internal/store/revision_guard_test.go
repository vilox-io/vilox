package store

import (
	"context"
	"errors"
	"testing"
)

func TestReadOnlyGuardAtomicallyProtectsCapturedPolicyWithoutRewritingIt(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if err = s.Put(ctx, "workspace", "w", "w", map[string]any{"privacy": "original"}); err != nil {
		t.Fatal(err)
	}
	var original map[string]any
	revision, err := s.Get(ctx, "workspace", "w", &original)
	if err != nil {
		t.Fatal(err)
	}
	guard := Doc{Kind: "workspace", ID: "w", Workspace: "w", Expected: &revision, ReadOnly: true}
	if err = s.Batch(ctx, []Doc{guard, {Kind: "evidence_policy", ID: "first", Workspace: "w", Value: map[string]any{"capturedAtRevision": revision}}}, "capture.saved", "first", nil); err != nil {
		t.Fatal(err)
	}
	var unchanged map[string]any
	after, err := s.Get(ctx, "workspace", "w", &unchanged)
	if err != nil || after != revision || unchanged["privacy"] != "original" {
		t.Fatal("guard rewrote policy", after, unchanged, err)
	}
	if err = s.Put(ctx, "workspace", "w", "w", map[string]any{"privacy": "changed"}); err != nil {
		t.Fatal(err)
	}
	beforeSeq, _ := s.Seq(ctx)
	err = s.Batch(ctx, []Doc{{Kind: "evidence_policy", ID: "stale", Workspace: "w", Value: map[string]any{"capturedAtRevision": revision}}, guard}, "capture.saved", "stale", nil)
	if !errors.Is(err, ErrConflict) {
		t.Fatal("stale policy was accepted", err)
	}
	var stale map[string]any
	if _, err = s.Get(ctx, "evidence_policy", "stale", &stale); !errors.Is(err, ErrNotFound) {
		t.Fatal("stale evidence write escaped rollback", stale, err)
	}
	afterSeq, _ := s.Seq(ctx)
	if afterSeq != beforeSeq || s.DispatchError() != nil {
		t.Fatal("normal policy race emitted an event or poisoned host", beforeSeq, afterSeq, s.DispatchError())
	}
}
