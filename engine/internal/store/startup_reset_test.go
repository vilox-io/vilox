package store

import (
	"context"
	"errors"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func TestResetRuntimeStateKeepsCasesConfigurationAndDeviceIdentity(t *testing.T) {
	ctx := context.Background()
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	workspace := "workspace_reset"
	deviceID := "device_keep"
	if err = db.Put(ctx, "definition", "definition_keep", workspace, map[string]any{"definitionHash": "definition_keep"}); err != nil {
		t.Fatal(err)
	}
	device := contracts.Device{
		DeviceID: deviceID, PlatformIdentityRef: "ios:keep", Platform: "ios", Model: "iPhone", OSVersion: "18.0",
		Alias: "lab phone", BootIdentity: "boot_keep", Kind: "physical", Epoch: "epoch_old", Fenced: true,
		HoldID: "hold_old", ConnectionGeneration: "generation_old", ActiveInputID: "input_old",
		DebugTarget: "target_old", PreparationID: "preparation_old", SessionID: "session_old",
		NativeSequence: 7,
		Presence:       contracts.DevicePresence{Status: "present", Basis: "old process", Carriers: []contracts.DeviceCarrier{{DebugTarget: "target_old", State: "available"}}},
		Control:        contracts.DeviceControl{Status: "ready", Basis: "old process", SessionID: "session_old"},
		Readiness:      map[string]contracts.Readiness{"debug": {Status: "ready"}},
		Capabilities:   map[string]contracts.Capability{"ui": {Status: "ready"}},
		IosAgentControl: contracts.IOSAgentControlBinding{
			DeviceID: deviceID, State: "ready", EngineIdentity: "engine_old",
		},
	}
	if err = db.Put(ctx, "device", deviceID, "", device); err != nil {
		t.Fatal(err)
	}
	healedID := "device_heal"
	if err = db.Put(ctx, "device", healedID, "", contracts.Device{
		DeviceID: healedID, PlatformIdentityRef: "ios:heal", Platform: "ios", Kind: "simulator",
	}); err != nil {
		t.Fatal(err)
	}
	if err = db.Put(ctx, "device_alias", deviceID, "", map[string]string{"alias": "lab phone"}); err != nil {
		t.Fatal(err)
	}
	for _, document := range []struct {
		kind, id string
		value    any
	}{
		{"run", "run_old", map[string]any{"runId": "run_old"}},
		{"closure", "closure_old", map[string]any{"resourceId": "closure_old"}},
		{"proxy_route", "route_old", map[string]any{"routeId": "route_old"}},
	} {
		if err = db.Put(ctx, document.kind, document.id, workspace, document.value); err != nil {
			t.Fatalf("put %s/%s: %v", document.kind, document.id, err)
		}
	}
	seedRuntimeRows(t, db)
	if err = db.ResetRuntimeState(ctx); err != nil {
		t.Fatal(err)
	}

	for _, kind := range []string{"run", "evidence", "closure", "proxy_route"} {
		if _, err := db.List(ctx, kind, ""); err != nil {
			t.Fatal(err)
		}
		var count int64
		if err := db.DB.QueryRowContext(ctx, "SELECT count(*) FROM docs WHERE kind=?", kind).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("%s documents = %d, want 0", kind, count)
		}
	}
	var stored contracts.Device
	if _, err := db.Get(ctx, "device", deviceID, &stored); err != nil {
		t.Fatalf("kept device: %v", err)
	}
	if stored.Alias != "lab phone" || stored.PlatformIdentityRef != "ios:keep" || stored.BootIdentity != "boot_keep" {
		t.Fatalf("device identity/alias changed: %#v", stored)
	}
	if stored.Epoch != "epoch_old" {
		t.Fatalf("device epoch = %q, want preserved epoch", stored.Epoch)
	}
	if stored.Presence.Status != "absent" || stored.Control.Status != "disconnected" || stored.Fenced ||
		stored.HoldID != "" || stored.ActiveInputID != "" || stored.PreparationID != "" || stored.SessionID != "" ||
		stored.ConnectionGeneration != "" || stored.DebugTarget != "" || stored.NativeSequence != 0 ||
		stored.IosAgentControl != (contracts.IOSAgentControlBinding{}) || len(stored.Readiness) != 0 || len(stored.Capabilities) != 0 {
		t.Fatalf("device runtime was not reset: %#v", stored)
	}
	var healed contracts.Device
	if _, err := db.Get(ctx, "device", healedID, &healed); err != nil {
		t.Fatalf("kept device without an epoch: %v", err)
	}
	if healed.Epoch != "1" {
		t.Fatalf("device epoch = %q, want default epoch", healed.Epoch)
	}
	var alias map[string]string
	if _, err := db.Get(ctx, "device_alias", deviceID, &alias); err != nil {
		t.Fatalf("kept device alias: %v", err)
	}
	if alias["alias"] != "lab phone" {
		t.Fatalf("device alias = %#v", alias)
	}
	if _, err := db.Get(ctx, "definition", "definition_keep", &map[string]any{}); err != nil {
		t.Fatalf("kept definition: %v", err)
	}
	for _, table := range startupRuntimeTables {
		var count int64
		if err := db.DB.QueryRowContext(ctx, "SELECT count(*) FROM "+table).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("%s rows = %d, want 0", table, count)
		}
	}
	var kindCount int64
	if err := db.DB.QueryRowContext(ctx, "SELECT count(*) FROM docs WHERE kind NOT IN ('definition','device','device_alias')").Scan(&kindCount); err != nil {
		t.Fatal(err)
	}
	if kindCount != 0 {
		t.Fatalf("unexpected kept document kinds: %d", kindCount)
	}
	if _, err := db.Get(ctx, "run", "run_old", &map[string]any{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("run get = %v, want ErrNotFound", err)
	}
}

func seedRuntimeRows(t *testing.T, db *Store) {
	t.Helper()
	statements := []struct {
		sql  string
		args []any
	}{
		{"INSERT INTO docs(kind,id,workspace,body,created) VALUES(?,?,?,?,?)", []any{"evidence", "evidence_old", "workspace_reset", `{"evidenceId":"evidence_old","workspaceId":"workspace_reset"}`, "2026-01-01T00:00:00.000000000Z"}},
		{"INSERT INTO events(workspace,kind,subject,body,at) VALUES(?,?,?,?,?)", []any{"workspace_reset", "run.started", "run_old", "{}", "2026-01-01T00:00:00Z"}},
		{"INSERT INTO requests(principal,workspace,method,id,payload_hash,status,result,created) VALUES(?,?,?,?,?,?,?,?)", []any{"operator", "workspace_reset", "run.start", "request_old", "hash", "done", nil, int64(1)}},
		{"INSERT INTO evidence_objects(hash,size,data) VALUES(?,?,?)", []any{"evidence_hash", int64(1), []byte{0}}},
		{"INSERT INTO evidence_index(id,workspace,hash,size,created_ns,expires_ns) VALUES(?,?,?,?,?,?)", []any{"evidence_old", "workspace_reset", "evidence_hash", int64(1), int64(1), int64(2)}},
		{"INSERT INTO network_index(kind,id,workspace,session_id,binding_id,flow_id) VALUES(?,?,?,?,?,?)", []any{"flow", "flow_old", "workspace_reset", "session_old", "binding_old", "flow_old"}},
		{"INSERT INTO input_generation(owner,device,revision) VALUES(?,?,?)", []any{"run_old", "device_keep", int64(1)}},
	}
	for _, statement := range statements {
		if _, err := db.DB.ExecContext(context.Background(), statement.sql, statement.args...); err != nil {
			t.Fatal(err)
		}
	}
}
