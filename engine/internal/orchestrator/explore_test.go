package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/model"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/providers/fake"
	"dev.vilox/engine/internal/store"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestExplorationUsesBoundAttemptAndOnlyReturnsLifecycleSuccess(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	keys := privacy.NewMemoryKeys()
	priv := privacy.New(keys)
	ev, err := evidence.New(s, priv)
	if err != nil {
		t.Fatal(err)
	}
	p, err := fake.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	a := authority.New(s, ev, priv, []providers.Provider{p})
	if _, err = a.List(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err = s.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Apps: map[string]string{"fake": "dev.vilox.fixture"}, Policy: map[string]any{"modelEgress": "local-only"}}); err != nil {
		t.Fatal(err)
	}
	n := netplane.New(s, ev, priv)
	defer n.Close()
	o := New(s, a, authz.New(s, keys), ev, n, nil, priv)
	g := model.New(s, priv, ev)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		response := `{"action":"tap","params":{"selector":{"id":"login"}},"publicExplanation":"fixture only"}`
		if calls.Add(1) > 1 {
			response = `{"action":"finish","params":{},"publicExplanation":"fixture observed"}`
		}
		fmt.Fprintf(w, `{"choices":[{"message":{"content":%q}}]}`, response)
	}))
	defer server.Close()
	if err = s.Put(ctx, "model_config", "w:planner", "w", model.Config{WorkspaceID: "w", Role: "planner", Provider: "local", Endpoint: server.URL, Model: "local-test-only", Budget: model.Budget{MaxSteps: 4, MaxTokens: 100000, MaxWallMs: 10000, MaxOutputTokens: 100}}); err != nil {
		t.Fatal(err)
	}
	run, err := o.Explore(ctx, "w", []string{"fake-device"}, "tap fixture then finish", nil, g)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.After(10 * time.Second)
	for run.SealedAt == "" {
		wake := s.Wake()
		run, err = o.Status(ctx, "w", run.RunID)
		if err != nil {
			t.Fatal(err)
		}
		if run.SealedAt != "" {
			break
		}
		select {
		case <-wake:
		case <-deadline:
			t.Fatal("exploration did not seal")
		}
	}
	if run.Verdict.Headline != "explored" || run.Verdict.ExitCode != 0 {
		t.Fatal(run.Verdict)
	}
	inputs, err := a.Inputs(ctx, run.RunID)
	if err != nil || len(inputs) != 1 || inputs[0].Settlement != "settled_ok" {
		t.Fatal(inputs, err)
	}
	var attempt contracts.Attempt
	if _, err = s.Get(ctx, "attempt", run.AttemptIDs[0], &attempt); err != nil || attempt.HoldID == "" || attempt.DefinitionHash != run.DefinitionHash {
		t.Fatal(attempt, err)
	}
}
