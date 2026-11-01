package store

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestRuleSnapshotReportSeeksOnlyActualBindingPublicationsInCommitOrder(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	publish := func(id, workspace, binding, at string) {
		t.Helper()
		snapshot := map[string]any{"version": id, "bindingId": binding, "attemptId": "attempt", "createdAt": at}
		if err := s.Batch(ctx, []Doc{{Kind: "network_attempt_rule_snapshot", ID: id, Workspace: workspace, Value: snapshot, CreateOnly: true}}, "network.attempt_rules_changed", "attempt", snapshot); err != nil {
			t.Fatal(err)
		}
	}
	publish("z", "w", "wanted", "2030")
	publish("a", "w", "wanted", "2020")
	publish("m", "w", "wanted", "2000")
	publish("foreign-workspace", "other", "wanted", "1990")
	publish("other-binding", "w", "unrelated", "1980")
	if err := s.Put(ctx, "network_attempt_rule_snapshot", "not-published", "w", map[string]any{"version": "not-published", "bindingId": "wanted"}); err != nil {
		t.Fatal(err)
	}
	records, err := s.NetworkRuleSnapshotRecords(ctx, "w", "wanted")
	if err != nil {
		t.Fatal(err)
	}
	versions := []string{}
	var last int64
	for _, record := range records {
		versions = append(versions, record.Version)
		if record.Sequence <= last || record.AttemptID != "attempt" {
			t.Fatal(record)
		}
		last = record.Sequence
	}
	if !reflect.DeepEqual(versions, []string{"z", "a", "m"}) {
		t.Fatal("timestamp/UUID/history changed actual publish order", versions)
	}
	plan, err := s.DB.QueryContext(ctx, "EXPLAIN QUERY PLAN "+networkRuleSnapshotRecordsQuery, "w", "wanted")
	if err != nil {
		t.Fatal(err)
	}
	defer plan.Close()
	details := ""
	for plan.Next() {
		var id, parent, unused int
		var detail string
		if err := plan.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		details += detail + "\n"
	}
	if err := plan.Err(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(details, "SEARCH e USING INDEX events_rule_snapshot_binding") || !strings.Contains(details, "SEARCH d USING INDEX sqlite_autoindex_docs_1") || strings.Contains(details, "SCAN ") || strings.Contains(details, "TEMP B-TREE") {
		t.Fatal("snapshot report scanned/sorted global history", details)
	}
}
func TestRuleSnapshotReportRejectsMissingOrDuplicateOriginalPublication(t *testing.T) {
	for _, mode := range []string{"missing", "duplicate"} {
		t.Run(mode, func(t *testing.T) {
			s, err := Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			ctx := context.Background()
			snapshot := map[string]any{"version": "version", "bindingId": "binding", "attemptId": "attempt"}
			docs := []Doc{}
			if mode == "duplicate" {
				docs = append(docs, Doc{Kind: "network_attempt_rule_snapshot", ID: "version", Workspace: "w", Value: snapshot})
			}
			if err := s.BatchEvents(ctx, docs, "network.attempt_rules_changed", "attempt", snapshot, []string{"w"}); err != nil {
				t.Fatal(err)
			}
			if mode == "duplicate" {
				if err := s.BatchEvents(ctx, nil, "network.attempt_rules_changed", "attempt", snapshot, []string{"w"}); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := s.NetworkRuleSnapshotRecords(ctx, "w", "binding"); !errors.Is(err, ErrConflict) {
				t.Fatal("unprovable publication exported", err)
			}
		})
	}
}
