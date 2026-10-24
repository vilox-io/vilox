package providers

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestNativeObservationErrorProtocol(t *testing.T) {
	for _, method := range []string{"observe", "candidate", "app-context"} {
		for _, code := range []string{
			"NATIVE_OBSERVATION_BUSY", "NATIVE_OBSERVATION_SESSION_CHANGED", "NATIVE_OBSERVATION_SESSION_STOPPING", "NATIVE_OBSERVATION_REQUEST_INVALID", "NATIVE_OBSERVATION_CAPTURE_FAILED",
			"NATIVE_OBSERVATION_CAPTURE_CHANGED",
			"NATIVE_OBSERVATION_CAPTURE_SHAPE_INVALID", "NATIVE_OBSERVATION_GEOMETRY_INVALID", "NATIVE_OBSERVATION_NODE_INVALID",
			"NATIVE_OBSERVATION_HIERARCHY_INVALID", "NATIVE_OBSERVATION_ENCODING_FAILED",
		} {
			t.Run(method+"/"+code, func(t *testing.T) {
				var calls atomic.Int32
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					if r.URL.Path != "/v2/"+method || r.Method != http.MethodPost {
						t.Error("wrong dispatch", r.URL.Path)
					}
					w.Header().Set("Content-Type", "application/json")
					status := http.StatusInternalServerError
					switch code {
					case "NATIVE_OBSERVATION_BUSY", "NATIVE_OBSERVATION_SESSION_CHANGED", "NATIVE_OBSERVATION_SESSION_STOPPING", "NATIVE_OBSERVATION_CAPTURE_CHANGED":
						status = http.StatusConflict
					case "NATIVE_OBSERVATION_REQUEST_INVALID":
						status = http.StatusBadRequest
					}
					w.WriteHeader(status)
					_ = json.NewEncoder(w).Encode(contracts.NativeReadError{Method: method, Code: code})
				}))
				defer server.Close()
				a, err := NewAgent(server.URL)
				if err != nil {
					t.Fatal(err)
				}
				defer a.Close(context.Background())
				var result RawObservation
				err = a.Call(context.Background(), method, map[string]any{"sessionId": "session"}, &result)
				if err == nil || err.Error() != code || NativeReadFailureCode(err) != code || calls.Load() != 1 {
					t.Fatal("controlled code not delivered exactly once", err, calls.Load())
				}
				if NativeReadFailureCode(fmt.Errorf("internal wrapper: %w", err)) != code {
					t.Fatal("typed code lost through internal wrapper")
				}
			})
		}
	}
}

func TestNativeObservationRejectsUntrustedErrorResponses(t *testing.T) {
	valid := `{"method":"observe","code":"NATIVE_OBSERVATION_CAPTURE_FAILED"}`
	for _, tc := range []struct {
		name, body, contentType string
		status                  int
	}{
		{"unknown-code", `{"method":"observe","code":"SECRET_from_exception"}`, "application/json", 500},
		{"extra-field", `{"method":"observe","code":"NATIVE_OBSERVATION_CAPTURE_FAILED","message":"secret"}`, "application/json", 500},
		{"wrong-case", `{"Method":"observe","code":"NATIVE_OBSERVATION_CAPTURE_FAILED"}`, "application/json", 500},
		{"duplicate", `{"method":"observe","code":"SECRET","code":"NATIVE_OBSERVATION_CAPTURE_FAILED"}`, "application/json", 500},
		{"wrong-method", `{"method":"input","code":"NATIVE_OBSERVATION_CAPTURE_FAILED"}`, "application/json", 500},
		{"null", `{"method":"observe","code":null}`, "application/json", 500},
		{"nested", `{"method":"observe","code":{"value":"secret"}}`, "application/json", 500},
		{"missing", `{"method":"observe"}`, "application/json", 500},
		{"truncated-json", `{"method":"observe","code":`, "application/json", 500},
		{"trailing-json", valid + ` {}`, "application/json", 500},
		{"wrong-status", valid, "application/json", 409},
		{"wrong-media", valid, "text/plain", 500},
		{"oversize", strings.Repeat("secret", 700), "application/json", 500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", tc.contentType)
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			a, _ := NewAgent(server.URL)
			defer a.Close(context.Background())
			err := a.Call(context.Background(), "observe", map[string]any{}, &RawObservation{})
			if err == nil || err.Error() != string(observationResponseInvalid) || NativeReadFailureCode(err) != string(observationResponseInvalid) {
				t.Fatal("untrusted error response accepted", err)
			}
		})
	}
}

func TestNativeObservationTransportAndDecodeRemainDistinct(t *testing.T) {
	for _, mode := range []string{"closed", "truncated", "bad-success-json", "cancelled", "bad-request"} {
		t.Run(mode, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if mode == "bad-success-json" {
					_, _ = io.WriteString(w, `{"tree":`)
					return
				}
				connection, buffer, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				defer connection.Close()
				if mode == "truncated" {
					_, _ = buffer.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\n{}")
					_ = buffer.Flush()
				}
			}))
			defer server.Close()
			a, _ := NewAgent(server.URL)
			defer a.Close(context.Background())
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if mode == "cancelled" {
				cancel()
			}
			in := map[string]any{}
			if mode == "bad-request" {
				in["invalid"] = math.NaN()
			}
			err := a.Call(ctx, "observe", in, &RawObservation{})
			want := observationTransportFailed
			if mode == "bad-success-json" {
				want = observationDecodeFailed
			}
			if mode == "bad-request" {
				want = observationRequestInvalid
			}
			if err == nil || err.Error() != string(want) || NativeReadFailureCode(err) != string(want) {
				t.Fatal(err)
			}
			if mode == "truncated" && !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Fatal("internal read cause lost", err)
			}
			if mode == "cancelled" && !errors.Is(err, context.Canceled) {
				t.Fatal("internal cancellation cause lost", err)
			}
			if mode == "cancelled" || mode == "bad-request" {
				if calls.Load() != 0 {
					t.Fatal("invalid/cancelled read dispatched", calls.Load())
				}
			} else if calls.Load() != 1 {
				t.Fatal("read retried", calls.Load())
			}
			if strings.Contains(err.Error(), server.URL) {
				t.Fatal("endpoint escaped")
			}
		})
	}
	if NativeReadFailureCode(errors.New("NATIVE_OBSERVATION_CAPTURE_FAILED")) != "" {
		t.Fatal("untyped text trusted")
	}
	if NativeReadFailureCode(&NativeReadFailure{code: "secret"}) != "" {
		t.Fatal("noncanonical typed value trusted")
	}
}

func TestNativeReadProtocolDoesNotAlterExecutionResponses(t *testing.T) {
	for _, status := range []int{200, 500} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = io.WriteString(w, `{"requestId":"original","sessionId":"session","status":"interrupted"}`)
		}))
		a, _ := NewAgent(server.URL)
		var receipt map[string]any
		err := a.Call(context.Background(), "execute", map[string]any{"original": true}, &receipt)
		if status == 200 && (err != nil || receipt["requestId"] != "original" || receipt["status"] != "interrupted") {
			t.Fatal(receipt, err)
		}
		if status == 500 {
			var protocol *ProtocolError
			if !errors.As(err, &protocol) || protocol.Code != "NATIVE_HTTP_RESPONSE_INVALID" || NativeReadFailureCode(err) != "" {
				t.Fatal("execution protocol failure was mistaken for a read or connection failure", err)
			}
		}
		a.Close(context.Background())
		server.Close()
	}
}
