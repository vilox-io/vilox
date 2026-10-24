package store

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func TestEndpointQueriesRetainEveryUnconfirmedRetirement(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	fixtures := []struct {
		id, workspace, run, device, state, retirement, proof string
		reserved                                             bool
	}{
		{"retired", "w", "old", "retired-device", "closed", "reclaimable", "proof", false},
		{"current-run", "w", "current", "retired-device", "closed", "reclaimable", "proof", true},
		{"missing-proof", "other", "old", "proof-device", "closed", "reclaimable", "", true},
		{"not-closed", "w", "old", "open-device", "active", "reclaimable", "proof", true},
		{"missing-state", "w", "old", "unknown-device", "", "", "", true},
		{"neighbor", "w", "neighbor", "neighbor-device", "unresolved", "reserved", "", true},
	}
	want := []string{}
	for _, f := range fixtures {
		e := contracts.NetworkAttemptEndpoint{EndpointID: f.id, AttemptID: "attempt-" + f.id, RunID: f.run, DeviceID: f.device, State: f.state, RetirementStatus: f.retirement, RetirementProofRef: f.proof}
		if err := s.Put(ctx, "network_endpoint", f.id, f.workspace, e); err != nil {
			t.Fatal(err)
		}
		if f.reserved {
			want = append(want, f.id)
		}
		admission, err := s.EndpointAdmission(ctx, e.AttemptID, f.device, "new")
		unretired := !(f.state == "closed" && f.retirement == "reclaimable" && f.proof != "")
		if err != nil || !admission.AttemptExists || admission.DeviceUnretired != unretired {
			t.Fatal("retirement must prove both source and listener closure", f, admission, err)
		}
	}
	ids := func(rows []json.RawMessage, err error) []string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		out := []string{}
		for _, raw := range rows {
			var endpoint contracts.NetworkAttemptEndpoint
			if err := json.Unmarshal(raw, &endpoint); err != nil {
				t.Fatal(err)
			}
			out = append(out, endpoint.EndpointID)
		}
		sort.Strings(out)
		return out
	}
	sort.Strings(want)
	if got := ids(s.ReservedNetworkEndpoints(ctx, "current")); !reflect.DeepEqual(got, want) {
		t.Fatal("reservations changed", got, want)
	}
	if got := ids(s.RunNetworkEndpoints(ctx, "other", "old", "proof-device")); !reflect.DeepEqual(got, []string{"missing-proof"}) {
		t.Fatal("run/device/workspace lookup escaped scope", got)
	}
	if got := ids(s.RunNetworkEndpoints(ctx, "w", "old", "proof-device")); len(got) != 0 {
		t.Fatal("endpoint leaked across workspace", got)
	}
	// Publishing actual retirement updates the partial index atomically.
	var endpoint contracts.NetworkAttemptEndpoint
	_, err = s.Get(ctx, "network_endpoint", "missing-proof", &endpoint)
	if err != nil {
		t.Fatal(err)
	}
	endpoint.RetirementProofRef = "actual-proof"
	if err := s.Put(ctx, "network_endpoint", "missing-proof", "other", endpoint); err != nil {
		t.Fatal(err)
	}
	admission, err := s.EndpointAdmission(ctx, "new-attempt", "proof-device", "new")
	if err != nil || admission.AttemptExists || admission.DeviceUnretired {
		t.Fatal("retired source remains active", admission, err)
	}
}

func TestEndpointQueriesUseActiveAndScopedIndexes(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, q := range []struct {
		query string
		args  []any
	}{
		{endpointAdmissionQuery, []any{"attempt", "device", "run"}},
		{endpointReservationsQuery, []any{"run"}},
	} {
		rows, err := s.reader(context.Background()).QueryContext(context.Background(), "EXPLAIN QUERY PLAN "+q.query, q.args...)
		if err != nil {
			t.Fatal(err)
		}
		plan := ""
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			plan += detail + "\n"
		}
		rows.Close()
		if rows.Err() != nil || strings.Contains(plan, "SCAN docs\n") || strings.Contains(plan, "TEMP B-TREE") || !strings.Contains(plan, "docs_endpoint_unretired") {
			t.Fatal("endpoint allocation scans historical records", plan, rows.Err())
		}
	}
}

func BenchmarkEndpointReservationsHistory(b *testing.B) {
	for _, history := range []int{100, 1000, 10000} {
		b.Run(fmt.Sprint(history), func(b *testing.B) {
			s, err := Open(b.TempDir())
			if err != nil {
				b.Fatal(err)
			}
			defer s.Close()
			ctx := context.Background()
			docs := make([]Doc, history+5)
			for i := range docs {
				id := fmt.Sprintf("endpoint-%08d", i)
				e := contracts.NetworkAttemptEndpoint{EndpointID: id, RunID: "old", DeviceID: "device", AttemptID: id, State: "closed", RetirementStatus: "reclaimable", RetirementProofRef: "proof"}
				if i < 5 {
					e.RetirementProofRef = ""
				}
				docs[i] = Doc{Kind: "network_endpoint", ID: id, Workspace: "w", Value: e}
			}
			if err := s.Batch(ctx, docs, "seed", "benchmark", nil); err != nil {
				b.Fatal(err)
			}
			b.Run("active_index", func(b *testing.B) {
				b.ReportAllocs()
				for range b.N {
					rows, err := s.ReservedNetworkEndpoints(ctx, "new")
					if err != nil || len(rows) != 5 {
						b.Fatal(len(rows), err)
					}
				}
			})
			b.Run("history_filter_reference", func(b *testing.B) {
				b.ReportAllocs()
				for range b.N {
					rows, err := s.List(ctx, "network_endpoint", "")
					if err != nil {
						b.Fatal(err)
					}
					reserved := 0
					for _, raw := range rows {
						var endpoint contracts.NetworkAttemptEndpoint
						if err := json.Unmarshal(raw, &endpoint); err != nil {
							b.Fatal(err)
						}
						if endpoint.State != "closed" || endpoint.RetirementStatus != "reclaimable" || endpoint.RetirementProofRef == "" {
							reserved++
						}
					}
					if reserved != 5 {
						b.Fatal(reserved)
					}
				}
			})
		})
	}
}
