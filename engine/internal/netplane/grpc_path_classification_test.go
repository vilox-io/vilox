package netplane

import (
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func TestHTTPJSONPathDoesNotDeclareGRPC(t *testing.T) {
	n := setupNet(t)
	const requestBody = `{"setting":"enabled"}`
	const responseBody = `{"saved":true}`
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || string(body) != requestBody || r.URL.Path != "/grpc/settings" {
			t.Errorf("actual HTTP JSON request changed: path=%q body=%q error=%v", r.URL.Path, body, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Length", strconv.Itoa(len(responseBody)))
		io.WriteString(w, responseBody)
	}))
	defer origin.Close()
	session, err := n.Open(t.Context(), Session{WorkspaceID: "w", DeviceID: "http-json", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	client := proxyClient(t, session)
	defer client.CloseIdleConnections()
	response, err := client.Post(origin.URL+"/grpc/settings", "application/json", strings.NewReader(requestBody))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil || response.StatusCode != http.StatusOK || string(body) != responseBody {
		t.Fatalf("actual HTTP JSON response changed: status=%d body=%q error=%v", response.StatusCode, body, err)
	}
	flow := savedFlow(t, n, "w")
	if flow.Grpc {
		t.Fatal("HTTP JSON URL path was incorrectly treated as a gRPC protocol declaration")
	}
	if flow.Incomplete || flow.Lifecycle != "closed" || flow.GrpcFrameCount != 0 || flow.GrpcStatus != "" || flow.StreamChunkCount != 0 || flow.RequestContentType != "application/json" || flow.ResponseContentType != "application/json" {
		t.Fatal("HTTP JSON capture metadata changed", flow)
	}
	if string(rawEvidence(t, n, flow.RequestBodyRef)) != requestBody || string(rawEvidence(t, n, flow.ResponseBodyRef)) != responseBody {
		t.Fatal("HTTP JSON evidence was not preserved")
	}
	if err := n.CloseSession(t.Context(), "w", session.SessionID); err != nil {
		t.Fatal(err)
	}
}

func TestGRPCMediaTypeBoundary(t *testing.T) {
	for _, tc := range []struct {
		contentType  string
		grpc         bool
		mockAccepted bool
	}{
		{"application/grpc", true, true},
		{"application/grpc+proto", true, true},
		{"application/grpc+foo{bar}", true, true},
		{"Application/GRPC+json; charset=utf-8", true, true},
		{"application/grpc; charset=utf-8", true, true},
		// Captured OWS is tolerated; author rules still require canonical header values.
		{" \tapplication/grpc+proto \t; charset=utf-8", true, false},
		{"\u0085application/grpc", false, false},
		{"\ufeffapplication/grpc", false, false},
		{"application/grpc+\u212a", false, false},
		{"application/grpc\r\n", false, false},
		{"application/grpc-web", false, false},
		{"application/grpc-web+proto", false, false},
		{"application/grpc-web-text+proto", false, false},
		{"application/grpcfoo+json", false, false},
		{"application/grpc/invalid", false, false},
		{"application/json; name=application/grpc", false, false},
	} {
		t.Run(tc.contentType, func(t *testing.T) {
			response := &http.Response{ProtoMajor: 2, StatusCode: http.StatusOK, Body: http.NoBody,
				Header: http.Header{"Content-Type": {tc.contentType}}}
			if got := streamingResponse(response); got != tc.grpc {
				t.Errorf("known-length response stream classification: got %v, want %v", got, tc.grpc)
			}
			if got := grpcTrailersOnly(response, http.MethodPost); got != tc.grpc {
				t.Errorf("gRPC terminal shape: got %v, want %v", got, tc.grpc)
			}
			if got := responseMetadata(response).GrpcTrailersOnly != nil; got != tc.grpc {
				t.Errorf("response gRPC metadata classification: got %v, want %v", got, tc.grpc)
			}
			rule := unaryMockRule()
			rule.Headers["content-type"] = []string{tc.contentType}
			if err := ValidateRules(t.Context(), []Rule{rule}); (err == nil) != tc.mockAccepted {
				t.Errorf("gRPC mock media type validation disagrees: %v", err)
			}
		})
	}
}

func TestGRPCLikeHTTPMediaTypesKeepOriginalEvidence(t *testing.T) {
	for _, contentType := range []string{"application/grpcfoo+json", "application/grpc-web+proto", "application/grpc-web-text+proto"} {
		t.Run(contentType, func(t *testing.T) {
			n := setupNet(t)
			const requestBody = `{"request":"actual"}`
			// gRPC-Web includes an in-body terminal frame, not native HTTP trailers.
			body := "\x80\x00\x00\x00\x10grpc-status: 0\r\n"
			if contentType == "application/grpcfoo+json" {
				body = `{"value":1}`
			} else if contentType == "application/grpc-web-text+proto" {
				body = base64.StdEncoding.EncodeToString([]byte(body))
			}
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				request, err := io.ReadAll(r.Body)
				if err != nil || string(request) != requestBody || r.Header.Get("Content-Type") != contentType {
					t.Error("request was changed", string(request), r.Header, err)
				}
				w.Header().Set("Content-Type", contentType)
				w.Header().Set("Content-Length", strconv.Itoa(len(body)))
				io.WriteString(w, body)
			}))
			defer origin.Close()
			session, err := n.Open(t.Context(), Session{WorkspaceID: "w", DeviceID: "http-media", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
			if err != nil {
				t.Fatal(err)
			}
			defer n.CloseSession(t.Context(), "w", session.SessionID)
			client := proxyClient(t, session)
			defer client.CloseIdleConnections()
			response, err := client.Post(origin.URL+"/service/method", contentType, strings.NewReader(requestBody))
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			delivered, err := io.ReadAll(response.Body)
			if err != nil || response.StatusCode != http.StatusOK || string(delivered) != body || response.Header.Get("Content-Type") != contentType {
				t.Fatal("opaque HTTP response was changed", string(delivered), response, err)
			}
			flow := savedFlow(t, n, "w")
			if flow.Grpc || flow.GrpcFrameCount != 0 || flow.GrpcStatus != "" || flow.Incomplete || flow.Truncated || flow.Lifecycle != "closed" {
				t.Fatal("opaque HTTP response was treated as native gRPC", flow)
			}
			if string(rawEvidence(t, n, flow.RequestBodyRef)) != requestBody || string(rawEvidence(t, n, flow.ResponseBodyRef)) != body {
				t.Fatal("original HTTP evidence was changed")
			}
			exchange := decodedExchange(t, n, flow)
			if exchange.Response.GrpcTrailersOnly != nil || exchange.DeliveredResponse.GrpcTrailersOnly != nil {
				t.Fatal("native gRPC terminal shape was invented", exchange)
			}
		})
	}
}

func TestGRPCLikeJSONResponseCanBePatchedWithoutChangingOriginal(t *testing.T) {
	n := setupNet(t)
	const contentType = "application/grpcfoo+json"
	const original = `{"value":1}`
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", contentType)
		io.WriteString(w, original)
	}))
	defer origin.Close()
	rule := Rule{ID: "json-media", Action: "jsonPatch", Direction: "response", JsonPatches: jsonOperations(t, `[{"op":"replace","path":"/value","value":2}]`)}
	session, err := n.Open(t.Context(), Session{WorkspaceID: "w", DeviceID: "json-media", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{rule}})
	if err != nil {
		t.Fatal(err)
	}
	defer n.CloseSession(t.Context(), "w", session.SessionID)
	client := proxyClient(t, session)
	defer client.CloseIdleConnections()
	response, err := client.Get(origin.URL + "/settings")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	delivered, err := io.ReadAll(response.Body)
	if err != nil || string(delivered) != `{"value":2}` || response.Header.Get("Content-Type") != contentType {
		t.Fatal("HTTP JSON rewrite changed protocol or failed", string(delivered), response.Header, err)
	}
	flow := savedFlow(t, n, "w")
	if flow.Grpc || flow.Incomplete || flow.Truncated || flow.Lifecycle != "closed" {
		t.Fatal("HTTP JSON rewrite was treated as native gRPC", flow)
	}
	if string(rawEvidence(t, n, flow.ResponseBodyRef)) != original || string(rawEvidence(t, n, flow.DeliveredResponseBodyRef)) != string(delivered) {
		t.Fatal("rewrite lost original or delivered evidence")
	}
	exchange := decodedExchange(t, n, flow)
	if exchange.Response.GrpcTrailersOnly != nil || exchange.DeliveredResponse.GrpcTrailersOnly != nil {
		t.Fatal("native gRPC terminal shape was invented for rewritten JSON", exchange)
	}
}
