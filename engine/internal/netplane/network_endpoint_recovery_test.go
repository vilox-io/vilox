package netplane

import (
	"context"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func TestRecoveryClosesEndpointsLeftByPreviousProcess(t *testing.T) {
	ctx := context.Background()
	db := netplaneTestStore(t)
	n := New(db, nil)
	endpoint := contracts.NetworkAttemptEndpoint{
		EndpointID: "endpoint_previous", WorkspaceID: "workspace_test", SessionID: "session_test",
		DeviceID: "device_test", RunID: "run_previous", AttemptID: "attempt_previous",
		PlatformIdentityRef: "device_identity", Kind: "direct", HostAddress: "127.0.0.1:50000",
		ProxyAddress: "127.0.0.1:50000", State: "active", RetirementStatus: "reserved",
		CreatedAt: "2026-01-01T00:00:00Z", DefinitionHash: "definition", ClientGeneration: "generation",
	}
	if err := db.Put(ctx, "network_endpoint", endpoint.EndpointID, endpoint.WorkspaceID, endpoint); err != nil {
		t.Fatal(err)
	}
	if err := n.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	var stored contracts.NetworkAttemptEndpoint
	if _, err := db.GetInWorkspace(ctx, "network_endpoint", endpoint.EndpointID, endpoint.WorkspaceID, &stored); err != nil {
		t.Fatal(err)
	}
	if stored.State != "closed" || stored.ClosedAt == "" {
		t.Fatalf("recovery left endpoint open: %#v", stored)
	}
	var indexCount int
	if err := db.DB.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type='index' AND name='docs_endpoint_unretired'").Scan(&indexCount); err != nil {
		t.Fatal(err)
	}
	if indexCount != 0 {
		t.Fatal("crash-recovery endpoint index still exists")
	}
}

func TestRecoveryRepairsTextEndpointBodiesBeforeReading(t *testing.T) {
	ctx := context.Background()
	db := netplaneTestStore(t)
	n := New(db, nil)
	if _, err := db.DB.ExecContext(ctx, "INSERT INTO docs(kind,id,workspace,body,created) VALUES('network_endpoint','endpoint_text','workspace_test',?,?)",
		`{"endpointId":"endpoint_text","workspaceId":"workspace_test","state":"active","createdAt":"2026-01-01T00:00:00Z"}`,
		"2026-01-01T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	if err := n.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	var stored contracts.NetworkAttemptEndpoint
	if _, err := db.GetInWorkspace(ctx, "network_endpoint", "endpoint_text", "workspace_test", &stored); err != nil {
		t.Fatalf("read repaired endpoint: %v", err)
	}
	if stored.State != "closed" || stored.ClosedAt == "" {
		t.Fatalf("recovery left text endpoint open: %#v", stored)
	}
	var kind string
	if err := db.DB.QueryRowContext(ctx, "SELECT typeof(body) FROM docs WHERE kind='network_endpoint' AND id='endpoint_text'").Scan(&kind); err != nil {
		t.Fatal(err)
	}
	if kind != "blob" {
		t.Fatalf("body typeof = %q, want blob", kind)
	}
}
