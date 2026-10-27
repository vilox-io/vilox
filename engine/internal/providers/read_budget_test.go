package providers

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
)

type nativeDeadlineTransport func(*http.Request) (*http.Response, error)

func (f nativeDeadlineTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestNativeReadKeepsTheOwningOperationDeadline(t *testing.T) {
	for _, duration := range []time.Duration{0, time.Second, 30 * time.Second} {
		t.Run(duration.String(), func(t *testing.T) {
			agent, err := NewAgent("http://127.0.0.1:37191")
			if err != nil {
				t.Fatal(err)
			}
			defer agent.Close(context.Background())
			ctx := context.Background()
			var want time.Time
			if duration != 0 {
				want = time.Now().Add(duration)
				var cancel context.CancelFunc
				ctx, cancel = context.WithDeadline(ctx, want)
				defer cancel()
			}
			calls := 0
			agent.Read.Transport = nativeDeadlineTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				deadline, ok := r.Context().Deadline()
				if !ok || (!want.IsZero() && !deadline.Equal(want)) ||
					(want.IsZero() && (time.Until(deadline) <= 0 || time.Until(deadline) > NativeReadTimeout)) {
					t.Errorf("native I/O changed the operation deadline: got %v, want %v", deadline, want)
				}
				body, _ := json.Marshal(readinessCandidate(contracts.Device{SessionID: "session"}))
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
			})
			var result contracts.NativeCandidate
			if err := agent.Call(ctx, "candidate", contracts.NativeSessionRequest{SessionID: "session"}, &result); err != nil || calls != 1 {
				t.Fatal("deadline handling retried or changed the read", err, calls)
			}
		})
	}
}
