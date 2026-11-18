package model

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
)

func TestModelRequestUserAgent(t *testing.T) {
	g, workspace := setupModel(t)
	for _, tt := range []struct {
		name    string
		headers map[string]string
		wantUA  string
	}{
		{name: "default", wantUA: "Vilox"},
		{name: "connection override", headers: map[string]string{"user-agent": "CustomClient/1.0"}, wantUA: "CustomClient/1.0"},
		{name: "explicitly omitted", headers: map[string]string{"User-Agent": ""}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if got := r.UserAgent(); got != tt.wantUA {
					t.Errorf("provider received User-Agent %q; want %q", got, tt.wantUA)
				}
				_, _ = w.Write([]byte(`{}`))
			}))
			defer server.Close()
			config := boundaryConfig(workspace, server.URL)
			config.Headers = tt.headers
			if _, err := g.postJSON(t.Context(), config, map[string]string{"model": "fixture"}, 1024); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestGenerationHasNoApplicationBudgetsOrBilling(t *testing.T) {
	g, workspace := setupModel(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]json.RawMessage
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("invalid request")
		}
		if body["max_tokens"] != nil || body["max_completion_tokens"] != nil {
			t.Error("application output limit sent")
		}
		calls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{"model": "actual", "choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"content": `{"value":null,"publicExplanation":"done","evidenceRefs":[]}`}}}})
	}))
	defer server.Close()
	config := boundaryConfig(workspace, server.URL)
	session := &Session{Started: time.Now().Add(-24 * time.Hour)}
	for range 201 {
		if _, err := g.Generate(context.Background(), workspace, "attempt", config, session, "AgentQuery", nil, "goal"); err != nil {
			t.Fatal(err)
		}
	}
	client, err := g.httpClient(config, false)
	if err != nil || client.Timeout != 0 || calls.Load() != 201 || session.Calls != 201 {
		t.Fatal(err, calls.Load(), session)
	}
}

func TestRemovedModelBudgetsAreNotAcceptedAsConfigurationOrTaskOptions(t *testing.T) {
	g, workspace := setupModel(t)
	config := storedConfiguration(workspace, "primary")
	data, _ := json.Marshal(config)
	var connection map[string]any
	_ = json.Unmarshal(data, &connection)
	connection["budget"] = map[string]any{"maxCalls": 1}
	if _, err := g.Configure(context.Background(), workspace, map[string]any{"expectedRevision": 0, "connections": []any{connection}, "bindings": map[string]string{}}); err == nil {
		t.Fatal("removed configuration contract accepted")
	}
	for _, method := range []string{"explore.start", "verification.submit"} {
		if err := contracts.Validate("method:"+method, map[string]any{"goal": "goal", "deviceIds": []string{"device"}, "budget": map[string]any{}}); err == nil {
			t.Fatal("removed task option accepted", method)
		}
	}
}

