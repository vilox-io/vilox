package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/model"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/store"
	"testing"
)

func TestAttemptModelBudgetIsSharedWithinRoleAndRetiredAcrossRoles(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err := db.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Policy: map[string]any{}, Privacy: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	priv := privacy.New(privacy.NewMemoryKeys())
	ev, err := evidence.New(db, priv)
	if err != nil {
		t.Fatal(err)
	}
	gateway := model.New(db, priv, ev)
	for _, role := range []string{"planner", "reviewer"} {
		if _, err := gateway.Configure(ctx, "w", map[string]any{"role": role, "provider": "local", "model": role, "endpoint": "http://127.0.0.1:1/v1/chat/completions", "budget": map[string]any{"maxSteps": 5, "maxTokens": 10000, "maxWallMs": 10000, "maxOutputTokens": 100}}); err != nil {
			t.Fatal(err)
		}
	}
	o := &Orchestrator{Model: gateway}
	_, planner, err := o.agentModel(ctx, "w", "attempt")
	if err != nil {
		t.Fatal(err)
	}
	_, samePlanner, err := o.agentModelRole(ctx, "w", "attempt", "planner")
	if err != nil || planner != samePlanner {
		t.Fatal("planner call reset attempt budget", err)
	}
	_, reviewer, err := o.agentModelRole(ctx, "w", "attempt", "reviewer")
	if err != nil || reviewer == planner {
		t.Fatal("reviewer inherited planner budget", err)
	}
	o.clearAgentModel("attempt")
	_, nextReviewer, err := o.agentModelRole(ctx, "w", "attempt", "reviewer")
	if err != nil || nextReviewer == reviewer {
		t.Fatal("retired reviewer session survived", err)
	}
	_, nextPlanner, err := o.agentModel(ctx, "w", "attempt")
	if err != nil || nextPlanner == planner {
		t.Fatal("retired planner session survived", err)
	}
}
