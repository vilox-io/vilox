package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/model"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
	"time"
)

// These tests exercise the real planner/Gateway against a local protocol
// fixture. They do not configure or call any real model or native device.
func budgetPlanner(t *testing.T, handler http.HandlerFunc) (*Orchestrator, *model.Gateway, model.Config) {
	t.Helper()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	priv := privacy.New(privacy.NewMemoryKeys())
	ev, err := evidence.New(db, priv)
	if err != nil {
		t.Fatal(err)
	}
	workspace := contracts.Workspace{WorkspaceID: "w", Root: t.TempDir(), Policy: map[string]any{}, Privacy: map[string]any{}}
	if err := db.Put(context.Background(), "workspace", "w", "w", workspace); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	gateway := model.New(db, priv, ev)
	config, err := gateway.Configure(context.Background(), "w", map[string]any{
		"role": "planner", "provider": "local", "endpoint": server.URL + "/v1/chat/completions", "model": "budget-protocol-fixture",
		"budget": map[string]any{"maxSteps": 5, "maxTokens": 500000, "maxWallMs": 6000, "maxOutputTokens": 4096},
	})
	if err != nil {
		t.Fatal(err)
	}
	return &Orchestrator{Store: db, Evidence: ev, Privacy: priv}, gateway, config
}

func assertPlanningPolicyUnchanged(t *testing.T, o *Orchestrator, want model.Config) {
	t.Helper()
	var stored model.Config
	if _, err := o.Store.Get(context.Background(), "model_config", "w:planner", &stored); err != nil || !reflect.DeepEqual(stored, want) {
		t.Fatalf("task budget changed project policy: %#v, %v", stored, err)
	}
	for _, kind := range []string{"case_draft", "run", "attempt", "input", "network_session"} {
		rows, err := o.Store.List(context.Background(), kind, "w")
		if err != nil || len(rows) != 0 {
			t.Fatalf("failed planning created %s: %d, %v", kind, len(rows), err)
		}
	}
}

func TestPlanningTaskMaxStepsPreventsSecondFormatRequest(t *testing.T) {
	var calls atomic.Int32
	o, gateway, original := budgetPlanner(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": "not schema JSON"}}}})
	})
	_, err := o.PlanDraftWithContext(context.Background(), "w", "Create a draft", nil, nil, "", nil, nil, map[string]any{"maxSteps": 1}, nil, gateway)
	if err == nil || err.Error() != "MODEL_BUDGET_EXHAUSTED" || calls.Load() != 1 {
		t.Fatalf("format retry exceeded task budget: calls=%d, error=%v", calls.Load(), err)
	}
	assertPlanningPolicyUnchanged(t, o, original)
}

func TestPlanningTaskTokenBudgetRejectsBeforeAnyExternalRequest(t *testing.T) {
	var calls atomic.Int32
	o, gateway, original := budgetPlanner(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": "not schema JSON"}}}})
	})
	_, err := o.PlanDraftWithContext(context.Background(), "w", "Create a draft", nil, nil, "", nil, nil, map[string]any{"maxTokens": 1}, nil, gateway)
	if err == nil || err.Error() != "MODEL_BUDGET_EXHAUSTED" || calls.Load() != 0 {
		t.Fatalf("request sent beyond task token budget: calls=%d, error=%v", calls.Load(), err)
	}
	assertPlanningPolicyUnchanged(t, o, original)
}

func TestPlanningTaskWallBudgetCancelsTheActualRequest(t *testing.T) {
	var calls atomic.Int32
	entered, canceled, release := make(chan struct{}, 1), make(chan struct{}, 1), make(chan struct{})
	o, gateway, original := budgetPlanner(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		entered <- struct{}{}
		select {
		case <-r.Context().Done():
			canceled <- struct{}{}
		case <-release:
		}
	})
	defer close(release)
	// The caller allows four seconds and the project allows six. Only the task
	// budget can cancel this live request before either parent budget expires.
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	_, err := o.PlanDraftWithContext(ctx, "w", "Create a draft", nil, nil, "", nil, nil, map[string]any{"maxWallMs": 1000}, nil, gateway)
	if err == nil || err.Error() != "MODEL_REQUEST_FAILED" || ctx.Err() != nil || calls.Load() != 1 {
		t.Fatalf("task deadline did not bound the live request: calls=%d, error=%v, parent=%v", calls.Load(), err, ctx.Err())
	}
	select {
	case <-entered:
	default:
		t.Fatal("test did not reach the real HTTP request")
	}
	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("task timeout did not cancel the server request")
	}
	assertPlanningPolicyUnchanged(t, o, original)
}
