package api

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"testing"
)

func TestLiveSnapshotReadsCurrentOwnerWithoutHistoricalPayloads(t *testing.T) {
	server, token := testAPI(t)
	ctx := context.Background()
	principal, err := server.Auth.Authenticate(ctx, "Bearer "+token)
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range []struct {
		kind, id string
		value    any
	}{
		{"workspace", "one", contracts.Workspace{WorkspaceID: "one"}},
		{"device", "device", contracts.Device{DeviceID: "device", HoldID: "current"}},
		{"hold", "current", contracts.Hold{HoldID: "current", DeviceID: "device", WorkspaceID: "one", OwnerKind: "manual", PrincipalID: principal.ID, State: "active"}},
		{"run", "old-run", map[string]any{"runId": "old-run"}},
		{"case_draft", "old-case", map[string]any{"caseId": "old-case"}},
		{"case_version", "old-version", map[string]any{"caseId": "old-case", "version": "old-version"}},
		// Historical network payload decoding must not be on a device update's
		// path. Requesting its page must still surface this invalid payload.
		{"network_session", "broken", map[string]any{"sessionId": "broken", "rules": "invalid rules"}},
	} {
		if err := server.Store.Put(ctx, record.kind, record.id, "one", record.value); err != nil {
			t.Fatal(err)
		}
	}
	value, err := server.snapshot(ctx, principal, "one", studioSnapshotRequest{Collections: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	snapshot := value.(map[string]any)
	if snapshot["schemaHash"] != contracts.SchemaHash || snapshot["asOf"] == "0" {
		t.Fatal("live snapshot lost its exact read boundary", snapshot)
	}
	for _, field := range []string{"runs", "drafts", "versions", "sessions"} {
		if _, exists := snapshot[field]; exists {
			t.Fatal("live snapshot included a historical section", field)
		}
	}
	devices := snapshot["devices"].([]json.RawMessage)
	holds := snapshot["manualHolds"].([]contracts.Hold)
	var device contracts.Device
	if len(devices) != 1 || json.Unmarshal(devices[0], &device) != nil || len(holds) != 1 || device.HoldID != holds[0].HoldID || holds[0].PrincipalID != principal.ID {
		t.Fatal("live ownership projection differs from its device", devices, holds)
	}
	if _, err := server.snapshot(ctx, principal, "one", studioSnapshotRequest{}); err == nil {
		t.Fatal("requested page silently ignored invalid historical data")
	}
}

func TestSnapshotCollectionsAreExplicitAndDefaultToFirstPages(t *testing.T) {
	server, token := testAPI(t)
	ctx := context.Background()
	principal, err := server.Auth.Authenticate(ctx, "Bearer "+token)
	if err != nil {
		t.Fatal(err)
	}
	value, err := server.snapshot(ctx, principal, "one", studioSnapshotRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"runs", "drafts", "versions", "sessions"} {
		if _, exists := value.(map[string]any)["pages"].(map[string]any)[field]; !exists {
			t.Fatal("default snapshot omitted a requested section", field)
		}
	}
	if _, err := server.snapshot(ctx, principal, "", studioSnapshotRequest{Collections: []string{"unknown"}}); err == nil || err.Error() != "STUDIO_COLLECTION_INVALID" {
		t.Fatal("unsupported snapshot collection accepted", err)
	}
}
