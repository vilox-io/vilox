package client

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEventChannelOutlivesRPCBudgetAndClosesWithCaller(t *testing.T) {
	directory, err := os.MkdirTemp("", "vilox-events-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(directory)
	socket := filepath.Join(directory, "h.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/events" || r.Header.Get("Authorization") != "Bearer isolated-token" {
			http.Error(w, "denied", 403)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, ": ready\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-time.After(50 * time.Millisecond):
		case <-r.Context().Done():
			return
		}
		fmt.Fprint(w, "data: {\"seq\":\"1\"}\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})}
	go server.Serve(listener)
	defer server.Close()
	c := New(socket, "isolated-token")
	c.HTTP.Timeout = 5 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	response, err := c.OpenEvents(ctx, "workspace=isolated&after=0", "")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	first := make([]byte, len(": ready\n\n"))
	if _, err = io.ReadFull(response.Body, first); err != nil {
		t.Fatal(err)
	}
	second := make([]byte, len("data: {\"seq\":\"1\"}\n\n"))
	if _, err = io.ReadFull(response.Body, second); err != nil || !strings.Contains(string(second), "seq") {
		t.Fatal(string(second), err)
	}
	cancel()
	if _, err = response.Body.Read(make([]byte, 1)); err == nil {
		t.Fatal("cancelled event channel remained readable")
	}
}

func TestRPCAllowsNativePreparationToReturnItsDurableResult(t *testing.T) {
	directory, err := os.MkdirTemp("", "vilox-preparation-rpc-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(directory)
	socket := filepath.Join(directory, "h.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The previous 5-second response-header cutoff cancelled a successful setup
		// while its owned platform operation was still producing a durable receipt.
		select {
		case <-time.After(5100 * time.Millisecond):
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"result":{"state":"completed"}}`)
	})}
	go server.Serve(listener)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	result, err := New(socket, "scoped-token").Call(ctx, "device.prepare", "w", map[string]any{"deviceId": "d"})
	if err != nil || !strings.Contains(string(result), "completed") {
		t.Fatal("client discarded slow durable native result", string(result), err)
	}
}

type deadlineTransport func(*http.Request) (*http.Response, error)

func (f deadlineTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestPreparationAndRecoveryPreservePlatformAndCallerDeadlines(t *testing.T) {
	for _, method := range []string{"device.prepare", "device.resetExecution", "device.list"} {
		for _, callerBudget := range []time.Duration{0, 50 * time.Millisecond} {
			t.Run(fmt.Sprintf("%s/%s", method, callerBudget), func(t *testing.T) {
				ctx := context.Background()
				if callerBudget != 0 {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, callerBudget)
					defer cancel()
				}
				client := New("unused", "isolated-token")
				client.HTTP.Transport = deadlineTransport(func(r *http.Request) (*http.Response, error) {
					deadline, ok := r.Context().Deadline()
					if !ok {
						t.Fatal("RPC has no bounded lifetime")
					}
					remaining := time.Until(deadline)
					if callerBudget != 0 {
						if remaining > callerBudget {
							t.Fatal("platform budget extended caller cancellation")
						}
					} else if method == "device.list" {
						if remaining > 2*time.Minute {
							t.Fatal("ordinary read received a native installation budget")
						}
					} else if remaining < 10*time.Minute {
						t.Fatal("RPC would cancel before two five-minute native installation receipts")
					}
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"result":{"state":"completed"}}`)), Header: make(http.Header)}, nil
				})
				if _, err := client.Call(ctx, method, "w", map[string]any{}); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func TestModelAndAttemptCallsRetainTheirCallerLifetime(t *testing.T) {
	for _, method := range []string{"case.planDraft", "verification.submit", "model.review", "attempt.op"} {
		ctx, cancel := WithRPCBudget(context.Background(), method)
		if _, bounded := ctx.Deadline(); bounded {
			t.Fatal("model operation acquired a hidden RPC deadline", method)
		}
		cancel()
		caller, finish := context.WithCancel(context.Background())
		ctx, cancel = WithRPCBudget(caller, method)
		finish()
		if ctx.Err() != context.Canceled {
			t.Fatal("model operation lost caller cancellation", method, ctx.Err())
		}
		cancel()
	}
}
