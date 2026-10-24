package store

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
)

func TestUnsealedRunExistsBeyondResourceInventoryLimit(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if active, err := s.HasUnsealedRuns(ctx); err != nil || active {
		t.Fatal(active, err)
	}
	docs := []Doc{{Kind: "run", ID: "unfinished", Workspace: "w", Value: map[string]any{"sealedAt": ""}}}
	for i := 0; i < 1002; i++ {
		docs = append(docs, Doc{Kind: "closure", ID: fmt.Sprintf("closure-%04d", i), Workspace: "w", Value: map[string]any{"critical": true, "status": "unresolved"}})
	}
	if err = s.Batch(ctx, docs, "test.pending_resources", "unfinished", nil); err != nil {
		t.Fatal(err)
	}
	listed, err := s.LiveRuntimeResources(ctx)
	if err != nil || len(listed) != 1001 {
		t.Fatal("bounded resource inventory changed", len(listed), err)
	}
	for _, resource := range listed {
		if resource.Kind == "run" {
			t.Fatal("fixture did not hide the unfinished run beyond the inventory limit")
		}
	}
	if active, err := s.HasUnsealedRuns(ctx); err != nil || !active {
		t.Fatal("truncated inventory hid an unsealed run", active, err)
	}
	if err = s.Put(ctx, "run", "unfinished", "w", map[string]any{"sealedAt": "now"}); err != nil {
		t.Fatal(err)
	}
	if active, err := s.HasUnsealedRuns(ctx); err != nil || active {
		t.Fatal("historical unresolved closures kept the run active", active, err)
	}
	closures, err := s.List(ctx, "closure", "w")
	if err != nil || len(closures) != 1002 {
		t.Fatal("existence check removed unresolved records", len(closures), err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = s.HasUnsealedRuns(ctx); err == nil {
		t.Fatal("unreadable run inventory was treated as empty")
	}
}

func TestRuntimeInventoryExcludesHistoryAndRetainsUnconfirmedClosures(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	fixtures := []struct {
		kind, id string
		value    map[string]any
		live     bool
	}{
		{"run", "finished", map[string]any{"sealedAt": "yesterday"}, false},
		{"run", "pending", map[string]any{}, true},
		{"hold", "released", map[string]any{"state": "released"}, false},
		{"hold", "unknown", map[string]any{"state": "unknown", "ownerKind": "manual", "deviceId": "controlled"}, true},
		{"network_session", "ended", map[string]any{"state": "ended"}, false},
		{"network_session", "paused", map[string]any{"state": "paused"}, false},
		{"network_session", "capture", map[string]any{"state": "active"}, true},
		{"network_session", "unresolved", map[string]any{"state": "unresolved"}, true},
		{"network_session", "missing-state", map[string]any{}, true},
		{"closure", "missing-status", map[string]any{"critical": true}, true},
		{"closure", "superseded-no-proof", map[string]any{"critical": true, "status": "superseded"}, true},
		{"closure", "superseded-proof", map[string]any{"critical": true, "status": "superseded", "proofRef": "trusted"}, false},
		{"closure", "closed", map[string]any{"critical": true, "status": "closed"}, false},
		{"input", "historical-unknown", map[string]any{"state": "effects_unknown"}, false},
	}
	expected := map[string]bool{}
	for _, f := range fixtures {
		if err = s.Put(ctx, f.kind, f.id, "w", f.value); err != nil {
			t.Fatal(err)
		}
		if f.live {
			expected[f.id] = true
		}
	}
	if err := s.Put(ctx, "device", "controlled", "", map[string]string{"deviceId": "controlled", "holdId": "unknown"}); err != nil {
		t.Fatal(err)
	}
	actual, err := s.LiveRuntimeResources(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(actual) != len(expected) {
		t.Fatal(actual, expected)
	}
	for _, r := range actual {
		if !expected[r.ID] {
			t.Fatal("unexpected active resource", r)
		}
	}
	if live, err := s.HasLiveDeviceHolds(ctx); err != nil || !live {
		t.Fatal(live, err)
	}
	if err = s.Put(ctx, "hold", "unknown", "w", map[string]any{"state": "released"}); err != nil {
		t.Fatal(err)
	}
	if live, err := s.HasLiveDeviceHolds(ctx); err != nil || live {
		t.Fatal(live, err)
	}
}

func TestRuntimeIndexReplacesChangedPredicateOnlyOnce(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if _, err := s.DB.ExecContext(ctx, "DROP INDEX docs_runtime_active"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, `CREATE INDEX docs_runtime_active ON docs(kind,id,workspace) WHERE kind='network_session' AND coalesce(json_extract(body,'$.state'),'')!='closed'`); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(ctx, "network_session", "ended", "w", map[string]string{"state": "ended"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(ctx, "network_session", "active", "w", map[string]string{"state": "active"}); err != nil {
		t.Fatal(err)
	}
	if err := s.installRuntimeIndexes(ctx); err != nil {
		t.Fatal(err)
	}
	resources, err := s.LiveRuntimeResources(ctx)
	if err != nil || len(resources) != 1 || resources[0].ID != "active" {
		t.Fatal("obsolete predicate survived derived index replacement", resources, err)
	}
	var before, after int
	if err := s.DB.QueryRowContext(ctx, "PRAGMA schema_version").Scan(&before); err != nil {
		t.Fatal(err)
	}
	if err := s.installRuntimeIndexes(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.QueryRowContext(ctx, "PRAGMA schema_version").Scan(&after); err != nil || after != before {
		t.Fatal("unchanged startup rebuilt the history index", before, after, err)
	}
}

func TestControlledDevicesUsesOnlyCurrentLiveNativeOwners(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	for _, row := range []struct{ id, owner, state, current string }{
		{"manual", "manual", "active", "manual"},
		{"run", "run", "active", "run"},
		{"unknown", "manual", "needs_attention", "unknown"},
		{"released", "manual", "released", "released"},
		{"management", "management", "active", "management"},
		{"obsolete", "run", "active", "replacement"},
	} {
		if err := s.Put(ctx, "device", row.id, "", map[string]string{"deviceId": row.id, "holdId": row.current}); err != nil {
			t.Fatal(err)
		}
		if err := s.Put(ctx, "hold", row.id, "w", map[string]string{"deviceId": row.id, "ownerKind": row.owner, "state": row.state}); err != nil {
			t.Fatal(err)
		}
	}
	devices, err := s.ControlledDevices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, device := range devices {
		ids = append(ids, device.DeviceID)
	}
	if want := []string{"manual", "run", "unknown"}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("controlled = %v, want %v", ids, want)
	}
}

func TestManualSweepReadsOnlyLiveManualOwners(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	for _, row := range []struct{ id, ownerKind, state string }{
		{"a-held", "manual", "held"},
		{"b-unknown", "manual", "unknown"},
		{"c-missing-state", "manual", ""},
		{"d-released", "manual", "released"},
		{"e-attention", "manual", "needs_attention"},
		{"f-run", "run", "held"},
		{"g-management", "management", "held"},
		{"h-missing-owner", "", "held"},
	} {
		value := map[string]string{"id": row.id, "ownerKind": row.ownerKind}
		if row.state != "" {
			value["state"] = row.state
		}
		if err := s.Put(ctx, "hold", row.id, "w", value); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := s.ManualHoldsForSweep(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, raw := range rows {
		var row map[string]string
		if err := json.Unmarshal(raw, &row); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, row["id"])
	}
	if want := []string{"a-held", "b-unknown", "c-missing-state"}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("sweep owners = %v, want %v", ids, want)
	}
}
