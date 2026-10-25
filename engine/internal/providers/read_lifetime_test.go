package providers

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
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

func TestReadLifetimeDeclarationDoesNotAlterInputOrControl(t *testing.T) {
	for _, method := range []string{"observe", "candidate", "app-context", "execute", "hello", "session/status", "session/stop", "session/open"} {
		t.Run(method, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				want := ""
				if method == "observe" || method == "candidate" || method == "app-context" {
					want = "connection"
				}
				if got := r.Header.Get("X-Vilox-Read-Lifetime"); got != want {
					t.Errorf("read lifetime %q, want %q", got, want)
				}
				_, _ = io.Copy(io.Discard, r.Body)
				json.NewEncoder(w).Encode(lifetimeResponse(method))
			}))
			defer server.Close()
			agent, err := NewAgent(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer agent.Close(context.Background())
			var result map[string]any
			encoded, _ := json.Marshal(lifetimeResponse(method))
			var expected map[string]any
			decoder := json.NewDecoder(bytes.NewReader(encoded))
			decoder.UseNumber()
			_ = decoder.Decode(&expected)
			if err := agent.Call(context.Background(), method, map[string]any{}, &result); err != nil || !reflect.DeepEqual(result, expected) {
				t.Fatal("response semantics changed", result, err)
			}
		})
	}
}

// Exercise the actual Agent/HTTP cancellation path, rather than just inspecting
// a constructed request. The Swift TCP harness separately verifies that the
// declared connection FIN skips queued reads without cancelling admitted input.
func TestDeclaredReadCancellationClosesOnlyItsRequest(t *testing.T) {
	for _, method := range []string{"observe", "app-context"} {
		t.Run(method, func(t *testing.T) {
			entered, disconnected := make(chan struct{}), make(chan struct{})
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) > 1 {
					w.Header().Set("Content-Type", "application/json")
					json.NewEncoder(w).Encode(lifetimeResponse(method))
					return
				}
				if r.Header.Get("X-Vilox-Read-Lifetime") != "connection" {
					t.Error("actual read did not declare its connection lifetime")
				}
				_, _ = io.Copy(io.Discard, r.Body)
				close(entered)
				<-r.Context().Done()
				close(disconnected)
			}))
			defer server.Close()
			agent, err := NewAgent(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer agent.Close(context.Background())
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			finished := make(chan error, 1)
			go func() { finished <- agent.Call(ctx, method, map[string]any{}, &map[string]any{}) }()
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("read did not reach server")
			}
			cancel()
			select {
			case err := <-finished:
				if !errors.Is(err, context.Canceled) {
					t.Fatal("cancellation cause lost", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("cancelled read did not return")
			}
			select {
			case <-disconnected:
			case <-time.After(5 * time.Second):
				t.Fatal("cancelled HTTP stream left open")
			}
			if err := agent.Call(context.Background(), method, map[string]any{}, &map[string]any{}); err != nil {
				t.Fatal("one cancelled read closed the device binding", err)
			}
			if calls.Load() != 2 {
				t.Fatal("read was retried or fresh connection was lost", calls.Load())
			}
		})
	}
}

func lifetimeResponse(method string) any {
	switch method {
	case "candidate":
		return readinessCandidate(contracts.Device{SessionID: "session"})
	case "app-context":
		return contracts.NativeAppContext{DeviceID: "device", SessionID: "session", AppContext: "dev.vilox.demo"}
	case "execute":
		return contracts.NativeExecutionReply{RequestID: "request", SessionID: "session", Status: "completed"}
	case "hello", "session/open":
		return contracts.NativeHello{ProtocolVersion: contracts.NativeProtocolVersion, DeviceID: "device", Platform: "ios", Session: contracts.NativeExecutionStatus{SessionID: "session", State: "idle"}, Capabilities: map[string]contracts.Capability{}}
	case "session/status":
		return contracts.NativeExecutionStatus{SessionID: "session", State: "idle"}
	case "session/stop":
		return contracts.NativeSessionStopResult{SessionID: "session", State: "stopped"}
	default:
		return map[string]any{"result": "original"}
	}
}
