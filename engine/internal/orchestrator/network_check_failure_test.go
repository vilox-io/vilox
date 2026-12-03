package orchestrator

import (
	"context"
	"path/filepath"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

func TestNetworkCheckFailureMessageWithoutTraffic(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	workspace := contracts.Workspace{WorkspaceID: "workspace_proxy"}
	run := contracts.Run{
		RunID: "run_proxy", WorkspaceID: workspace.WorkspaceID,
		NetworkSessions: map[string]string{"device-1": "session-1"},
	}
	if err := db.Put(ctx, "run", run.RunID, workspace.WorkspaceID, run); err != nil {
		t.Fatal(err)
	}
	session := contracts.NetworkSession{
		SessionID: "session-1", WorkspaceID: workspace.WorkspaceID,
		DeviceID: "device-1", Address: "127.0.0.1:9800",
	}
	if err := db.Put(ctx, "network_session", session.SessionID, workspace.WorkspaceID, session); err != nil {
		t.Fatal(err)
	}

	o := &Orchestrator{Store: db}
	attempt := contracts.Attempt{AttemptID: "attempt-1", RunID: run.RunID, DeviceID: "device-1"}
	const fallback = "rule not observed within current binding window"

	message, err := o.networkCheckFailureMessage(ctx, workspace, attempt, 0, fallback)
	if err != nil {
		t.Fatal(err)
	}
	const want = "DEVICE_PROXY_NOT_CONFIGURED: 设备没有流量经过 Vilox，请把设备代理设为 127.0.0.1:9800"
	if message != want {
		t.Fatalf("message = %q, want %q", message, want)
	}

	message, err = o.networkCheckFailureMessage(ctx, workspace, attempt, 1, fallback)
	if err != nil {
		t.Fatal(err)
	}
	if message != fallback {
		t.Fatalf("message with traffic = %q, want %q", message, fallback)
	}
}
