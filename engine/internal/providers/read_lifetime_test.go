package providers

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestReadLifetimeDeclarationDoesNotAlterInputOrControl(t *testing.T) {
	for _, method := range []string{"observe", "app-context", "input", "hello", "fence", "journal"} {
		t.Run(method, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				want := ""
				if method == "observe" || method == "app-context" {
					want = "connection"
				}
				if got := r.Header.Get("X-Vilox-Read-Lifetime"); got != want {
					t.Errorf("read lifetime %q, want %q", got, want)
				}
				_, _ = io.Copy(io.Discard, r.Body)
				_, _ = io.WriteString(w, `{"result":"original"}`)
			}))
			defer server.Close()
			agent, err := NewAgent(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer agent.Close(context.Background())
			var result map[string]any
			if err := agent.Call(context.Background(), method, map[string]any{}, &result); err != nil || result["result"] != "original" {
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
					_, _ = io.WriteString(w, `{}`)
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
