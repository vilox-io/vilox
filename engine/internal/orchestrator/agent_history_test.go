package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/authz"
	"encoding/json"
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
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		prompt, _ := json.Marshal(body["messages"])
		prompts = append(prompts, string(prompt))
		decision := `{"action":"tap","params":{"selector":{"id":"login"}},"publicExplanation":"opened fixture","evidenceRefs":[]}`
		if len(prompts) > 1 {
			decision = `{"action":"finish","params":{},"publicExplanation":"finished fixture","evidenceRefs":[]}`
		}
		fmt.Fprintf(w, `{"choices":[{"message":{"content":%q}}]}`, decision)
	}))
	defer server.Close()
	configureAgentModel(t, o, "planner", server.URL)
	principal := authz.Principal{Kind: "worker", AttemptID: attempt.AttemptID, Scopes: []string{"attempt"}, Workspaces: []string{"w"}}
	for index := range 2 {
		params := map[string]any{"goal": "open fixture", "inputId": fmt.Sprintf("history-%d", index)}
		if _, err := o.Op(context.Background(), principal, "w", attempt.AttemptID, "agent.act", params); err != nil {
			t.Fatal(err)
		}
		if index == 0 {
			// A repeated authored action queries its native receipt before any
			// capture or inference, even though the page has since changed.
			if _, err := o.Op(context.Background(), principal, "w", attempt.AttemptID, "agent.act", params); err != nil || len(prompts) != 1 {
				t.Fatal("repeated model action was inferred again", err)
			}
		}
	}
	if len(prompts) != 2 || strings.Contains(prompts[0], "Recent public results") || !strings.Contains(prompts[1], "operation=tap; result=settled_ok; publicExplanation=opened fixture") {
		t.Fatal("agent did not use the completed result on its next current observation")
	}
	o.clearAgentModel(attempt.AttemptID)
	if _, exists := o.agentActions.Load(attempt.AttemptID); exists {
		t.Fatal("finished attempt retained its model action history")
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
