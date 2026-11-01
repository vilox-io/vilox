package netplane

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
)

func observeCandidate(ctx context.Context, n *Netplane, binding string, q contracts.AttemptNetObserveParams) (contracts.NetworkRequestObservation, error) {
	for {
		result, err := n.ObserveAttempt(ctx, "w", binding, q)
		if err != nil || len(result.Requests) > 0 {
			return result, err
		}
		q.AfterSeq = networkNumber(result.AfterSeq)
	}
}

func TestAttemptObserveUsesCompletedRawBodyEventsAndIndependentCursors(t *testing.T) {
	n := setupNet(t)
	responseGate := make(chan struct{})
	var releaseOnce sync.Once
	releaseResponse := func() { releaseOnce.Do(func() { close(responseGate) }) }
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			return
		}
		select {
		case <-responseGate:
		case <-r.Context().Done():
			return
		}
		_, _ = io.WriteString(w, "accepted")
	}))
	defer upstream.Close()
	defer releaseResponse()
	session, binding := scopedAttempt(t, n, "observe-device", "observe-run", "observe-attempt", nil)
	_, other := scopedAttempt(t, n, "other-device", "other-run", "other-attempt", nil)
	client := proxyClient(t, session)
	t.Cleanup(client.CloseIdleConnections)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	source, writer := io.Pipe()
	defer source.Close()
	defer writer.Close()
	request, err := http.NewRequestWithContext(ctx, "POST", upstream.URL+"/observe?x=one&x=two", source)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Original", "present")
	response := make(chan error, 1)
	go func() {
		r, err := client.Do(request)
		if err == nil {
			_, err = io.Copy(io.Discard, r.Body)
			err = errors.Join(err, r.Body.Close())
		}
		response <- err
	}()
	match := contracts.NetworkRequestMatch{Path: "/observe"}
	initial, err := n.ObserveAttempt(ctx, "w", binding.BindingID, contracts.AttemptNetObserveParams{Match: match})
	if err != nil || !initial.Complete || len(initial.Requests) != 0 || initial.AfterSeq == 0 || len(initial.PendingFlowIDs) != 1 || len(initial.ResolvedFlowIDs) != 0 {
		t.Fatal("unfinished upload produced a body candidate or permanent capture loss", initial, err)
	}
	waiting := make(chan contracts.NetworkRequestObservation, 1)
	waitError := make(chan error, 1)
	go func() {
		value, err := observeCandidate(ctx, n, binding.BindingID, contracts.AttemptNetObserveParams{Match: match, AfterSeq: networkNumber(initial.AfterSeq)})
		waiting <- value
		waitError <- err
	}()
	select {
	case value := <-waiting:
		t.Fatal("partial body was delivered", value)
	default:
	}
	body := []byte(`{"event":"uploaded","n":9007199254740993}`)
	if _, err := writer.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	value := <-waiting
	if err := <-waitError; err != nil {
		t.Fatal(err)
	}
	if len(value.Requests) != 1 || !value.Complete || value.AfterSeq <= initial.AfterSeq {
		t.Fatal(value)
	}
	got := value.Requests[0]
	if len(value.PendingFlowIDs) != 0 || !reflect.DeepEqual(value.ResolvedFlowIDs, []string{got.Flow.FlowID}) || initial.PendingFlowIDs[0] != got.Flow.FlowID {
		t.Fatal("complete upload did not resolve this consumer's pending flow", initial, value)
	}
	if !got.Flow.RequestComplete || got.Flow.Lifecycle != "open" || got.Flow.AppIdentity == "verified" || got.Flow.SourceLevel == "target-app" || got.BodyBase64 != base64.StdEncoding.EncodeToString(body) || got.Decoded != nil || len(got.EvidenceRefs) < 2 {
		t.Fatal("observation changed raw facts or claimed target-app attribution", got)
	}
	if !reflect.DeepEqual(got.Query["x"], []string{"one", "two"}) || len(got.Headers["X-Original"]) != 1 {
		t.Fatal(got)
	}
	var original contracts.Flow
	if _, err := n.DB.GetInWorkspace(ctx, "flow", got.Flow.FlowID, "w", &original); err != nil {
		t.Fatal(err)
	}
	if original.RequestHash != digest.Hash(body) {
		t.Fatal(original)
	}
	raw, _, release, err := n.Evidence.ReadOwned(ctx, original.RequestBodyRef, "w")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(raw, body) {
		release()
		t.Fatal("raw producer evidence differs", raw)
	}
	release()
	// A second consumer with the same cursor gets its own candidate. The first
	// consumer did not mutate a global seen set or consume a shared queue.
	again, err := n.ObserveAttempt(ctx, "w", binding.BindingID, contracts.AttemptNetObserveParams{Match: match, AfterSeq: networkNumber(initial.AfterSeq), TimeoutMs: networkNumber(0)})
	if err != nil || len(again.Requests) != 1 || again.Requests[0].Flow.FlowID != got.Flow.FlowID {
		t.Fatal(again, err)
	}
	isolated, err := n.ObserveAttempt(ctx, "w", other.BindingID, contracts.AttemptNetObserveParams{Match: match, TimeoutMs: networkNumber(0)})
	if err != nil || !isolated.Complete || len(isolated.Requests) != 0 {
		t.Fatal("other attempt leaked", isolated, err)
	}
	releaseResponse()
	if err := <-response; err != nil {
		t.Fatal(err)
	}
	for cursor := value.AfterSeq; ; {
		finished, err := observeCandidate(ctx, n, binding.BindingID, contracts.AttemptNetObserveParams{Match: match, AfterSeq: networkNumber(cursor)})
		if err != nil || finished.Requests[0].Flow.FlowID != got.Flow.FlowID {
			t.Fatal("response publication did not remain observable", finished, err)
		}
		if finished.Requests[0].Flow.Lifecycle == "closed" {
			break
		}
		cursor = finished.AfterSeq
	}
}

