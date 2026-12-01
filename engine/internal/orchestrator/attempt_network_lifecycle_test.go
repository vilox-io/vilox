package orchestrator

import (
	"context"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
)

func TestPrepareAttemptSourceClientSkipsNonHostRouteCapture(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	workspace, session := "workspace_non_host_route", "session_non_host_route"
	if err := db.Put(ctx, "network_session", session, workspace, contracts.NetworkSession{
		SessionID: session, WorkspaceID: workspace, DeviceID: "device_android",
		State: "paused", Generation: "1", Owner: contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: "operator"},
	}); err != nil {
		t.Fatal(err)
	}

	o := &Orchestrator{Net: netplane.New(db, nil)}
	definition := workersup.Definition{Config: map[string]any{
		"run": map[string]any{"timeouts": map[string]any{"lifecycleSettle": "1s"}},
	}}
	run := contracts.Run{RunID: "run_non_host_route", WorkspaceID: workspace}
	attempt := contracts.Attempt{AttemptID: "attempt_non_host_route", DeviceID: "device_android"}
	hold := contracts.Hold{HoldID: "hold_non_host_route"}

	if err := o.prepareAttemptSourceClient(ctx, run, definition, attempt, hold, session, contracts.NetworkEndpointClient{}); err != nil {
		t.Fatalf("non host-route capture should not prepare a source client: %v", err)
	}
}
