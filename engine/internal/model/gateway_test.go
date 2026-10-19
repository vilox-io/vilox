package model

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestCostEstimationCannotWrapIntoAnAffordableRequest(t *testing.T) {
	if _, err := estimatedCost(math.MaxInt, 4096, Budget{InputMicrosPerMillion: math.MaxInt64, OutputMicrosPerMillion: math.MaxInt64}); err == nil {
		t.Fatal("cost overflow accepted")
	}
	if cost, err := estimatedCost(1000000, 1000000, Budget{InputMicrosPerMillion: 3, OutputMicrosPerMillion: 7}); err != nil || cost != 10 {
		t.Fatal(cost, err)
	}
}

func setupModel(t *testing.T) (*Gateway, string) {
	t.Helper()
	db, e := store.Open(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Close() })
	p := privacy.New(privacy.NewMemoryKeys())
	ev, e := evidence.New(db, p)
	if e != nil {
		t.Fatal(e)
	}
	g := New(db, p, ev)
	w := contracts.Workspace{WorkspaceID: "w", Policy: map[string]any{"modelEgress": "masked-only"}, Privacy: map[string]any{}}
	if e = db.Put(context.Background(), "workspace", "w", "w", w); e != nil {
		t.Fatal(e)
	}
	return g, "w"
}
func TestModelInvalidOutputRetriesOnlyFormatAndFailsClosed(t *testing.T) {
	g, w := setupModel(t)
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		requests++
		var input map[string]any
		if json.NewDecoder(request.Body).Decode(&input) != nil {
			t.Error("bad request")
		}
		json.NewEncoder(response).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": "not schema JSON"}}}})
	}))
	defer server.Close()
	config := Config{WorkspaceID: w, Role: "planner", Provider: "local", Endpoint: server.URL, Model: "isolated-fake", Budget: Budget{MaxSteps: 10, MaxTokens: 100000, MaxOutputTokens: 100, MaxWallMs: 10000}}
	session := &Session{Started: time.Now(), Budget: config.Budget}
	if _, e := g.Decide(context.Background(), w, "attempt", config, session, "ModelAction", nil, "read-only fake format check"); e == nil {
		t.Fatal("invalid output accepted")
	}
	if requests != 3 {
		t.Fatal(requests)
	}
	events, _ := g.Store.List(context.Background(), "audit", w)
	if len(events) != 0 {
		t.Fatal("invalid provider output persisted")
	}
}
func TestModelEgressRefusesUnreliableRawAndForbiddenEvidence(t *testing.T) {
	g, w := setupModel(t)
	ctx := context.Background()
	raw, e := g.Evidence.Put(ctx, w, "tree", []byte(`{"secret":"raw"}`), true, "mask_unreliable")
	if e != nil {
		t.Fatal(e)
	}
	config := Config{WorkspaceID: w, Provider: "local", Endpoint: "http://127.0.0.1:1", Budget: Budget{MaxSteps: 2, MaxTokens: 10000, MaxOutputTokens: 100, MaxWallMs: 1000}}
	session := &Session{Started: time.Now(), Budget: config.Budget}
	if _, e = g.Decide(ctx, w, "a", config, session, "ModelAction", []string{raw.EvidenceID}, "goal"); e == nil || e.Error() != "MODEL_EVIDENCE_POLICY_DENIED" {
		t.Fatal(e)
	}
	if session.Calls != 0 {
		t.Fatal("request sent before policy denial")
	}
}
func TestModelBudgetRejectsBeforeHTTP(t *testing.T) {
	g, w := setupModel(t)
	config := Config{WorkspaceID: w, Provider: "local", Endpoint: "http://127.0.0.1:1", Budget: Budget{MaxSteps: 1, MaxTokens: 10, MaxOutputTokens: 100, MaxWallMs: 1000}}
	session := &Session{Started: time.Now(), Budget: config.Budget}
	if _, e := g.Decide(context.Background(), w, "a", config, session, "ModelAction", nil, "goal"); e == nil || e.Error() != "MODEL_BUDGET_EXHAUSTED" {
		t.Fatal(e)
	}
	if session.Calls != 0 {
		t.Fatal("over-budget request dispatched")
	}
}
