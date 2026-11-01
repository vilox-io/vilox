package store

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"modernc.org/sqlite"
)

func TestNetworkRecoveryQueriesPreserveExactStatesAndOriginalScope(t *testing.T) {
	ctx := context.Background()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	docs := []Doc{}
	for _, state := range []any{"open", "closed", "interrupted", "", nil} {
		id := fmt.Sprint(state)
		docs = append(docs, Doc{Kind: "flow", ID: id, Workspace: "original-" + id, Value: map[string]any{"flowId": id, "lifecycle": state}})
	}
	docs = append(docs, Doc{Kind: "flow", ID: "missing", Workspace: "missing-scope", Value: map[string]any{"flowId": "missing"}})
	for _, row := range []struct {
		id, workspace, session string
		state                  any
	}{
		{"ready", "w", "s", "ready"}, {"unknown", "w", "s", "unknown"},
		{"null", "w", "s", nil}, {"empty", "w", "s", ""}, {"sealed", "w", "s", "sealed"},
		{"other-session", "w", "other", "ready"}, {"other-workspace", "other", "s", "ready"},
	} {
		docs = append(docs, Doc{Kind: "binding", ID: row.id, Workspace: row.workspace, Value: map[string]any{"bindingId": row.id, "sessionId": row.session, "state": row.state}})
	}
	docs = append(docs, Doc{Kind: "binding", ID: "missing", Workspace: "w", Value: map[string]any{"bindingId": "missing", "sessionId": "s"}})
	if err := s.Batch(ctx, docs, "fixture", "network", nil); err != nil {
		t.Fatal(err)
	}
	flows, err := s.NetworkFlowsForRecovery(ctx)
	if err != nil || len(flows) != 1 || flows[0].Workspace != "original-open" {
		t.Fatal("recovery did not retain only the exact open flow and original scope", flows, err)
	}
	bindings, err := s.SessionBindingsForRecovery(ctx, "w", "s")
	if err != nil || len(bindings) != 5 {
		t.Fatal("missing/null/unknown state must remain recoverable", bindings, err)
	}
	for _, raw := range bindings {
		var b map[string]any
		if err := json.Unmarshal(raw, &b); err != nil {
			t.Fatal(err)
		}
		var original map[string]any
		revision, err := s.GetInWorkspace(ctx, "binding", b["bindingId"].(string), "w", &original)
		if err != nil || revision != 1 || !reflect.DeepEqual(b, original) {
			t.Fatal("recovery query changed the original document", b, original, revision, err)
		}
	}
	for _, args := range [][2]string{{"", "s"}, {"w", ""}} {
		if _, err := s.SessionBindingsForRecovery(ctx, args[0], args[1]); err == nil {
			t.Fatal("unscoped binding recovery accepted")
		}
	}
}

func TestNetworkRecoveryBodyReadsDoNotGrowWithRetiredHistory(t *testing.T) {
	var reads atomic.Int64
	function := fmt.Sprintf("vilox_network_recovery_read_%d", recoveryCounterID.Add(1))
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
			for i := range history {
				id := fmt.Sprintf("retired-%06d", i)
				docs = append(docs,
					Doc{Kind: "flow", ID: id, Workspace: "w", Value: map[string]any{"flowId": id, "lifecycle": "closed"}},
					Doc{Kind: "binding", ID: id, Workspace: "w", Value: map[string]any{"bindingId": id, "sessionId": "s", "state": "sealed"}},
				)
			}
			docs = append(docs, Doc{Kind: "flow", ID: "original", Workspace: "w", Value: map[string]any{"flowId": "original", "lifecycle": "open"}},
				Doc{Kind: "binding", ID: "original", Workspace: "w", Value: map[string]any{"bindingId": "original", "sessionId": "s"}})
			if err := s.Batch(ctx, docs, "fixture", "network-history", nil); err != nil {
				t.Fatal(err)
			}
			for _, query := range []struct {
				sql, index string
				args       []any
			}{
				{"SELECT body FROM docs INDEXED BY docs_recovery_open_flow WHERE " + recoveryOpenFlowPredicate + " ORDER BY created,id", "docs_recovery_open_flow", nil},
				{sessionBindingsForRecoverySQL, "docs_recovery_binding", []any{"w", "s"}},
			} {
				reads.Store(0)
				counted := strings.Replace(query.sql, "SELECT body FROM", "SELECT "+function+"(body) FROM", 1)
				rows, err := s.recoveryRows(ctx, counted, query.args...)
				if err != nil || len(rows) != 1 || reads.Load() != 1 {
					t.Fatal("retired bodies materialized during recovery", history, query.index, len(rows), reads.Load(), err)
				}
				plan, err := s.reader(ctx).QueryContext(ctx, "EXPLAIN QUERY PLAN "+query.sql, query.args...)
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
				if !strings.Contains(details.String(), query.index) || strings.Contains(details.String(), "TEMP B-TREE") {
					t.Fatal("recovery bypassed its exact pending index", details.String())
				}
			}
		})
	}
}
