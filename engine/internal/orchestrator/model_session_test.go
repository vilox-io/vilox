package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/model"
	"dev.vilox/engine/internal/store"
	"testing"
)

func TestAttemptModelStatisticsAreSharedWithinCapabilityAndRetiredAtClose(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err := db.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Policy: map[string]any{}, Evidence: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	gateway := model.New(db, ev)
	for _, role := range []string{"generate", "vision"} {
		if _, err := configureModelConnection(ctx, gateway, "w", model.Config{ConnectionID: role, Protocol: "chat-completions", Provider: "local", Endpoint: "http://127.0.0.1:1/v1/chat/completions", Model: role}, role); err != nil {
			t.Fatal(err)
		}
	}
	o := &Orchestrator{Model: gateway}
	_, planner, err := o.agentModel(ctx, "w", "attempt")
	if err != nil {
		t.Fatal(err)
	}
	_, samePlanner, err := o.agentModelCapability(ctx, "w", "attempt", "generate")
	if err != nil || planner != samePlanner {
		t.Fatal("generation call reset attempt statistics", err)
	}
	_, reviewer, err := o.agentModelCapability(ctx, "w", "attempt", "vision")
	if err != nil || reviewer == planner {
		t.Fatal("vision inherited generation statistics", err)
	}
	o.clearAgentModel("attempt")
	_, nextReviewer, err := o.agentModelCapability(ctx, "w", "attempt", "vision")
	if err != nil || nextReviewer == reviewer {
		t.Fatal("retired reviewer session survived", err)
	}
	_, nextPlanner, err := o.agentModel(ctx, "w", "attempt")
	if err != nil || nextPlanner == planner {
		t.Fatal("retired planner session survived", err)
	}
}
