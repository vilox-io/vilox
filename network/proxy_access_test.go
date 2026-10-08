package network

import (
	"encoding/base64"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestProxyAccessRequiresExplicitLANAuthorization(t *testing.T) {
	for _, tc := range []struct {
		name, bind, token string
		clients           []string
		valid             bool
	}{
		{name: "loopback", bind: "127.0.0.1", valid: true},
		{name: "IPv6 loopback", bind: "::1", valid: true},
		{name: "open LAN refused", bind: "10.19.90.68"},
		{name: "wildcard listener refused", bind: "0.0.0.0"},
		{name: "IPv6 wildcard listener refused", bind: "::"},
		{name: "token", bind: "10.19.90.68", token: "local-test-token-with-24-characters", valid: true},
		{name: "explicit peer", bind: "10.19.90.68", clients: []string{"10.19.205.40"}, valid: true},
		{name: "short token remains invalid", bind: "10.19.90.68", token: "short", clients: []string{"10.19.205.40"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ProxyAccess(http.NotFoundHandler(), net.ParseIP(tc.bind), tc.token, tc.clients)
			if (err == nil) != tc.valid {
				t.Fatalf("policy accepted=%v, expected=%v", err == nil, tc.valid)
			}
		})
	}
	for _, invalid := range []string{"", "*", "10.19.*", "10.19.0.0/16", "phone.local", " 10.19.205.40", "10.19.205.40:1234", "0.0.0.0", "::", "ff02::1", "fe80::1%en0"} {
		if _, err := ProxyAccess(http.NotFoundHandler(), net.ParseIP("10.19.90.68"), "", []string{invalid}); err == nil {
			t.Errorf("accepted non-exact client %q", invalid)
		}
	}
}

func TestProxyAccessChecksActualPeerBeforeHTTPAndCONNECT(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodConnect} {
		for _, tc := range []struct {
			name, remote string
			allowed      bool
		}{
			{name: "allowed IPv4", remote: "10.19.205.40:1234", allowed: true},
			{name: "mapped IPv4", remote: "[::ffff:10.19.205.40]:1234", allowed: true},
			{name: "allowed IPv6", remote: "[2001:db8::1]:1234", allowed: true},
			{name: "unlisted IPv4 with spoofed headers", remote: "10.19.205.41:1234"},
			{name: "unlisted mapped peer", remote: "[::ffff:10.19.205.41]:1234"},
			{name: "unlisted IPv6", remote: "[2001:db8::2]:1234"},
			{name: "missing port", remote: "10.19.205.40"},
			{name: "malformed peer", remote: "phone.local:1234"},
		} {
			t.Run(method+"/"+tc.name, func(t *testing.T) {
				calls := 0
				handler, err := ProxyAccess(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls++
					w.WriteHeader(http.StatusNoContent)
				}), net.ParseIP("10.19.90.68"), "", []string{"10.19.205.40", "2001:db8::1"})
				if err != nil {
					t.Fatal(err)
				}
				request := httptest.NewRequest(method, "http://example.test:443", nil)
				request.RemoteAddr = tc.remote
				request.Header.Set("Forwarded", "for=10.19.205.40")
				request.Header.Set("X-Forwarded-For", "10.19.205.40")
				request.Header.Set("X-Real-IP", "10.19.205.40")
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, request)
				expected, expectedCalls := http.StatusForbidden, 0
				if tc.allowed {
					expected, expectedCalls = http.StatusNoContent, 1
				}
				if response.Code != expected || calls != expectedCalls {
					t.Fatalf("status=%d calls=%d, expected %d/%d", response.Code, calls, expected, expectedCalls)
				}
			})
		}
	}
}

func TestProxyAccessAllowlistNeverBypassesConfiguredToken(t *testing.T) {
	token := "local-test-token-with-24-characters"
	for _, tc := range []struct {
		name, remote, supplied string
		clients                []string
		status                 int
	}{
		{name: "listed without token", remote: "10.19.205.40:1234", clients: []string{"10.19.205.40"}, status: http.StatusProxyAuthRequired},
		{name: "listed wrong token", remote: "10.19.205.40:1234", supplied: "wrong", clients: []string{"10.19.205.40"}, status: http.StatusProxyAuthRequired},
		{name: "listed authenticated", remote: "10.19.205.40:1234", supplied: token, clients: []string{"::ffff:10.19.205.40"}, status: http.StatusNoContent},
		{name: "unlisted authenticated", remote: "10.19.205.41:1234", supplied: token, clients: []string{"10.19.205.40"}, status: http.StatusForbidden},
		{name: "original token-only mode", remote: "10.19.205.41:1234", supplied: token, status: http.StatusNoContent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			handler, err := ProxyAccess(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Header.Get("Proxy-Authorization") != "" {
					t.Fatal("proxy credential reached the captured App request")
				}
				w.WriteHeader(http.StatusNoContent)
			}), net.ParseIP("10.19.90.68"), token, tc.clients)
			if err != nil {
				t.Fatal(err)
			}
			request := httptest.NewRequest(http.MethodConnect, "http://example.test:443", nil)
			request.RemoteAddr = tc.remote
			if tc.supplied != "" {
				request.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("vela:"+tc.supplied)))
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != tc.status || (calls == 1) != (tc.status == http.StatusNoContent) {
				t.Fatalf("status=%d calls=%d, expected status=%d", response.Code, calls, tc.status)
			}
		})
	}
}
