package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/authz"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAgentActCarriesOnlyCompletedPublicResults(t *testing.T) {
	o, _, attempt := liveAgentAttempt(t)
	prompts := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := readGoalDecision(t, r)
		prompts = append(prompts, string(body.Input))
		prefix := "Finish goal"
		if len(prompts) == 1 {
			prefix = "tap id=\"login\""
		}
		writeGoalDecision(t, w, body, prefix)
	}))
	defer server.Close()
	configureAgentModel(t, o, "decide", server.URL)
	principal := authz.Principal{Kind: "worker", AttemptID: attempt.AttemptID, Scopes: []string{"attempt"}, Workspaces: []string{"w"}}
	for index := range 2 {
		params := map[string]any{"goal": "open fixture", "operationId": fmt.Sprintf("history-%d", index)}
		if _, err := o.Op(context.Background(), principal, "w", attempt.AttemptID, "agent.act", params); err != nil {
			t.Fatal(err)
		}
		if index == 0 {
			if _, err := o.Op(context.Background(), principal, "w", attempt.AttemptID, "agent.act", params); err != nil || len(prompts) != 2 {
				t.Fatal("goal was inferred again", err)
			}
		}
	}
	if len(prompts) != 3 || strings.Contains(prompts[0], "Recent public results") || !strings.Contains(prompts[1], "operation=tap; result=settled_ok") || !strings.Contains(prompts[2], "operation=tap; result=settled_ok") {
		t.Fatal(prompts)
	}
	o.clearAgentModel(attempt.AttemptID)
	if _, exists := o.agentActions.Load(attempt.AttemptID); exists {
		t.Fatal("attempt retained goal history")
	}
}

func TestAgentActionHistoryIsAttemptScopedAndGateIsCancellable(t *testing.T) {
	o := &Orchestrator{}
	first, release, err := o.enterAgentAction(context.Background(), "one")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	second, releaseOther, err := o.enterAgentAction(context.Background(), "two")
	if err != nil || first == second {
		t.Fatal("attempts share model state", err)
	}
	releaseOther()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, leave, err := o.enterAgentAction(ctx, "one"); !errors.Is(err, context.Canceled) || leave != nil {
		t.Fatal("waiting model action ignored cancellation", err)
	}
}
