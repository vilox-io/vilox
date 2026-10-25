package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/model"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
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
func protocolPlanner(t *testing.T, handler http.HandlerFunc) (*Orchestrator, *model.Gateway, model.Config) {
	t.Helper()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	workspace := contracts.Workspace{WorkspaceID: "w", Root: t.TempDir(), Policy: map[string]any{}, Evidence: map[string]any{}}
	if err := db.Put(context.Background(), "workspace", "w", "w", workspace); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	gateway := model.New(db, ev)
	config, err := configureModelConnection(context.Background(), gateway, "w", model.Config{ConnectionID: "generate", Protocol: "chat-completions", Provider: "local", Endpoint: server.URL + "/v1/chat/completions", Model: "planning-protocol-fixture"}, "generate")
	if err != nil {
		t.Fatal(err)
	}
	return &Orchestrator{Store: db, Evidence: ev}, gateway, config
}

func assertPlanningPolicyUnchanged(t *testing.T, o *Orchestrator, want model.Config) {
	t.Helper()
	settings, err := (&model.Gateway{Store: o.Store}).Configuration(context.Background(), "w")
	if err != nil || len(settings.Connections) != 1 || !reflect.DeepEqual(settings.Connections[0], want) {
		t.Fatalf("planning changed model connections: %#v, %v", settings, err)
	}
	for _, kind := range []string{"case_draft", "run", "attempt", "input", "network_session"} {
		rows, err := o.Store.List(context.Background(), kind, "w")
		if err != nil || len(rows) != 0 {
			t.Fatalf("failed planning created %s: %d, %v", kind, len(rows), err)
		}
	}
}

func TestPlanningInvalidOutputIsNotRetried(t *testing.T) {
	var calls atomic.Int32
	o, gateway, original := protocolPlanner(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": "not schema JSON"}}}})
	})
	_, err := o.PlanDraftWithContext(context.Background(), "w", "Create a draft", nil, nil, "", nil, nil, gateway)
	if err == nil || err.Error() != "MODEL_OUTPUT_INVALID" || calls.Load() != 1 {
		t.Fatal(calls.Load(), err)
	}
	assertPlanningPolicyUnchanged(t, o, original)
}

func TestPlanningCancellationReachesTheActualProviderRequest(t *testing.T) {
	entered, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	o, gateway, original := protocolPlanner(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		close(entered)
		select {
		case <-r.Context().Done():
			close(canceled)
		case <-release:
		}
	})
	defer close(release)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := o.PlanDraftWithContext(ctx, "w", "Create a draft", nil, nil, "", nil, nil, gateway)
		result <- err
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("provider request did not start")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("canceled planner did not stop")
	}
	select {
	case <-canceled:
	case <-time.After(5 * time.Second):
		t.Fatal("provider request was not canceled")
	}
	assertPlanningPolicyUnchanged(t, o, original)
}