func TestAnthropicUsesProviderCapacityAndSharesDiscoveryAcrossConcurrentCalls(t *testing.T) {
	g, workspace := setupModel(t)
	var discoveries, messages atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-key" || r.Header.Get("x-api-key") != "" || r.Header.Get("anthropic-version") == "" {
			t.Error("Anthropic headers absent")
		}
		if r.Method == http.MethodGet && r.URL.Path == "/v1/models/provider-model" {
			discoveries.Add(1)
			_, _ = w.Write([]byte(`{"id":"provider-model","max_tokens":123456}`))
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/messages" {
			t.Error("unexpected provider route", r.Method, r.URL)
			w.WriteHeader(404)
			return
		}
		var body struct {
			MaxTokens int64 `json:"max_tokens"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || body.MaxTokens != 123456 {
			t.Error("provider capacity was replaced with an application limit", body)
		}
		messages.Add(1)
		_, _ = w.Write([]byte(`{"model":"actual-model","stop_reason":"end_turn","content":[{"type":"text","text":"{\"value\":null,\"publicExplanation\":\"done\",\"evidenceRefs\":[]}"}]}`))
	}))
	defer server.Close()
	c := boundaryConfig(workspace, server.URL+"/v1/messages")
	c.Protocol, c.Model, c.APIKey = "anthropic-messages", "provider-model", "fixture-key"
	var group sync.WaitGroup
	for range 8 {
		group.Add(1)
		go func() {
			defer group.Done()
			if err := decide(g, workspace, c, nil, "goal"); err != nil {
				t.Error(err)
			}
		}()
	}
	group.Wait()
	if discoveries.Load() != 1 || messages.Load() != 8 {
		t.Fatal(discoveries.Load(), messages.Load())
	}
	g.retireClients(workspace)
	if err := decide(g, workspace, c, nil, "after settings replacement"); err != nil || discoveries.Load() != 2 {
		t.Fatal(err, discoveries.Load())
	}
}

func TestAnthropicMissingCapacityDoesNotInventAnOutputLimitOrSendAMessage(t *testing.T) {
	g, workspace := setupModel(t)
	var messages atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			messages.Add(1)
		}
		_, _ = w.Write([]byte(`{"id":"provider-model"}`))
	}))
	defer server.Close()
	c := boundaryConfig(workspace, server.URL+"/v1/messages")
	c.Protocol = "anthropic-messages"
	if err := decide(g, workspace, c, nil, "goal"); err == nil || err.Error() != "MODEL_METADATA_OUTPUT_CAPACITY_REQUIRED" || messages.Load() != 0 {
		t.Fatal(err, messages.Load())
	}
}

func TestSharedProviderDiscoveryDoesNotShareCallerCancellation(t *testing.T) {
	g, workspace := setupModel(t)
	entered, release, retired := make(chan struct{}), make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		select {
		case <-r.Context().Done():
			close(retired)
		case <-release:
			_, _ = w.Write([]byte(`{"id":"provider-model","max_tokens":123456}`))
		}
	}))
	defer server.Close()
	var releaseOnce sync.Once
	complete := func() { releaseOnce.Do(func() { close(release) }) }
	defer complete()
	c := boundaryConfig(workspace, server.URL+"/v1/messages")
	c.Protocol = "anthropic-messages"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	firstCtx, cancelFirst := context.WithCancel(ctx)
	defer cancelFirst()
	first, second := make(chan error, 1), make(chan error, 1)
	go func() { _, err := g.anthropicMaxTokens(firstCtx, c); first <- err }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("discovery did not start")
	}
	go func() {
		value, err := g.anthropicMaxTokens(ctx, c)
		if err == nil && value != 123456 {
			err = errors.New("wrong provider capacity")
		}
		second <- err
	}()
	for {
		g.clientsMu.Lock()
		readers := 0
		for _, info := range g.models {
			readers = info.waiters
		}
		g.clientsMu.Unlock()
		if readers == 2 {
			break
		}
		if ctx.Err() != nil {
			t.Fatal("second caller did not join discovery")
		}
		runtime.Gosched()
	}
	cancelFirst()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	select {
	case <-retired:
		t.Fatal("canceling one caller canceled a different device's read")
	default:
	}
	complete()
	select {
	case err := <-second:
		if err != nil {
			t.Fatal("remaining caller lost its provider read", err)
		}
	case <-ctx.Done():
		t.Fatal("remaining caller did not receive the shared result")
	}
}

func TestQualificationContextForbidsGenerationAndDecisionNetworkCalls(t *testing.T) {
	g, workspace := setupModel(t)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1); w.WriteHeader(500) }))
	defer server.Close()
	ctx := WithoutInference(context.Background())
	for _, protocol := range []string{"openai-responses", "chat-completions", "anthropic-messages", "openai-decisions", "typesafe-systemone"} {
		c := boundaryConfig(workspace, server.URL+"/v1/messages")
		c.Protocol = protocol
		var err error
		if supports(protocol, GenerateCapability) {
			_, err = g.Generate(ctx, workspace, "qualification", c, &Session{}, "AgentQuery", nil, "read current state")
		} else {
			_, err = g.Decide(ctx, workspace, "qualification", c, &Session{}, decisionFixture())
		}
		if err == nil || err.Error() != "MODEL_CALLS_FORBIDDEN" {
			t.Fatal(protocol, err)
		}
	}
	if requests.Load() != 0 {
		t.Fatal("qualification reached a model service", requests.Load())
	}
}
