package providers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
)

func actCommand(d contracts.Device) contracts.NativeCommand {
	return contracts.NativeCommand{ProtocolVersion: contracts.NativeProtocolVersion, RequestID: "action", SessionID: d.SessionID, Sequence: "1", Operation: "act", Params: map[string]any{
		"app": "dev.example.app", "action": map[string]any{"kind": "tap"}, "target": map[string]any{"selector": map[string]any{"id": "submit"}}, "timeoutMs": 30000,
	}}
}

func TestActUsesOneNativeRequestAndPreservesEffectSeparatelyFromVerification(t *testing.T) {
	for _, scenario := range []struct {
		effect, failure, status string
		partial                 bool
	}{
		{"applied", "", "completed", false},
		{"applied", "VERIFY_FAILED", "failed", true},
		{"applied", "CAPTURE_FAILED", "failed", true},
		{"not_applied", "AMBIGUOUS", "rejected", false},
		{"not_applied", "", "completed", false},
		{"unknown", "INJECTION_UNCONFIRMED", "interrupted", true},
	} {
		t.Run(scenario.effect+scenario.failure, func(t *testing.T) {
			d := sessionTestDevice()
			command := actCommand(d)
			outcome := contracts.NativeActResult{ActionID: command.RequestID, SessionID: d.SessionID, Effect: scenario.effect, Failure: scenario.failure, Timing: contracts.NativeActTiming{Resolve: 2, Wait: 3, Act: 4, Verify: 5}}
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.URL.Path != "/v2/act" {
					t.Error("Act was routed through another execution path", r.URL.Path)
				}
				var request contracts.NativeActRequest
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
				}
				if request.ActionID != command.RequestID || request.SessionID != command.SessionID || request.Sequence != command.Sequence || request.App != "dev.example.app" {
					t.Error("Act lost its durable admission identity", request)
				}
				_ = json.NewEncoder(w).Encode(outcome)
			}))
			defer server.Close()
			registry, _ := boundTestRegistry(t, d, server)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			reply, err := registry.Execute(ctx, d, command)
			if err != nil || reply.Status != scenario.status || reply.Partial != scenario.partial || !reflect.DeepEqual(reply.Act, &outcome) || calls.Load() != 1 {
				t.Fatal(reply, err, calls.Load())
			}
		})
	}
}

func TestActQueryRejectsForeignIdentityWithoutReplaying(t *testing.T) {
	for _, state := range []string{"running", "unknown", "finished", "wrong-action", "wrong-session"} {
		t.Run(state, func(t *testing.T) {
			d := sessionTestDevice()
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.URL.Path != "/v2/act/query" {
					t.Error("query sent an input", r.URL.Path)
				}
				value := map[string]any{"actionId": "action", "status": state}
				if state == "finished" || state == "wrong-action" || state == "wrong-session" {
					value["status"] = "finished"
					action, session := "action", d.SessionID
					if state == "wrong-action" {
						action = "foreign"
					}
					if state == "wrong-session" {
						session = "foreign"
					}
					value["result"] = contracts.NativeActResult{ActionID: action, SessionID: session, Effect: "applied"}
				}
				_ = json.NewEncoder(w).Encode(value)
			}))
			defer server.Close()
			registry, _ := boundTestRegistry(t, d, server)
			_, err := registry.QueryAct(context.Background(), d, contracts.NativeActQuery{SessionID: d.SessionID, ActionID: "action"})
			if (err != nil) != (state == "wrong-action" || state == "wrong-session") || calls.Load() != 1 {
				t.Fatal(err, calls.Load())
			}
		})
	}
}

func TestActTransportLossDoesNotResendOrAssumeAnEffect(t *testing.T) {
	d := sessionTestDevice()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		connection, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		_ = connection.Close()
	}))
	defer server.Close()
	registry, _ := boundTestRegistry(t, d, server)
	reply, err := registry.Execute(context.Background(), d, actCommand(d))
	var transport *TransportError
	if !errors.As(err, &transport) || !transport.Written || reply.Status != "" || calls.Load() != 1 {
		t.Fatal(reply, err, calls.Load())
	}
}

