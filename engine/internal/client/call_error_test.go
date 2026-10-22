package client

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func callErrorClient(t *testing.T, handler http.Handler) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	transport := &http.Transport{Proxy: nil, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", server.Listener.Addr().String())
	}}
	t.Cleanup(transport.CloseIdleConnections)
	c := New("unused", "private-auth-token")
	c.HTTP = &http.Client{Transport: transport}
	return c
}

func callFailure(t *testing.T, err error) *CallError {
	t.Helper()
	var call *CallError
	if !errors.As(err, &call) {
		t.Fatal("RPC error lost its request reference", err)
	}
	encoded, marshalErr := json.Marshal(call)
	if marshalErr != nil || strings.Contains(string(encoded), "private-auth-token") || strings.Contains(string(encoded), "private-request-body") || strings.Contains(string(encoded), "private-response-body") {
		t.Fatal("error disclosed credentials or transport bodies", string(encoded), marshalErr)
	}
	return call
}

func TestCallRetainsCanonicalServerErrorDataAndExactMutationReference(t *testing.T) {
	requests := make(chan contracts.APIRequest, 8)
	var calls atomic.Int32
	c := callErrorClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var request contracts.APIRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		requests <- request
		w.WriteHeader(http.StatusConflict)
		io.WriteString(w, `{"error":{"code":"INPUT_UNCERTAIN","message":"Inspect the original input.","data":{"inputId":"original-input","notAdmitted":false,"sequence":9007199254740993}}}`)
	}))
	_, err := c.Call(context.Background(), "manual.input", "workspace", map[string]any{"text": "private-request-body"})
	call := callFailure(t, err)
	request := <-requests
	if call.Request.Method != request.Method || call.Request.WorkspaceID != request.WorkspaceID || call.Request.RequestID != request.RequestID || request.RequestID == "" || !call.Request.Mutates || call.Request.Dispatch != ResponseReceived || call.HTTPStatus != http.StatusConflict || calls.Load() != 1 {
		t.Fatal("mutation request identity or transport state changed", call)
	}
	data, ok := call.APIError.Data.(map[string]any)
	if !ok || data["inputId"] != "original-input" || data["notAdmitted"] != false || data["sequence"] != json.Number("9007199254740993") || call.APIError.Code != "INPUT_UNCERTAIN" || call.APIError.Message != "Inspect the original input." {
		t.Fatal("canonical server error or exact JSON numbers were discarded", call.APIError)
	}
}

func TestCallKeepsOriginalMutationReferenceAcrossDroppedAndMalformedResponses(t *testing.T) {
	for _, mode := range []string{"disconnect", "truncated", "malformed", "empty", "trailing", "http"} {
		t.Run(mode, func(t *testing.T) {
			requests := make(chan contracts.APIRequest, 8)
			var calls atomic.Int32
			c := callErrorClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var request contracts.APIRequest
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
					return
				}
				requests <- request
				switch mode {
				case "disconnect":
					connection, _, err := w.(http.Hijacker).Hijack()
					if err != nil {
						t.Error(err)
						return
					}
					connection.Close()
				case "truncated":
					w.Header().Set("Content-Length", "999")
					io.WriteString(w, `{"private-response-body":`)
				case "malformed":
					io.WriteString(w, `{"private-response-body":`)
				case "empty":
					io.WriteString(w, `{}`)
				case "trailing":
					io.WriteString(w, `{"result":true} {"private-response-body":true}`)
				case "http":
					w.WriteHeader(http.StatusServiceUnavailable)
					io.WriteString(w, `{"result":{"private-response-body":true}}`)
				}
			}))
			_, err := c.Call(context.Background(), "verification.submit", "workspace", map[string]any{"goal": "private-request-body"})
			call := callFailure(t, err)
			request := <-requests
			if call.Request.RequestID != request.RequestID || call.Request.RequestID == "" || call.Request.Method != request.Method || call.Request.WorkspaceID != request.WorkspaceID || !call.Request.Mutates || calls.Load() != 1 {
				t.Fatal("mutation was replayed or its original locator was lost", call, calls.Load())
			}
			if mode == "disconnect" {
				if call.Request.Dispatch != DispatchUnknown || call.HTTPStatus != 0 {
					t.Fatal("disconnect was presented as a known dispatch outcome", call)
				}
			} else if call.Request.Dispatch != ResponseReceived || call.HTTPStatus == 0 {
				t.Fatal("received malformed response lost its HTTP boundary", call)
			}
		})
	}
}

func TestCallNonMutationFailureHasNoFabricatedRequestID(t *testing.T) {
	c := callErrorClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request contracts.APIRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		if request.RequestID != "" {
			t.Error("read-only RPC acquired a mutation identifier")
		}
		io.WriteString(w, `{"error":{"code":"NOT_FOUND","message":"NOT_FOUND","data":{"runId":"missing"}}}`)
	}))
	_, err := c.Call(context.Background(), "run.status", "workspace", map[string]any{"runId": "missing"})
	call := callFailure(t, err)
	if call.Request.Mutates || call.Request.RequestID != "" || call.Request.Method != "run.status" || call.Request.Dispatch != ResponseReceived || call.APIError.Code != "NOT_FOUND" {
		t.Fatal("read-only error gained mutation semantics", call)
	}
}

func TestCallLocalFailuresAreNotDispatchedAndRedirectsNeverReplayMutations(t *testing.T) {
	var calls atomic.Int32
	c := callErrorClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Location", "/rpc")
		w.WriteHeader(http.StatusTemporaryRedirect)
		io.WriteString(w, `{"result":true}`)
	}))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := c.Call(ctx, "verification.submit", "workspace", map[string]any{})
	call := callFailure(t, err)
	if !errors.Is(err, context.Canceled) || call.Request.Dispatch != NotDispatched || call.Request.RequestID == "" || calls.Load() != 0 {
		t.Fatal("pre-transport cancellation was dispatched", call)
	}
	_, err = c.Call(context.Background(), "verification.submit", "workspace", map[string]any{"invalid": make(chan int)})
	call = callFailure(t, err)
	if call.Request.Dispatch != NotDispatched || call.Request.RequestID == "" || calls.Load() != 0 {
		t.Fatal("encoding failure was dispatched", call)
	}
	_, err = c.Call(context.Background(), "verification.submit", "workspace", map[string]any{})
	call = callFailure(t, err)
	if call.APIError.Code != "STUDIO_HTTP_ERROR" || call.HTTPStatus != http.StatusTemporaryRedirect || call.Request.Dispatch != ResponseReceived || calls.Load() != 1 {
		t.Fatal("redirect replayed the original mutation or looked successful", call, calls.Load())
	}
}

func TestCallInFlightCancellationRetainsUnknownOriginalMutation(t *testing.T) {
	requests := make(chan contracts.APIRequest, 8)
	var calls atomic.Int32
	c := callErrorClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var request contracts.APIRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		requests <- request
		<-r.Context().Done()
	}))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := c.Call(ctx, "verification.submit", "workspace", map[string]any{})
		done <- err
	}()
	var request contracts.APIRequest
	select {
	case request = <-requests:
	case <-ctx.Done():
		t.Fatal("mutation did not reach the controlled HTTP boundary")
	}
	cancel()
	select {
	case err := <-done:
		call := callFailure(t, err)
		if !errors.Is(err, context.Canceled) || call.Request.Dispatch != DispatchUnknown || call.Request.RequestID != request.RequestID || call.Request.RequestID == "" || calls.Load() != 1 {
			t.Fatal("in-flight cancellation was replayed or presented as a known result", call)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled RPC did not return")
	}
}
