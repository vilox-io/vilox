package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/authz"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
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
	if len(prompts) != 3 {
		t.Fatal("unexpected model call count", len(prompts))
	}
	for index, prompt := range prompts {
		var messages []struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		}
		if err := json.Unmarshal([]byte(prompt), &messages); err != nil || len(messages) != 1 || len(messages[0].Content) != 1 {
			t.Fatal("decision input changed", err)
		}
		var state struct {
			RecentPublicResults []publicActionRecord `json:"recentPublicResults"`
		}
		if err := json.Unmarshal([]byte(messages[0].Content[0].Text), &state); err != nil {
			t.Fatal(err)
		}
		if index == 0 {
			if len(state.RecentPublicResults) != 0 {
				t.Fatal("history was invented before an action", state)
			}
		} else if len(state.RecentPublicResults) != 1 || state.RecentPublicResults[0].Operation != "tap" || state.RecentPublicResults[0].Result != "settled_ok" || len(state.RecentPublicResults[0].EvidenceRefs) == 0 {
			t.Fatal("completed public history was lost between agent calls", index, state)
		}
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
