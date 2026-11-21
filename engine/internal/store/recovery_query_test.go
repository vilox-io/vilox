package store

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync/atomic"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"modernc.org/sqlite"
)

func TestWorkerRecoveryQueryRetainsExactScopeRevisionAndUnprovenClosures(t *testing.T) {
	ctx := context.Background()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	want := map[string]string{}
	for _, row := range []struct{ id, scope, status, proof, kind string }{
		{"attempt-worker", "w", "pending", "", "worker_context"},
		{"author-worker", "", "unresolved", "", "worker_process"},
		{"closed-without-proof", "other", "closed", "", "worker_process"},
		{"superseded-without-proof", "w", "superseded", "", "worker_process"},
		{"closed", "w", "closed", "actual-exit", "worker_process"},
		{"superseded", "w", "superseded", "actual-exit", "worker_process"},
		{"closed-context", "w", "closed", "actual-isolate-exit", "worker_context"},
		{"unproven-context", "w", "closed", "", "worker_context"},
		{"remote", "w", "pending", "", "backend_effect"},
	} {
		closure := contracts.ResourceClosure{ResourceID: row.id, OwnerID: row.id, Kind: row.kind, Status: row.status, ProofRef: row.proof}
		if err := s.Put(ctx, "closure", row.id, row.scope, closure); err != nil {
			t.Fatal(err)
		}
		if (row.kind == "worker_process" || row.kind == "worker_context") && row.proof == "" {
			want[row.id] = row.scope
		}
	}
	sources, err := s.WorkerSourcesForRecovery(ctx)
	if err != nil || len(sources) != len(want) {
		t.Fatal("worker recovery omitted an unproven source or included sealed/remote history", sources, err)
	}
	for _, source := range sources {
		expected, ok := want[source.Closure.ResourceID]
		if !ok || source.Workspace != expected || source.Revision != 1 {
			t.Fatal("worker recovery changed original scope or revision", source)
		}
		var closure contracts.ResourceClosure
		if revision, err := s.GetInWorkspace(ctx, "closure", source.Closure.ResourceID, expected, &closure); err != nil || revision != source.Revision || !reflect.DeepEqual(closure, source.Closure) {
			t.Fatal("worker recovery projected a different resource", source, err)
		}
	}
}

func TestWorkerRecoveryUsesOnlyUnprovenIndexAndTracksOriginalUpdates(t *testing.T) {
	ctx := context.Background()
	for _, history := range []int{0, 100, 3000} {
		t.Run(fmt.Sprint(history), func(t *testing.T) {
			s, err := Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			docs := []Doc{}
			for i := range history {
				id := fmt.Sprintf("retired-%06d", i)
				kind, status := "worker_process", "closed"
				if i%2 != 0 {
					kind, status = "worker_context", "superseded"
				}
				docs = append(docs, Doc{Kind: "closure", ID: id, Workspace: "history", Value: contracts.ResourceClosure{ResourceID: id, Kind: kind, Status: status, ProofRef: "original-exit-proof"}})
			}
			for _, status := range []string{"closed", "superseded", "unresolved"} {
				docs = append(docs, Doc{Kind: "closure", ID: status, Workspace: status, Value: contracts.ResourceClosure{ResourceID: status, Kind: "worker_context", Status: status}})
			}
			if err := s.Batch(ctx, docs, "fixture", "workers", nil); err != nil {
				t.Fatal(err)
			}
			var indexed int
			if err := s.DB.QueryRowContext(ctx, "SELECT count(*) FROM docs INDEXED BY docs_recovery_worker WHERE "+workerRecoveryPredicate).Scan(&indexed); err != nil || indexed != 3 {
				t.Fatal("retired history entered recovery index or unproven source was omitted", indexed, err)
			}
			plan, err := s.reader(ctx).QueryContext(ctx, "EXPLAIN QUERY PLAN "+workerSourcesForRecoverySQL)
			if err != nil {
				t.Fatal(err)
			}
			var details strings.Builder
			for plan.Next() {
				var id, parent, unused int
				var detail string
				if err := plan.Scan(&id, &parent, &unused, &detail); err != nil {
					t.Fatal(err)
				}
				details.WriteString(detail + "\n")
			}
			if err := plan.Err(); err != nil {
				t.Fatal(err)
			}
			plan.Close()
			if !strings.Contains(details.String(), "docs_recovery_worker") || strings.Contains(details.String(), "TEMP B-TREE") {
				t.Fatal("worker recovery scans/sorts retired history", details.String())
			}
			before, err := s.WorkerSourcesForRecovery(ctx)
			if err != nil || len(before) != 3 {
				t.Fatal(before, err)
			}
			// A canonical update must immediately remove only the proven source.
			var original contracts.ResourceClosure
			revision, err := s.GetInWorkspace(ctx, "closure", "closed", "closed", &original)
			if err != nil {
				t.Fatal(err)
			}
			original.ProofRef = "confirmed-original-group-exit"
			if err := s.Batch(ctx, []Doc{{Kind: "closure", ID: "closed", Workspace: "closed", Value: original, Expected: &revision}}, "fixture.retired", "closed", nil); err != nil {
				t.Fatal(err)
			}
			after, err := s.WorkerSourcesForRecovery(ctx)
			if err != nil || len(after) != 2 {
				t.Fatal(after, err)
			}
			for _, source := range after {
				if source.Workspace != source.Closure.ResourceID || source.Revision != 1 || source.Closure.ProofRef != "" {
					t.Fatal("original source scope/revision changed", source)
				}
			}
		})
	}
}

