package netplane

import (
	"context"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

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
	var kind string
	if err := db.DB.QueryRowContext(ctx, "SELECT typeof(body) FROM docs WHERE kind='network_endpoint' AND id='endpoint_text'").Scan(&kind); err != nil {
		t.Fatal(err)
	}
	if kind != "blob" {
		t.Fatalf("body typeof = %q, want blob", kind)
	}
}
