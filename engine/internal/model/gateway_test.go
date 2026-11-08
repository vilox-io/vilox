package model

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func setupModel(t *testing.T) (*Gateway, string) {
	t.Helper()
	db, e := store.Open(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Close() })
	ev, e := evidence.New(db)
	if e != nil {
		t.Fatal(e)
	}
	g := New(db, ev)
	t.Cleanup(g.Close)
	w := contracts.Workspace{WorkspaceID: "w", Policy: map[string]any{"modelEgress": "masked-only"}, Evidence: map[string]any{}}
	if e = db.Put(context.Background(), "workspace", "w", "w", w); e != nil {
		t.Fatal(e)
	}
	return g, "w"
}
func TestModelInvalidOutputDoesNotTriggerHiddenRetries(t *testing.T) {
	g, w := setupModel(t)
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		requests++
		var input map[string]any
		if json.NewDecoder(request.Body).Decode(&input) != nil {
			t.Error("bad request")
		}
		json.NewEncoder(response).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"content": "not schema JSON"}}}})
	}))
	defer server.Close()
	config := Config{WorkspaceID: w, ConnectionID: "primary", Protocol: "chat-completions", Provider: "local", Endpoint: server.URL, Model: "isolated-fake"}
	session := &Session{Started: time.Now()}
	if _, e := g.Generate(context.Background(), w, "attempt", config, session, "AgentQuery", nil, "read-only fake format check"); e == nil {
		t.Fatal("invalid output accepted")
	}
	if requests != 1 {
		t.Fatal(requests)
	}
	events, _ := g.Store.List(context.Background(), "audit", w)
	if len(events) != 1 || !strings.Contains(string(events[0]), `"event":"model.call"`) || strings.Contains(string(events[0]), "not schema JSON") {
		t.Fatal("invalid provider output persisted or call statistics missing", events)
	}
}
func TestModelEgressRefusesUnreliableRawAndForbiddenEvidence(t *testing.T) {
	g, w := setupModel(t)
	ctx := context.Background()
	raw, e := g.Evidence.Put(ctx, w, "tree", []byte(`{"secret":"raw"}`))
	if e != nil {
		t.Fatal(e)
	}
	config := Config{WorkspaceID: w, Protocol: "chat-completions", Provider: "local", Endpoint: "http://127.0.0.1:1"}
	session := &Session{Started: time.Now()}
	if _, e = g.Generate(ctx, w, "a", config, session, "AgentQuery", []string{raw.EvidenceID}, "goal"); e == nil || e.Error() != "MODEL_EVIDENCE_POLICY_DENIED" {
		t.Fatal(e)
	}
	if session.Calls != 0 {
		t.Fatal("request sent before policy denial")
	}
}

func TestPlannerRequestsOnlyStructuredAuthorPlan(t *testing.T) {
	g, workspace := setupModel(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Messages []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Messages) < 1 {
			t.Error("planner request missing", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var system string
		if err := json.Unmarshal(request.Messages[0].Content, &system); err != nil || !strings.Contains(system, "structured AuthorPlan") || strings.Contains(system, "YAML Flow with required checks") || strings.Contains(strings.Split(system, "Authoritative output JSON Schema")[0], `"source":`) {
			t.Error("planner was instructed to generate an obsolete author language", system, err)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"model": "fixture", "choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"content": `{"title":"Inspect supplied state","plan":{"options":{"requires":{}},"setup":[],"steps":[],"cleanup":[]},"publicExplanation":"Draft only"}`}}}})
	}))
	defer server.Close()
	config := boundaryConfig(workspace, server.URL)
	result, err := g.Generate(context.Background(), workspace, "author", config, &Session{Started: time.Now()}, "PlannedCase", nil, "Inspect supplied state")
	if err != nil || result["plan"] == nil || result["source"] != nil {
		t.Fatal("planner did not cross the structured plan boundary", result, err)
	}
}
