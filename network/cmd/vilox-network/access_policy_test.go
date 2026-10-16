package main

import (
	"encoding/base64"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProxyAllowAnyClientPermitsUnlistedIPv4AndIPv6ForHTTPAndConnect(t *testing.T) {
	methods := []string{http.MethodGet, http.MethodConnect}
	peers := []string{"198.51.100.18:3210", "[2001:db8::18]:3210"}
	for _, method := range methods {
		for _, peer := range peers {
			t.Run(method+"/"+peer, func(t *testing.T) {
				calls := 0
				handler, err := newProxyAccessHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					calls++
					w.WriteHeader(http.StatusNoContent)
				}), net.IPv4zero, "", nil, false, true)
				if err != nil {
					t.Fatal(err)
				}
				request := httptest.NewRequest(method, "http://proxy.invalid:443", nil)
				request.RemoteAddr = peer
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, request)
				if response.Code != http.StatusNoContent || calls != 1 {
					t.Fatalf("peer=%s status=%d calls=%d, expected 204/1", peer, response.Code, calls)
				}
			})
		}
	}
}

func TestDefaultProxyAccessStillRejectsUnlistedIPv4AndIPv6(t *testing.T) {
	methods := []string{http.MethodGet, http.MethodConnect}
	peers := []string{"192.0.2.21:3210", "[2001:db8::21]:3210"}
	for _, method := range methods {
		for _, peer := range peers {
			t.Run(method+"/"+peer, func(t *testing.T) {
				calls := 0
				handler, err := newProxyAccessHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					calls++
					w.WriteHeader(http.StatusNoContent)
				}), net.ParseIP("192.0.2.1"), "", []string{"192.0.2.20"}, false, false)
				if err != nil {
					t.Fatal(err)
				}
				request := httptest.NewRequest(method, "http://proxy.invalid:443", nil)
				request.RemoteAddr = peer
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, request)
				if response.Code != http.StatusForbidden || calls != 0 {
					t.Fatalf("peer=%s status=%d calls=%d, expected 403/0", peer, response.Code, calls)
				}
			})
		}
	}
}

func TestProxyAllowAnyClientRetainsConfiguredTokenAuthentication(t *testing.T) {
	const token = "proxy-open-access-test-token-with-more-than-24-characters"
	methods := []string{http.MethodGet, http.MethodConnect}
	peers := []string{"198.51.100.28:3210", "[2001:db8::28]:3210"}
	credentials := []struct {
		name   string
		token  string
		status int
	}{
		{name: "missing", status: http.StatusProxyAuthRequired},
		{name: "wrong", token: "wrong-token", status: http.StatusProxyAuthRequired},
		{name: "correct", token: token, status: http.StatusNoContent},
	}
	for _, method := range methods {
		for _, peer := range peers {
			for _, credential := range credentials {
				t.Run(method+"/"+peer+"/"+credential.name, func(t *testing.T) {
					calls := 0
					handler, err := newProxyAccessHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						calls++
						if r.Header.Get("Proxy-Authorization") != "" {
							t.Error("proxy credentials reached the upstream handler")
						}
						w.WriteHeader(http.StatusNoContent)
					}), net.IPv4zero, token, nil, false, true)
					if err != nil {
						t.Fatal(err)
					}
					request := httptest.NewRequest(method, "http://proxy.invalid:443", nil)
					request.RemoteAddr = peer
					if credential.token != "" {
						encoded := base64.StdEncoding.EncodeToString([]byte("vilox:" + credential.token))
						request.Header.Set("Proxy-Authorization", "Basic "+encoded)
					}
					response := httptest.NewRecorder()
					handler.ServeHTTP(response, request)
					expectedCalls := 0
					if credential.status == http.StatusNoContent {
						expectedCalls = 1
					}
					if response.Code != credential.status || calls != expectedCalls {
						t.Fatalf("peer=%s status=%d calls=%d, expected %d/%d", peer, response.Code, calls, credential.status, expectedCalls)
					}
				})
			}
		}
	}
}

func TestProxyAllowAnyClientRejectsConflictingRestrictions(t *testing.T) {
	for _, tc := range []struct {
		name    string
		clients []string
		local   bool
	}{
		{name: "explicit client", clients: []string{"192.0.2.2"}},
		{name: "local clients", local: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := newProxyAccessHandler(http.NotFoundHandler(), net.IPv4zero, "", tc.clients, tc.local, true)
			if err == nil || !strings.Contains(err.Error(), "--proxy-allow-any-client cannot be combined") {
				t.Fatalf("conflicting options error=%v", err)
			}
		})
	}
}

func TestProxyAccessRejectsMissingBindIPAndShortLANToken(t *testing.T) {
	for _, allowAny := range []bool{false, true} {
		if _, err := newProxyAccessHandler(http.NotFoundHandler(), nil, "", nil, false, allowAny); err == nil {
			t.Errorf("allowAny=%t accepted a nil bind IP", allowAny)
		}
	}
	if _, err := newProxyAccessHandler(http.NotFoundHandler(), net.ParseIP("192.0.2.1"), "short", nil, false, true); err == nil || !strings.Contains(err.Error(), "at least 24 characters") {
		t.Fatalf("short LAN token error=%v", err)
	}
}
