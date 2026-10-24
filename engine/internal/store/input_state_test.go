package store

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func TestInputStateTracksAtomicChangesWithoutABA(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if s != nil {
			s.Close()
		}
	}()
	read := func(owner, device string) InputState {
		t.Helper()
		state, err := s.InputState(ctx, owner, device)
		if err != nil {
			t.Fatal(err)
		}
		return state
	}
	initial := read("owner", "device")
	input := contracts.NativeInput{InputID: "input", OwnerID: "owner", DeviceID: "device", Settlement: "not_sent"}
	put := func() {
		t.Helper()
		if err := s.Put(ctx, "input", input.InputID, "w", input); err != nil {
			t.Fatal(err)
		}
	}
	put()
	planned := read("owner", "device")
	if planned.Revision <= initial.Revision || planned.Pending || planned.AfterInput != "input" {
		t.Fatal("planned state", initial, planned)
	}
	input.Settlement = "unknown_maybe_dispatched"
	put()
	dispatched := read("owner", "device")
	if dispatched.Revision <= planned.Revision || !dispatched.Pending {
		t.Fatal("dispatch did not invalidate the generation", planned, dispatched)
	}
	input.Settlement = "not_sent"
	put()
	restored := read("owner", "device")
	if restored.Revision <= dispatched.Revision || restored.Pending || restored == planned {
		t.Fatal("restored content revived an older generation", planned, restored)
	}
	// The input trigger executes before the conflicting guard. A rollback must
	// restore both the generation and the canonical input, not publish either.
	missing := int64(50)
	err = s.Batch(ctx, []Doc{{Kind: "input", ID: input.InputID, Workspace: "w", Value: contracts.NativeInput{InputID: "input", OwnerID: "owner", DeviceID: "device", Settlement: "unknown_in_flight"}}, {Kind: "guard", ID: "absent", Expected: &missing, ReadOnly: true}}, "", "", nil)
	if !errors.Is(err, ErrConflict) || read("owner", "device") != restored {
		t.Fatal("rolled-back input advanced the observed generation", err, read("owner", "device"), restored)
	}
	// A scope move invalidates both sides; unrelated scopes remain untouched.
	unrelated := read("neighbor", "device")
	input.DeviceID = "replacement"
	put()
	moved := read("owner", "device")
	if moved.Revision <= restored.Revision || moved.AfterInput != "" || read("owner", "replacement").AfterInput != "input" || read("neighbor", "device") != unrelated {
		t.Fatal("scope move lost invalidation", moved)
	}
	revision, err := s.Get(ctx, "input", "input", new(contracts.NativeInput))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Batch(ctx, []Doc{{Kind: "input", ID: "input", Workspace: "w", Delete: true, Expected: &revision}}, "", "", nil); err != nil {
		t.Fatal(err)
	}
	deleted := read("owner", "replacement")
	if deleted.AfterInput != "" || deleted.Pending || deleted.Revision <= 1 {
		t.Fatal("delete lost the input generation", deleted)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := read("owner", "replacement"); got != deleted {
		t.Fatal("restart changed the input generation", got, deleted)
	}
}

func TestInputStateUsesScopedIndexes(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	rows, err := s.reader(ctx).QueryContext(ctx, "EXPLAIN QUERY PLAN "+inputStateQuery, "owner", "device")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	plan := ""
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan += detail + "\n"
	}
	if rows.Err() != nil || strings.Contains(plan, "SCAN docs") || strings.Contains(plan, "TEMP B-TREE") || !strings.Contains(plan, "SEARCH docs USING INDEX docs_input_device") || !strings.Contains(plan, "SEARCH docs USING INDEX docs_input_pending") {
		t.Fatal("input admission scans or sorts history", plan, rows.Err())
	}
}

func BenchmarkInputStateHistory(b *testing.B) {
	for _, history := range []int{100, 1000, 10000} {
		b.Run(fmt.Sprint(history), func(b *testing.B) {
			s, err := Open(b.TempDir())
			if err != nil {
				b.Fatal(err)
			}
			defer s.Close()
			ctx := context.Background()
			docs := make([]Doc, history)
			for i := range docs {
				id := fmt.Sprintf("input-%08d", i)
				docs[i] = Doc{Kind: "input", ID: id, Workspace: "w", Value: contracts.NativeInput{InputID: id, OwnerID: "owner", DeviceID: "device", Settlement: "settled_ok", Payload: map[string]any{"text": strings.Repeat("x", 1024)}}}
			}
			if err := s.Batch(ctx, docs, "seed", "benchmark", nil); err != nil {
				b.Fatal(err)
			}
			b.Run("generation", func(b *testing.B) {
				b.ReportAllocs()
				for range b.N {
					state, err := s.InputState(ctx, "owner", "device")
					if err != nil || state.Pending || state.AfterInput == "" {
						b.Fatal(state, err)
					}
				}
			})
			// Reference the replaced capture path only in the benchmark. This
			// is not linked into production and never accepts an old state hash.
			b.Run("history_snapshot_reference", func(b *testing.B) {
				b.ReportAllocs()
				for range b.N {
					rows, err := s.ListOwned(ctx, "input", "", "owner")
					if err != nil {
						b.Fatal(err)
					}
					inputs := make([]contracts.NativeInput, len(rows))
					for i, raw := range rows {
						if err := json.Unmarshal(raw, &inputs[i]); err != nil {
							b.Fatal(err)
						}
					}
					raw, err := json.Marshal(inputs)
					if err != nil {
						b.Fatal(err)
					}
					_ = sha256.Sum256(raw)
				}
			})
		})
	}
}