func TestRecoveryQueriesRetainSealedOwnersAndMissingReports(t *testing.T) {
	ctx := context.Background()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	docs := []Doc{}
	for _, id := range []string{"active", "missing-report", "run-resource", "attempt-resource", "credential", "hold", "superseded-unproven", "finished", "superseded-proven", "foreign"} {
		run := contracts.Run{RunID: id, WorkspaceID: "w", SealedAt: "sealed", AttemptIDs: []string{id + "-attempt"}}
		if id == "active" {
			run.SealedAt = ""
		}
		docs = append(docs, Doc{Kind: "run", ID: id, Workspace: "w", Value: run}, Doc{Kind: "attempt", ID: id + "-attempt", Workspace: "w", Value: contracts.Attempt{AttemptID: id + "-attempt", RunID: id}})
		if id != "missing-report" {
			docs = append(docs, Doc{Kind: "report", ID: id, Workspace: "w", Value: map[string]string{"runId": id}})
		}
	}
	for _, row := range []struct{ id, owner, scope, status, proof, workspace string }{
		{"run-resource", "run-resource", "run", "unresolved", "", "w"},
		{"attempt-resource", "attempt-resource-attempt", "attempt", "pending", "", "w"},
		{"superseded-unproven", "superseded-unproven", "run", "superseded", "", "w"},
		{"superseded-proven", "superseded-proven", "run", "superseded", "proof", "w"},
		{"finished", "finished", "run", "closed", "proof", "w"},
		{"foreign", "foreign", "run", "unresolved", "", "other"},
	} {
		// Noncritical remote obligations must not disappear from recovery scope.
		resource := contracts.ResourceClosure{ResourceID: row.id, Kind: "backend_effect", OwnerScope: row.scope, OwnerID: row.owner, Status: row.status, ProofRef: row.proof}
		docs = append(docs, Doc{Kind: "closure", ID: row.id, Workspace: row.workspace, Value: resource})
	}
	docs = append(docs,
		Doc{Kind: "principal", ID: "worker", Workspace: "w", Value: map[string]any{"id": "worker", "attemptId": "credential-attempt", "revoked": false}},
		Doc{Kind: "principal", ID: "revoked", Workspace: "w", Value: map[string]any{"id": "revoked", "attemptId": "finished-attempt", "revoked": true}},
		Doc{Kind: "hold", ID: "hold", Workspace: "w", Value: contracts.Hold{HoldID: "hold", OwnerKind: "run", OwnerID: "hold", State: "needs_attention"}},
	)
	if err := s.Batch(ctx, docs, "fixture", "recovery", nil); err != nil {
		t.Fatal(err)
	}
	rows, err := s.RunsForRecovery(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for _, row := range rows {
		var run contracts.Run
		if err := json.Unmarshal(row.Body, &run); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, run.RunID)
	}
	sort.Strings(ids)
	want := []string{"active", "attempt-resource", "credential", "hold", "missing-report", "run-resource", "superseded-unproven"}
	if !reflect.DeepEqual(ids, want) {
		t.Fatal("recovery excluded an unresolved owner or crossed workspace scope", ids, want)
	}
	resources, err := s.PendingRecoveryClosures(ctx, "w", "run-resource", "attempt-resource-attempt", "superseded-unproven", "superseded-proven", "finished", "foreign")
	if err != nil || len(resources) != 3 {
		t.Fatal("pending-resource selection changed closure semantics", len(resources), err)
	}
	var before, after int
	if err := s.DB.QueryRowContext(ctx, "PRAGMA schema_version").Scan(&before); err != nil {
		t.Fatal(err)
	}
	if err := s.installRecoveryIndexes(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.QueryRowContext(ctx, "PRAGMA schema_version").Scan(&after); err != nil || before != after {
		t.Fatal("unchanged startup rebuilt the recovery indexes", before, after, err)
	}
}

func TestRecoveryQueriesAreExhaustiveAndUseTheCallerSnapshot(t *testing.T) {
	ctx := context.Background()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	docs := []Doc{}
	for i := range 1005 {
		id := fmt.Sprintf("run-%04d", i)
		docs = append(docs,
			Doc{Kind: "run", ID: id, Workspace: "w", Value: contracts.Run{RunID: id, WorkspaceID: "w", SealedAt: "sealed"}},
			Doc{Kind: "report", ID: id, Workspace: "w", Value: map[string]string{"runId": id}},
			Doc{Kind: "closure", ID: id, Workspace: "w", Value: contracts.ResourceClosure{ResourceID: id, OwnerID: id, OwnerScope: "run", Critical: true, Status: "unresolved"}},
		)
	}
	if err := s.Batch(ctx, docs, "fixture", "many-pending", nil); err != nil {
		t.Fatal(err)
	}
	rows, err := s.RunsForRecovery(ctx)
	if err != nil || len(rows) != 1005 {
		t.Fatal("UI inventory limit leaked into exhaustive startup recovery", len(rows), err)
	}
	_, _, err = s.Snapshot(ctx, func(snapshot context.Context) (any, error) {
		before, err := s.PendingRecoveryClosures(snapshot, "w", "run-0000")
		if err != nil || len(before) != 1 {
			t.Fatal(before, err)
		}
		closed := contracts.ResourceClosure{ResourceID: "run-0000", OwnerID: "run-0000", OwnerScope: "run", Critical: true, Status: "closed", ProofRef: "exact-closure"}
		if err := s.Put(ctx, "closure", closed.ResourceID, "w", closed); err != nil {
			return nil, err
		}
		after, err := s.PendingRecoveryClosures(snapshot, "w", "run-0000")
		if err != nil || !reflect.DeepEqual(before, after) {
			t.Fatal("query escaped the caller's SQLite snapshot", before, after, err)
		}
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if rows, err := s.RunsForRecovery(ctx); err != nil || len(rows) != 1004 {
		t.Fatal("a completed resource remained selected", len(rows), err)
	}
}

var recoveryCounterID atomic.Uint64

func TestRecoveryQueryBodyReadsDoNotGrowWithClosedHistory(t *testing.T) {
	// Count actual result-body evaluation in SQLite, not a mock Store call.
	// Key/index traversal is checked separately in the query plans below.
	var reads atomic.Int64
	function := fmt.Sprintf("vilox_recovery_read_%d", recoveryCounterID.Add(1))
	if err := sqlite.RegisterScalarFunction(function, 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		reads.Add(1)
		return args[0], nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, history := range []int{0, 100, 3000} {
		t.Run(fmt.Sprint(history), func(t *testing.T) {
			ctx := context.Background()
			s, err := Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			docs := []Doc{}
			for i := -1; i < history; i++ {
				id := fmt.Sprintf("run-%06d", i)
				status, revoked := "closed", true
				if i == -1 {
					status, revoked = "unresolved", false
				}
				docs = append(docs,
					Doc{Kind: "run", ID: id, Workspace: "w", Value: contracts.Run{RunID: id, WorkspaceID: "w", SealedAt: "sealed", AttemptIDs: []string{id}}},
					Doc{Kind: "report", ID: id, Workspace: "w", Value: map[string]string{"runId": id}},
					Doc{Kind: "attempt", ID: id, Workspace: "w", Value: contracts.Attempt{AttemptID: id, RunID: id}},
					Doc{Kind: "closure", ID: id, Workspace: "w", Value: contracts.ResourceClosure{ResourceID: id, OwnerID: id, OwnerScope: "attempt", Status: status}},
					Doc{Kind: "principal", ID: id, Workspace: "w", Value: map[string]any{"id": id, "attemptId": id, "revoked": revoked}},
				)
			}
			if err := s.Batch(ctx, docs, "fixture", "history", nil); err != nil {
				t.Fatal(err)
			}
			for _, query := range []struct {
				name, sql, projection, index string
				args                         []any
			}{
				{"runs", runsForRecoverySQL, "r.body", "docs_recovery_closure", nil},
				{"resources", pendingRecoveryClosuresSQL, "body", "docs_recovery_closure", []any{"w", `["run--00001"]`}},
				{"principals", attemptPrincipalsSQL, "body", "docs_recovery_principal", []any{"w", `["run--00001"]`}},
			} {
				reads.Store(0)
				counted := strings.Replace(query.sql, "SELECT "+query.projection+" FROM", "SELECT "+function+"("+query.projection+") FROM", 1)
				rows, err := s.recoveryRows(ctx, counted, query.args...)
				if err != nil || len(rows) != 1 || reads.Load() != 1 {
					t.Fatal(query.name, "history", history, "rows", len(rows), "body reads", reads.Load(), err)
				}
				plan, err := s.readDB.QueryContext(ctx, "EXPLAIN QUERY PLAN "+query.sql, query.args...)
				if err != nil {
					t.Fatal(err)
				}
				var details strings.Builder
				for plan.Next() {
					var id, parent, unused int
					var detail string
					if err := plan.Scan(&id, &parent, &unused, &detail); err != nil {
						t.Fatal(err)
					}
					details.WriteString(detail + "\n")
				}
				plan.Close()
				if plan.Err() != nil || !strings.Contains(details.String(), query.index) || strings.Contains(details.String(), "SCAN docs\n") {
					t.Fatal("recovery reads bypassed their active/owner indexes", query.name, details.String(), plan.Err())
				}
				t.Logf("history=%d %s materialized body reads=%d", history, query.name, reads.Load())
			}
		})
	}
}
