package providers

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestSessionStopTransportIndependentOfBlockedExecutionAndReads(t *testing.T) {
	block := make(chan struct{})
	started := make(chan string, 3)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/execute" || r.URL.Path == "/v2/observe" {
			started <- r.URL.Path
			<-block
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v2/execute":
			json.NewEncoder(w).Encode(contracts.NativeExecutionReply{RequestID: "request", SessionID: "session", Status: "completed"})
		case "/v2/session/stop":
			json.NewEncoder(w).Encode(contracts.NativeSessionStopResult{SessionID: "session", State: "stopping"})
		default:
			w.Write([]byte(`{}`))
		}
	}))
	defer server.Close()
	agent, e := NewAgent(server.URL)
	if e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	for _, operation := range []string{"execute", "observe", "observe"} {
		wg.Add(1)
		go func(op string) {
			defer wg.Done()
			var result map[string]any
			_ = agent.Call(context.Background(), op, map[string]any{}, &result)
		}(operation)
	}
	for i := 0; i < 3; i++ {
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			close(block)
			t.Fatal("blocked lanes did not start")
		}
	}
	var result map[string]any
	controlDone := make(chan error, 1)
	go func() {
		controlDone <- agent.Call(context.Background(), "session/stop", map[string]any{"sessionId": "session"}, &result)
	}()
	select {
	case e = <-controlDone:
		if e != nil {
			close(block)
			t.Fatal("session stop failed while SDK lanes blocked", e)
		}
	case <-time.After(2 * time.Second):
		close(block)
		t.Fatal("session stop queued behind blocked IO")
	}
	close(block)
	wg.Wait()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if e = agent.Close(ctx); e != nil {
		t.Fatal(e)
	}
	e = agent.Call(ctx, "session/status", map[string]any{}, &result)
	var failure *TransportError
	if !errors.As(e, &failure) || failure.Written || failure.Cause == nil || failure.Cause.Error() != "NATIVE_BINDING_CLOSED" {
		t.Fatal("closed binding lost its not-written fact", e)
	}
}