func TestActDeadlineConfirmsOriginalLedgerBeforeSessionRetirement(t *testing.T) {
	for _, scenario := range []string{"applied", "not_applied", "running", "foreign"} {
		t.Run(scenario, func(t *testing.T) {
			d := sessionTestDevice()
			var actions, queries atomic.Int32
			admitted := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v2/act":
					actions.Add(1)
					var request contracts.NativeActRequest
					if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
						t.Error(err)
						return
					}
					close(admitted)
					<-r.Context().Done() // The native ledger outlives this lost delivery.
				case "/v2/act/query":
					queries.Add(1)
					var request contracts.NativeActQuery
					if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
						t.Error(err)
						return
					}
					if request.ActionID != "action" || request.SessionID != d.SessionID {
						t.Error("queried a different action", request)
					}
					result := contracts.NativeActQueryResult{ActionID: request.ActionID, Status: "finished", Result: contracts.NativeActResult{ActionID: request.ActionID, SessionID: request.SessionID, Effect: "not_applied", Failure: "TIMEOUT"}}
					if scenario == "applied" {
						result.Result.Effect = "applied"
						result.Result.Failure = ""
					}
					if scenario == "running" {
						result.Status = "running"
						result.Result = contracts.NativeActResult{}
					}
					if scenario == "foreign" {
						result.Result.SessionID = "other-session"
					}
					_ = json.NewEncoder(w).Encode(result)
				default:
					t.Error("unexpected mutation", r.URL.Path)
				}
			}))
			defer server.Close()
			registry, _ := boundTestRegistry(t, d, server)
			ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
			defer cancel()
			reply, err := registry.Execute(ctx, d, actCommand(d))
			select {
			case <-admitted:
			default:
				t.Fatal("request never reached native peer")
			}
			if actions.Load() != 1 || queries.Load() != 1 {
				t.Fatal("did not read exactly the original action", actions.Load(), queries.Load())
			}
			switch scenario {
			case "applied":
				if err != nil || reply.Status != "completed" || reply.Act == nil || reply.Act.Effect != "applied" {
					t.Fatal(reply, err)
				}
			case "not_applied":
				if err != nil || reply.Status != "rejected" || reply.Act == nil || reply.Act.Effect != "not_applied" {
					t.Fatal(reply, err)
				}
			default:
				var transport *TransportError
				if !errors.As(err, &transport) || !transport.Written || reply.Status != "" {
					t.Fatal("unverified ledger became a settlement", reply, err)
				}
			}
		})
	}
}

func TestActWireBudgetUsesRemainingDeadlineWithoutExtendingAuthoredTimeout(t *testing.T) {
	for _, scenario := range []string{"unbounded", "authored-first", "caller-first"} {
		t.Run(scenario, func(t *testing.T) {
			d := sessionTestDevice()
			command := actCommand(d)
			original, _ := json.Marshal(command.Params)
			var wireTimeout atomic.Int64
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request contracts.NativeActRequest
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
				}
				wireTimeout.Store(request.TimeoutMs)
				_ = json.NewEncoder(w).Encode(contracts.NativeActResult{ActionID: request.ActionID, SessionID: request.SessionID, Effect: "applied"})
			}))
			defer server.Close()
			registry, _ := boundTestRegistry(t, d, server)
			ctx := context.Background()
			deadline := time.Now().Add(time.Hour)
			if scenario == "caller-first" {
				deadline = time.Now().Add(10 * time.Second)
			}
			if scenario != "unbounded" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithDeadline(ctx, deadline)
				defer cancel()
			}
			before := time.Now()
			reply, err := registry.Execute(ctx, d, command)
			after := time.Now()
			if err != nil || reply.Status != "completed" {
				t.Fatal(reply, err)
			}
			got := wireTimeout.Load()
			if scenario == "caller-first" {
				if got < deadline.Sub(after).Milliseconds() || got > deadline.Sub(before).Milliseconds() || got >= 30000 {
					t.Fatal("wire Act regained time already consumed by the caller", got, deadline, before, after)
				}
			} else if got != 30000 {
				t.Fatal("later or absent caller deadline changed the explicit timeout", got)
			}
			retained, _ := json.Marshal(command.Params)
			if string(retained) != string(original) {
				t.Fatal("wire budget changed the authored request", string(original), string(retained))
			}
		})
	}
}

// A deadline can be visible before its cancellation signal is delivered. This
// context makes that interval deterministic, including the final partial ms.
type actDeadlineWithoutSignal struct {
	context.Context
	deadline time.Time
}

func (c actDeadlineWithoutSignal) Deadline() (time.Time, bool) { return c.deadline, true }

func TestActExpiredOrUnrepresentableRemainingBudgetNeverWrites(t *testing.T) {
	for _, scenario := range []string{"expired", "cancelled", "partial-millisecond"} {
		t.Run(scenario, func(t *testing.T) {
			d := sessionTestDevice()
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
			defer server.Close()
			registry, _ := boundTestRegistry(t, d, server)
			ctx := context.Background()
			want := context.DeadlineExceeded
			switch scenario {
			case "expired":
				var cancel context.CancelFunc
				ctx, cancel = context.WithDeadline(ctx, time.Now().Add(-time.Second))
				defer cancel()
			case "cancelled":
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
				want = context.Canceled
			case "partial-millisecond":
				ctx = actDeadlineWithoutSignal{Context: ctx, deadline: time.Now().Add(999 * time.Microsecond)}
			}
			reply, err := registry.Execute(ctx, d, actCommand(d))
			var transport *TransportError
			if !errors.As(err, &transport) || transport.Written || !errors.Is(err, want) || reply.Status != "" || calls.Load() != 0 {
				t.Fatal("expired Act entered the transport", reply, err, calls.Load())
			}
		})
	}
}
