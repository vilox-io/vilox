package network

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestProxyAuthenticationRejectsBeforeCaptureAndStripsCredential(t *testing.T) {
	token := "local-test-token-with-24-characters"
	calls := 0
	handler := AuthenticatedProxy(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("Proxy-Authorization") != "" {
			t.Fatal("proxy credential reached captured App request")
		}
		w.WriteHeader(204)
	}), token)
	for _, authorization := range []string{"", "Basic malformed", "Basic " + base64.StdEncoding.EncodeToString([]byte("vilox:wrong"))} {
		request := httptest.NewRequest("CONNECT", "http://example.test:443", nil)
		request.Header.Set("Proxy-Authorization", authorization)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != 407 || calls != 0 {
			t.Fatal("unauthenticated request reached proxy")
		}
	}
	request := httptest.NewRequest("GET", "http://example.test/contract", nil)
	request.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("vilox:"+token)))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != 204 || calls != 1 {
		t.Fatal("authenticated request was not delivered")
	}
}
