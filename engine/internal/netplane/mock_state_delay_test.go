package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"
)

func delayedFiniteSession(t *testing.T, n *Netplane, outcome string, delay int64) Session {
	t.Helper()
	rule := sequenceRule("", outcome)
	rule.DelayMs = delay
	rule.State.Sequence = rule.State.Sequence[:1]
	s, err := n.Open(context.Background(), Session{WorkspaceID: "w", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{rule}})
	if err != nil {
		t.Fatal(err)
	}
	if status, body, err := stateRequest(s, "http://mock.invalid/first"); err != nil || status != 200 || body != "first" {
		t.Fatal(status, body, err)
	}
	return s
}

func TestMockStateExhaustionPreservesParentDelayBeforeEitherEffect(t *testing.T) {
	for _, outcome := range []string{"passThrough", "failClosed"} {
		t.Run(outcome, func(t *testing.T) {
			n := setupNet(t)
			const delay = 120
			received := make(chan time.Time, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { received <- time.Now(); io.WriteString(w, "upstream") }))
			defer server.Close()
			s := delayedFiniteSession(t, n, outcome, delay)
			start := time.Now()
			status, body, err := stateRequest(s, server.URL)
			if err != nil {
				t.Fatal(err)
			}
			if elapsed := time.Since(start); elapsed < delay*time.Millisecond {
				t.Fatal("exhaustion bypassed rule delay", outcome, elapsed)
			}
			if outcome == "passThrough" {
				if status != 200 || body != "upstream" {
					t.Fatal(status, body)
				}
				if sent := <-received; sent.Sub(start) < delay*time.Millisecond {
					t.Fatal("upstream effect preceded rule delay", sent.Sub(start))
				}
			} else {
				if status != 503 {
					t.Fatal(status, body)
				}
				select {
				case <-received:
					t.Fatal("failClosed reached origin")
				default:
				}
			}
			rows, err := n.DB.List(context.Background(), "network_mock_allocation", "w")
			if err != nil || len(rows) != 2 {
				t.Fatal(len(rows), err)
			}
			found := false
			for _, raw := range rows {
				var decision contracts.NetworkMockDecision
				if err = json.Unmarshal(raw, &decision); err != nil {
					t.Fatal(err)
				}
				if decision.Ordinal == "2" {
					found = true
					if decision.Outcome != outcome || !decision.Exhausted || decision.RuleID != "sequence" || decision.BindingID != s.BindingID {
						t.Fatal(decision)
					}
				}
			}
			if !found {
				t.Fatal("original exhaustion decision missing")
			}
		})
	}
}

func TestMockStateExhaustionCanceledDuringDelayKeepsOrdinalWithoutEffect(t *testing.T) {
	for _, outcome := range []string{"passThrough", "failClosed"} {
		t.Run(outcome, func(t *testing.T) {
			n := setupNet(t)
			var dispatched atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { dispatched.Add(1); io.WriteString(w, "upstream") }))
			defer server.Close()
			// The same finite rule is used throughout; cancellation is triggered by its
			// durable allocation, not by a timing guess before request admission.
			s := delayedFiniteSession(t, n, outcome, 300)
			proxy, _ := url.Parse("http://" + s.Address)
			transport := &http.Transport{Proxy: http.ProxyURL(proxy)}
			defer transport.CloseIdleConnections()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			req, _ := http.NewRequestWithContext(ctx, "GET", server.URL, nil)
			done := make(chan error, 1)
			go func() {
				response, err := (&http.Client{Transport: transport}).Do(req)
				if response != nil {
					io.Copy(io.Discard, response.Body)
					response.Body.Close()
				}
				done <- err
			}()
			deadline := time.Now().Add(3 * time.Second)
			for {
				state, err := n.MockState(context.Background(), "w", s.MockStates[0].StateRef, "1")
				if err != nil {
					t.Fatal(err)
				}
				if state.Generation.Allocated == "2" {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("allocation was not durable")
				}
				time.Sleep(time.Millisecond)
			}
			cancel()
			if err := <-done; err == nil {
				t.Fatal("exhausted response completed before cancellation")
			}
			n.mu.Lock()
			binding := n.listeners[s.SessionID].current
			n.mu.Unlock()
			for binding.Active.Load() != 0 {
				if time.Now().After(deadline) {
					t.Fatal("cancelled handler did not retire")
				}
				time.Sleep(time.Millisecond)
			}
			state, err := n.MockState(context.Background(), "w", s.MockStates[0].StateRef, "1")
			if err != nil || state.Generation.Allocated != "2" || dispatched.Load() != 0 {
				t.Fatal("cancel changed allocation or dispatched effect", state, dispatched.Load(), err)
			}
			flows, err := n.BindingFlows(context.Background(), "w", s.BindingID)
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, flow := range flows {
				if flow.MockState != nil && flow.MockState.Ordinal == "2" {
					found = true
					if flow.RuleID != "sequence" || flow.MockState.Outcome != outcome || !flow.MockState.Exhausted || flow.Lifecycle != "interrupted" {
						t.Fatal(flow)
					}
				}
			}
			if !found {
				t.Fatal("original cancelled decision absent from flow")
			}
		})
	}
}
