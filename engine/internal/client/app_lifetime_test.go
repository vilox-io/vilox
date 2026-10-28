package client

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestAppReceiptRPCPreservesEngineOperationAndCallerLifetime(t *testing.T) {
	for _, method := range []string{"device.app.install", "device.app.uninstall", "device.app.launch", "device.app.terminate", "device.app.open-url", "device.app.recovery.execute"} {
		for _, budget := range []time.Duration{0, 5 * time.Minute, 50 * time.Millisecond} {
			t.Run(method+"/"+budget.String(), func(t *testing.T) {
				ctx := context.Background()
				if budget != 0 {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, budget)
					defer cancel()
				}
				deadline, bounded := ctx.Deadline()
				calls := 0
				c := New("unused", "isolated-token")
				c.HTTP.Transport = deadlineTransport(func(r *http.Request) (*http.Response, error) {
					calls++
					actual, ok := r.Context().Deadline()
					if ok != bounded || ok && actual != deadline {
						t.Fatal("RPC imposed an independent installation deadline", actual, deadline)
					}
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"result":{"state":"settled_ok"}}`)), Header: make(http.Header)}, nil
				})
				result, err := c.Call(ctx, method, "", map[string]any{})
				if err != nil || string(result) != `{"state":"settled_ok"}` || calls != 1 {
					t.Fatal("completion lost or mutation repeated", string(result), err, calls)
				}
			})
		}
		ctx, cancel := context.WithCancel(context.Background())
		operation, close := WithRPCBudget(ctx, method)
		cancel()
		if operation.Err() != context.Canceled {
			t.Fatal("App receipt RPC ignored caller cancellation", method)
		}
		close()
	}
}
