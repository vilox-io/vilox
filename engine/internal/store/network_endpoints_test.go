package store

import (
	"context"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func TestCloseInterruptedNetworkEndpointsKeepsBodyBlob(t *testing.T) {
	ctx := context.Background()
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	workspace := "workspace_endpoint_close"
	endpoint := contracts.NetworkAttemptEndpoint{
		EndpointID: "endpoint_open", WorkspaceID: workspace, SessionID: "session_open",
		DeviceID: "device_open", RunID: "run_open", AttemptID: "attempt_open",
		PlatformIdentityRef: "device_identity", Kind: "direct",
		HostAddress: "127.0.0.1:50001", ProxyAddress: "127.0.0.1:50001",
		State: "active", CreatedAt: "2026-01-01T00:00:00Z",
		DefinitionHash: "definition_open", ClientGeneration: "generation_open",
		RetirementStatus: "reserved",
	}
	if err := db.Put(ctx, "network_endpoint", endpoint.EndpointID, workspace, endpoint); err != nil {
		t.Fatal(err)
	}

	// A pre-bugfix startup left this row as TEXT, the state that broke readers.
	if _, err := db.DB.ExecContext(ctx, "INSERT INTO docs(kind,id,workspace,body,created) VALUES('network_endpoint','endpoint_legacy',?,?,?)",
		workspace, `{"endpointId":"endpoint_legacy","workspaceId":"workspace_endpoint_close","state":"active","createdAt":"2026-01-01T00:00:00Z"}`, "2026-01-01T00:00:00Z"); err != nil {
		t.Fatal(err)
	}

	if err := db.CloseInterruptedNetworkEndpoints(ctx); err != nil {
		t.Fatal(err)
	}

	rows, err := db.List(ctx, "network_endpoint", workspace)
	if err != nil {
		t.Fatalf("read endpoints after close: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("endpoint rows = %d, want 2", len(rows))
	}
	states := map[string]string{}
	for _, raw := range rows {
		var stored contracts.NetworkAttemptEndpoint
		if err := contracts.DecodeJSON(raw, &stored); err != nil {
			t.Fatalf("decode endpoint: %v", err)
		}
		states[stored.EndpointID] = stored.State
		var kind string
		if err := db.DB.QueryRowContext(ctx, "SELECT typeof(body) FROM docs WHERE kind='network_endpoint' AND id=?", stored.EndpointID).Scan(&kind); err != nil {
			t.Fatal(err)
		}
		if kind != "blob" {
			t.Fatalf("body typeof = %q, want blob", kind)
		}
	}
	for _, id := range []string{endpoint.EndpointID, "endpoint_legacy"} {
		if states[id] != "closed" {
			t.Fatalf("endpoint %s state = %q, want closed", id, states[id])
		}
	}

	var stored contracts.NetworkAttemptEndpoint
	if _, err := db.GetInWorkspace(ctx, "network_endpoint", endpoint.EndpointID, workspace, &stored); err != nil {
		t.Fatalf("get endpoint after close: %v", err)
	}
	if stored.State != "closed" || stored.ClosedAt == "" {
		t.Fatalf("stored endpoint = %#v", stored)
	}
}
