package store

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestOwnedDocumentsPreserveScopeOrderAndAtomicChanges(t *testing.T) {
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
	for _, kind := range []string{"input", "closure", "goal"} {
		t.Run(kind, func(t *testing.T) {
			docs := []Doc{}
			for _, row := range []struct{ id, workspace, owner string }{
				{"z", "w", "current"}, {"a", "other-workspace", "current"}, {"b", "w", "unrelated"}, {"c", "w", "current"},
			} {
				docs = append(docs, Doc{Kind: kind, ID: row.id, Workspace: row.workspace, Value: map[string]any{"ownerId": row.owner, "id": row.id}})
			}
			if err := s.Batch(ctx, docs, "test.seed", kind, nil); err != nil {
				t.Fatal(err)
			}
			check := func(workspace string) {
				t.Helper()
				all, err := s.List(ctx, kind, workspace)
				if err != nil {
					t.Fatal(err)
				}
				want := []json.RawMessage{}
				for _, raw := range all {
					var value map[string]any
					if err := json.Unmarshal(raw, &value); err != nil {
						t.Fatal(err)
					}
					if value["ownerId"] == "current" {
						want = append(want, raw)
					}
				}
				actual, err := s.ListOwned(ctx, kind, workspace, "current")
				if err != nil || !reflect.DeepEqual(actual, want) {
					t.Fatal("owned read differs from authoritative ordered documents", actual, want, err)
				}
			}
			check("")
			check("w")
			if err := s.Put(ctx, kind, "b", "w", map[string]any{"ownerId": "current", "id": "b"}); err != nil {
				t.Fatal(err)
			}
			if err := s.Put(ctx, kind, "z", "w", map[string]any{"ownerId": "unrelated", "id": "z"}); err != nil {
				t.Fatal(err)
			}
			check("")
			var removed map[string]any
			revision, err := s.GetInWorkspace(ctx, kind, "c", "w", &removed)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Batch(ctx, []Doc{{Kind: kind, ID: "c", Workspace: "w", Delete: true, Expected: &revision}}, "test.deleted", kind, nil); err != nil {
				t.Fatal(err)
			}
			check("w")
			for _, owner := range []string{"missing", "x' OR 1=1 --"} {
				rows, err := s.ListOwned(ctx, kind, "", owner)
				if err != nil || len(rows) != 0 {
					t.Fatal("owner value escaped its scope", rows, err)
				}
			}
			rows, err := s.readDB.QueryContext(ctx, "EXPLAIN QUERY PLAN SELECT body FROM docs WHERE kind='"+kind+"' AND json_extract(body,'$.ownerId')=? ORDER BY created,id", "current")
			if err != nil {
				t.Fatal(err)
			}
			plan := ""
			for rows.Next() {
				var id, parent, unused int
				var detail string
				if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
					t.Fatal(err)
				}
				plan += detail
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			rows.Close()
			if !strings.Contains(plan, "SEARCH docs USING INDEX docs_"+kind+"_owner") || strings.Contains(plan, "TEMP B-TREE") {
				t.Fatal("owned read scans or sorts unrelated history", plan)
			}
		})
	}
	if _, err := s.ListOwned(ctx, "input' OR 1=1 --", "", "current"); err == nil {
		t.Fatal("unsupported document discriminator accepted")
	}
	before, err := s.Seq(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(root)
	if err != nil {
		t.Fatal(err)
	}
	after, err := s.Seq(ctx)
	if err != nil || before != after {
		t.Fatal("opening indexes changed authoritative events", before, after, err)
	}
}

func TestOwnedDocumentsUseTheCallerReadSnapshot(t *testing.T) {
	ctx := context.Background()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Put(ctx, "input", "one", "w", map[string]any{"ownerId": "current"}); err != nil {
		t.Fatal(err)
	}
	_, _, err = s.Snapshot(ctx, func(snapshot context.Context) (any, error) {
		before, err := s.ListOwned(snapshot, "input", "w", "current")
		if err != nil || len(before) != 1 {
			t.Fatal(before, err)
		}
		written := make(chan error, 1)
		go func() { written <- s.Put(ctx, "input", "two", "w", map[string]any{"ownerId": "current"}) }()
		if err := <-written; err != nil {
			t.Fatal(err)
		}
		after, err := s.ListOwned(snapshot, "input", "w", "current")
		if err != nil || !reflect.DeepEqual(before, after) {
			t.Fatal("owned read escaped its snapshot", before, after, err)
		}
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	current, err := s.ListOwned(ctx, "input", "w", "current")
	if err != nil || len(current) != 2 {
		t.Fatal("new read did not observe committed owner", current, err)
	}
}

func TestOwnedDocumentSetsExcludeHistoryAndPreserveGlobalOrder(t *testing.T) {
	ctx := context.Background()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, kind := range []string{"input", "closure", "goal"} {
		t.Run(kind, func(t *testing.T) {
			docs := []Doc{}
			for i := 0; i < 2048; i++ {
				id := fmt.Sprintf("history-%04d", i)
				docs = append(docs, Doc{Kind: kind, ID: id, Workspace: "w", Value: map[string]any{"ownerId": "unrelated-history", "id": id, "padding": strings.Repeat("x", 1024)}})
			}
			for _, row := range []struct{ id, workspace, owner string }{
				{"z-first", "w", "attempt"}, {"y-second", "w", "run"}, {"x-third", "w", "attempt"},
				{"other-workspace", "other", "run"}, {"a-fourth", "w", "run"},
			} {
				docs = append(docs, Doc{Kind: kind, ID: row.id, Workspace: row.workspace, Value: map[string]any{"ownerId": row.owner, "id": row.id}})
			}
			if err := s.Batch(ctx, docs, "fixture.seed", kind, nil); err != nil {
				t.Fatal(err)
			}
			all, err := s.List(ctx, kind, "w")
			if err != nil {
				t.Fatal(err)
			}
			want := []json.RawMessage{}
			for _, raw := range all {
				var value map[string]any
				if err := json.Unmarshal(raw, &value); err != nil {
					t.Fatal(err)
				}
				if value["ownerId"] == "attempt" || value["ownerId"] == "run" {
					want = append(want, raw)
				}
			}
			for _, owners := range [][]string{{"attempt", "run"}, {"run", "attempt", "run"}, {"attempt", "run", "x' OR 1=1 --"}} {
				actual, err := s.ListOwned(ctx, kind, "w", owners...)
				if err != nil || !reflect.DeepEqual(actual, want) || len(actual) != 4 {
					t.Fatal("owner set loaded unrelated payloads, duplicated rows or changed global ordering", len(actual), err)
				}
			}
			rows, err := s.readDB.QueryContext(ctx, "EXPLAIN QUERY PLAN SELECT body FROM docs INDEXED BY docs_"+kind+"_owner WHERE kind='"+kind+"' AND json_extract(body,'$.ownerId') IN (?,?) AND workspace=? ORDER BY created,id", "attempt", "run", "w")
			if err != nil {
				t.Fatal(err)
			}
			plan := ""
			for rows.Next() {
				var id, parent, unused int
				var detail string
				if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
					t.Fatal(err)
				}
				plan += detail
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			rows.Close()
			// Sorting the selected owner set is necessary for List's global order;
			// it must not turn into a scan of unrelated historical documents.
			if !strings.Contains(plan, "SEARCH docs USING INDEX docs_"+kind+"_owner") || strings.Contains(plan, "SCAN docs") {
				t.Fatal("owner set scanned unrelated history", plan)
			}
		})
	}
	for _, owners := range [][]string{nil, {""}, {"attempt", ""}} {
		if _, err := s.ListOwned(ctx, "closure", "w", owners...); err == nil || err.Error() != "OWNED_DOCUMENT_OWNER_REQUIRED" {
			t.Fatal("missing owner set did not fail closed", owners, err)
		}
	}
	if _, err := s.ListOwned(ctx, "closure' OR 1=1 --", "w", "attempt", "run"); err == nil {
		t.Fatal("owner set accepted an unsupported document kind")
	}
}

func TestOwnedDocumentSetsUseOneReadSnapshot(t *testing.T) {
	ctx := context.Background()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Put(ctx, "closure", "one", "w", map[string]any{"ownerId": "attempt"}); err != nil {
		t.Fatal(err)
	}
	_, _, err = s.Snapshot(ctx, func(snapshot context.Context) (any, error) {
		before, err := s.ListOwned(snapshot, "closure", "w", "attempt", "run")
		if err != nil || len(before) != 1 {
			t.Fatal(before, err)
		}
		if err := s.Put(ctx, "closure", "two", "w", map[string]any{"ownerId": "run"}); err != nil {
			t.Fatal(err)
		}
		after, err := s.ListOwned(snapshot, "closure", "w", "attempt", "run")
		if err != nil || !reflect.DeepEqual(before, after) {
			t.Fatal("owner set escaped the caller snapshot", before, after, err)
		}
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := s.ListOwned(ctx, "closure", "w", "attempt", "run")
	if err != nil || len(rows) != 2 {
		t.Fatal("new owner set read missed the committed document", rows, err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.ListOwned(cancelled, "closure", "w", "attempt", "run"); err == nil {
		t.Fatal("owner set ignored a cancelled read")
	}
}