func TestAttemptObserveCancellationPresenceAndCursorValidation(t *testing.T) {
	n := setupNet(t)
	session, binding := scopedAttempt(t, n, "observe-device", "observe-run", "observe-attempt", nil)
	zero := contracts.AttemptNetObserveParams{TimeoutMs: networkNumber(0)}
	value, err := n.ObserveAttempt(t.Context(), "w", binding.BindingID, zero)
	if err != nil || value.ReadAt == "" || !value.Complete || len(value.Requests) != 0 {
		t.Fatal(value, err)
	}
	if _, err := n.ObserveAttempt(t.Context(), "w", binding.BindingID, contracts.AttemptNetObserveParams{AfterSeq: networkNumber(value.AfterSeq + 1), TimeoutMs: networkNumber(0)}); err == nil {
		t.Fatal("future event cursor accepted")
	}
	if _, err := n.ObserveAttempt(t.Context(), "w", binding.BindingID, contracts.AttemptNetObserveParams{TimeoutMs: networkNumber(1<<63 - 1)}); err == nil {
		t.Fatal("overflowed timeout accepted")
	}
	caller, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := n.ObserveAttempt(caller, "w", binding.BindingID, contracts.AttemptNetObserveParams{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	value, err = n.ObserveAttempt(t.Context(), "w", binding.BindingID, contracts.AttemptNetObserveParams{TimeoutMs: networkNumber(1)})
	// Expiry during SQL catch-up is an error; expiry after a complete idle
	// read returns facts. Neither temporary case declares terminal body loss.
	if err != nil && !errors.Is(err, context.DeadlineExceeded) || len(value.Requests) != 0 || !value.Complete || err == nil && value.ReadAt == "" {
		t.Fatal("own budget concealed interrupted catch-up or invented terminal loss", value, err)
	}
	for _, mode := range []string{"caller", "binding"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, err := n.ObserveAttempt(ctx, "w", binding.BindingID, contracts.AttemptNetObserveParams{})
				done <- err
			}()
			if mode == "caller" {
				cancel()
			} else if err := n.CloseAttempt(t.Context(), "w", session.SessionID, "observe-device", "observe-run", "observe-attempt"); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("cancelled waiter returned success")
				}
			case <-time.After(3 * time.Second):
				t.Fatal("waiter survived cancellation")
			}
		})
	}
}

func TestAttemptObservePendingResolvesNonmatchAndTerminalGap(t *testing.T) {
	for _, truncated := range []bool{false, true} {
		name := "nonmatch"
		if truncated {
			name = "terminal-gap"
		}
		t.Run(name, func(t *testing.T) {
			n := setupNet(t)
			session, binding := scopedAttempt(t, n, "device", "run", "attempt", []Rule{{ID: "mock", Path: "/upload", Action: "mock", Status: 200}})
			client := proxyClient(t, session)
			t.Cleanup(client.CloseIdleConnections)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			source, writer := io.Pipe()
			defer source.Close()
			defer writer.Close()
			request, err := http.NewRequestWithContext(ctx, "POST", "http://fixture.invalid/upload", source)
			if err != nil {
				t.Fatal(err)
			}
			request.Header.Set("Content-Type", "application/json")
			if truncated {
				request.ContentLength = 100
			}
			finished := make(chan error, 1)
			go func() {
				response, err := client.Do(request)
				if err == nil {
					_, err = io.Copy(io.Discard, response.Body)
					err = errors.Join(err, response.Body.Close())
				}
				finished <- err
			}()
			match := contracts.NetworkRequestMatch{Path: "/upload", Body: contracts.RequestBodyMatch{Fields: json.RawMessage(`{"/event":"wanted"}`)}}
			initial, err := n.ObserveAttempt(ctx, "w", binding.BindingID, contracts.AttemptNetObserveParams{Match: match})
			if err != nil || !initial.Complete || len(initial.PendingFlowIDs) != 1 || len(initial.Requests) != 0 {
				t.Fatal(initial, err)
			}
			if _, err := writer.Write([]byte(`{"event":"other"}`)); err != nil {
				t.Fatal(err)
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			requestError := <-finished
			if !truncated && requestError != nil {
				t.Fatal(requestError)
			}
			for cursor := initial.AfterSeq; ; {
				result, err := n.ObserveAttempt(ctx, "w", binding.BindingID, contracts.AttemptNetObserveParams{Match: match, AfterSeq: networkNumber(cursor)})
				if err != nil {
					t.Fatal(result, err)
				}
				if len(result.ResolvedFlowIDs) > 0 {
					if !reflect.DeepEqual(result.ResolvedFlowIDs, initial.PendingFlowIDs) || len(result.Requests) != 0 || result.Complete == truncated {
						t.Fatal("pending resolution lost definite nonmatch or terminal uncertainty", initial, result)
					}
					break
				}
				cursor = result.AfterSeq
			}
		})
	}
}
