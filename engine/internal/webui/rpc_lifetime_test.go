package webui

import (
	"context"
	"dev.vilox/engine/internal/client"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type budgetTransport func(*http.Request) (*http.Response, error)

func (f budgetTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestBrowserForwardingKeepsRPCBudgetAndCallerDeadline(t *testing.T) {
	const origin = "http://127.0.0.1:5123"
	for _, method := range []string{"device.prepare", "input.recoverBoot", "input.recoverRuntime", "studio.status"} {
		for _, shorter := range []bool{false, true} {
			t.Run(method+map[bool]string{false: "/platform", true: "/caller"}[shorter], func(t *testing.T) {
				ctx := context.Background()
				if shorter {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, time.Second)
					defer cancel()
				}
				c := client.New("unused", "isolated-token")
				c.HTTP.Transport = budgetTransport(func(r *http.Request) (*http.Response, error) {
					deadline, ok := r.Context().Deadline()
					if !ok {
						t.Fatal("browser RPC has no bounded lifetime")
					}
					remaining := time.Until(deadline)
					if shorter && remaining > time.Second || !shorter && method == "studio.status" && remaining > 2*time.Minute || !shorter && method != "studio.status" && remaining < 10*time.Minute {
						t.Fatal("browser forwarding lost the caller/platform budget", remaining)
					}
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"result":{}}`)), Header: make(http.Header)}, nil
				})
				handler, err := Handler(c, origin, "/__vilox", nil)
				if err != nil {
					t.Fatal(err)
				}
				request := httptest.NewRequest("POST", origin+"/__vilox/rpc", strings.NewReader(`{"method":"`+method+`","params":{}}`)).WithContext(ctx)
				request.Header.Set("Origin", origin)
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, request)
				if response.Code != 200 {
					t.Fatal(response.Code, response.Body.String())
				}
			})
		}
	}
}

func TestBrowserRPCNeverFollowsMutationRedirect(t *testing.T) {
	var calls atomic.Int32
	c := unixEngine(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/rpc" {
			t.Error("mutation was replayed at redirected endpoint", r.URL.Path)
		}
		w.Header().Set("Location", "http://vilox/redirected-rpc")
		w.WriteHeader(http.StatusTemporaryRedirect)
		io.WriteString(w, `{"error":{"code":"UNEXPECTED_REDIRECT","message":"not replayed"}}`)
	}))
	server := browser(t, c)
	request, _ := http.NewRequest("POST", server.URL+"/__vilox/rpc", strings.NewReader(`{"method":"device.prepare","requestId":"original-request","params":{}}`))
	request.Header.Set("Origin", server.URL)
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	body := responseBody(t, response)
	if calls.Load() != 1 || response.StatusCode != http.StatusTemporaryRedirect || !strings.Contains(body, "UNEXPECTED_REDIRECT") || response.Header.Get("Location") != "" {
		t.Fatal("redirect or mutation replay escaped the Engine endpoint", calls.Load(), response.StatusCode, body)
	}
}
