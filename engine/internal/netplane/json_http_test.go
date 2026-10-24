package netplane

import (
	"bytes"
	"compress/gzip"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func gzipForTest(t *testing.T, body []byte) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := gzip.NewWriter(&buffer)
	if _, err := writer.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}
func rawEvidence(t *testing.T, n *Netplane, id string) []byte {
	t.Helper()
	data, _, err := evidenceRead(t, n.Evidence, context.Background(), id, "w", "test-human", true)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
func decodedExchange(t *testing.T, n *Netplane, flow contracts.Flow) contracts.NetworkExchange {
	t.Helper()
	var exchange contracts.NetworkExchange
	if err := contracts.DecodeJSON(rawEvidence(t, n, flow.ExchangeRef), &exchange); err != nil {
		t.Fatal(err)
	}
	if exchange.FlowID != flow.FlowID || exchange.Version != 1 {
		t.Fatal(exchange)
	}
	return exchange
}

func TestJSONRequestRewriteRetainsRawTrafficAndActualPrivateHeaderFacts(t *testing.T) {
	n := setupNet(t)
	original := gzipForTest(t, []byte(`{"id":1,"arr":[1,2]}`))
	type receivedRequest struct {
		body    []byte
		headers http.Header
	}
	received := make(chan receivedRequest, 1)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		received <- receivedRequest{body, r.Header.Clone()}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Add("Set-Cookie", "first=one; Path=/")
		w.Header().Add("Set-Cookie", "second=two; Path=/")
		io.WriteString(w, `{"ok":true}`)
	}))
	defer origin.Close()
	rule := Rule{ID: "request-json", Action: "jsonPatch", Direction: "request", JsonPatches: jsonOperations(t, `[{"op":"replace","path":"/id","value":9007199254740993},{"op":"add","path":"/arr/-","value":3}]`)}
	session, err := n.Open(context.Background(), Session{WorkspaceID: "w", DeviceID: "device", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{rule}})
	if err != nil {
		t.Fatal(err)
	}
	client := proxyClient(t, session)
	client.Transport.(*http.Transport).DisableCompression = true
	defer client.CloseIdleConnections()
	request, _ := http.NewRequest(http.MethodPost, origin.URL+"/request", bytes.NewReader(original))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Content-Encoding", "gzip")
	request.Header.Set("Content-MD5", "old-body-digest")
	request.Header.Set("Authorization", "Bearer isolated-private-token")
	request.Header["Cookie"] = []string{"one=private", "two=private"}
	request.Header.Set("Proxy-Authorization", "tool-proxy-credential")
	request.Header.Set("X-VILOX-Attempt", "tool-attempt-credential")
	request.Header["User-Agent"] = []string{""}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != 200 {
		t.Fatal(response.StatusCode, err)
	}
	upstream := <-received
	value, err := strictJSON(upstream.body)
	if err != nil || value.(map[string]any)["id"].(json.Number).String() != "9007199254740993" {
		t.Fatal(string(upstream.body), err)
	}
	if upstream.headers.Get("Content-Encoding") != "" || upstream.headers.Get("Content-MD5") != "" || upstream.headers.Get("Authorization") != "Bearer isolated-private-token" {
		t.Fatal(upstream.headers)
	}
	flow := savedFlow(t, n, "w")
	if flow.Incomplete || flow.Truncated || flow.RequestHeaders["Authorization"] != "Bearer isolated-private-token" || flow.ForwardedRequestHeaders["Authorization"] != "Bearer isolated-private-token" {
		t.Fatal(flow)
	}
	if !bytes.Equal(rawEvidence(t, n, flow.RequestBodyRef), original) || !bytes.Equal(rawEvidence(t, n, flow.ForwardedRequestBodyRef), upstream.body) || flow.ForwardedRequestHash != digest.Hash(upstream.body) {
		t.Fatal("original/actual request ownership was lost")
	}
	exchange := decodedExchange(t, n, flow)
	if exchange.Request.Headers["Authorization"][0] != "Bearer isolated-private-token" || len(exchange.Request.Headers["Cookie"]) != 2 || len(exchange.Request.Headers["Proxy-Authorization"]) != 0 || len(exchange.Request.Headers["X-Vilox-Attempt"]) != 0 {
		t.Fatal(exchange.Request)
	}
	if len(exchange.Request.Headers["User-Agent"]) != 0 || exchange.ForwardedRequest.Headers["User-Agent"][0] != upstream.headers.Get("User-Agent") || len(exchange.ForwardedRequest.Headers["Content-Encoding"]) != 0 {
		t.Fatal("forwarded metadata did not use actual HTTP trace", exchange.ForwardedRequest, upstream.headers)
	}
	if len(exchange.Response.Headers["Set-Cookie"]) != 2 {
		t.Fatal("raw repeated Set-Cookie was lost", exchange.Response)
	}
	ordinary, _, err := evidenceRead(t, n.Evidence, context.Background(), flow.ExchangeRef, "w", "reader", false)
	if err != nil || !bytes.Equal(ordinary, rawEvidence(t, n, flow.ExchangeRef)) {
		t.Fatal("ordinary reads changed original exchange", err)
	}
	modelBytes, _, err := evidenceReadModel(t, n.Evidence, context.Background(), flow.ExchangeRef, "w", nil)
	if err != nil || !bytes.Equal(modelBytes, ordinary) {
		t.Fatal("model read changed original exchange", err)
	}

}

func TestJSONResponseRewriteRetainsCompressedOriginAndActualDeliveredBody(t *testing.T) {
	n := setupNet(t)
	original := gzipForTest(t, []byte(`{"id":1,"arr":[1,2]}`))
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("ETag", "old-representation")
		w.Header().Add("Set-Cookie", "one=1")
		w.Header().Add("Set-Cookie", "two=2")
		w.Write(original)
	}))
	defer origin.Close()
	rule := Rule{ID: "response-json", Action: "jsonPatch", Direction: "response", JsonPatches: jsonOperations(t, `[{"op":"replace","path":"/id","value":9007199254740993},{"op":"add","path":"/arr/1","value":{"inserted":true}}]`)}
	session, err := n.Open(context.Background(), Session{WorkspaceID: "w", DeviceID: "device", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{rule}})
	if err != nil {
		t.Fatal(err)
	}
	client := proxyClient(t, session)
	client.Transport.(*http.Transport).DisableCompression = true
	defer client.CloseIdleConnections()
	response, err := client.Get(origin.URL)
	if err != nil {
		t.Fatal(err)
	}
	actual, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != 200 || response.Header.Get("Content-Encoding") != "" || response.Header.Get("ETag") != "" || len(response.Header.Values("Set-Cookie")) != 2 {
		t.Fatal(response.Header, err)
	}
	value, err := strictJSON(actual)
	if err != nil || value.(map[string]any)["id"].(json.Number).String() != "9007199254740993" {
		t.Fatal(string(actual), err)
	}
	flow := savedFlow(t, n, "w")
	if flow.Incomplete || flow.ResponseContentEncoding != "gzip" || flow.ResponseHash != digest.Hash(original) || flow.DeliveredResponseHash != digest.Hash(actual) {
		t.Fatal(flow)
	}
	if !bytes.Equal(rawEvidence(t, n, flow.ResponseBodyRef), original) || !bytes.Equal(rawEvidence(t, n, flow.DeliveredResponseBodyRef), actual) {
		t.Fatal("origin/delivery bytes conflated")
	}
	exchange := decodedExchange(t, n, flow)
	if exchange.Response.Headers["Content-Encoding"][0] != "gzip" || len(exchange.DeliveredResponse.Headers["Content-Encoding"]) != 0 || len(exchange.DeliveredResponse.Headers["Set-Cookie"]) != 2 {
		t.Fatal(exchange)
	}
}

func TestJSONRewriteFailureIsAtomicAndCompressionHeadersRemainCorrect(t *testing.T) {
	for _, onError := range []string{"passThrough", "failClosed"} {
		t.Run(onError, func(t *testing.T) {
			n := setupNet(t)
			original := gzipForTest(t, []byte(`{"id":1}`))
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Content-Encoding", "gzip")
				w.Header().Set("ETag", "old")
				w.Write(original)
			}))
			defer origin.Close()
			rule := Rule{ID: "atomic", Action: "jsonPatch", OnError: onError, JsonPatches: jsonOperations(t, `[{"op":"replace","path":"/id","value":2},{"op":"test","path":"/missing","value":null}]`)}
			session, err := n.Open(context.Background(), Session{WorkspaceID: "w", DeviceID: "device", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{rule}})
			if err != nil {
				t.Fatal(err)
			}
			client := proxyClient(t, session)
			client.Transport.(*http.Transport).DisableCompression = true
			defer client.CloseIdleConnections()
			response, err := client.Get(origin.URL)
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(response.Body)
			response.Body.Close()
			if err != nil {
				t.Fatal(err)
			}
			if onError == "passThrough" {
				if response.StatusCode != 200 || response.Header.Get("Content-Encoding") != "gzip" || !bytes.Equal(body, original) {
					t.Fatal("failed patch leaked partial mutation", response.StatusCode, string(body))
				}
			} else {
				if response.StatusCode != 502 || response.Header.Get("Content-Encoding") != "" || !strings.HasPrefix(response.Header.Get("Content-Type"), "text/plain") {
					t.Fatal("error body kept upstream compression metadata", response.Header, response.StatusCode)
				}
			}
			flow := savedFlow(t, n, "w")
			if !flow.Incomplete {
				t.Fatal("failed transformation was certified complete", flow)
			}
		})
	}
}

func TestJSONRewriteMemoryFailureReplaysExactlyBeforePassthrough(t *testing.T) {
	for _, direction := range []string{"request", "response"} {
		t.Run(direction, func(t *testing.T) {
			n := setupNet(t)
			n.captureMemory = newCaptureMemory(8<<10, 8<<10)
			body := []byte(`{"large":"` + strings.Repeat("x", 64<<10) + `"}`)
			var seen atomic.Int64
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				actual, _ := io.ReadAll(r.Body)
				if direction == "request" && bytes.Equal(actual, body) {
					seen.Add(1)
				}
				w.Header().Set("Content-Type", "application/json")
				if direction == "response" {
					w.Write(body)
				} else {
					io.WriteString(w, `{"ok":true}`)
				}
			}))
			defer origin.Close()
			rule := Rule{ID: "budget", Action: "jsonPatch", Direction: direction, OnError: "passThrough", JsonPatches: jsonOperations(t, `[{"op":"add","path":"/extra","value":true}]`)}
			session, err := n.Open(context.Background(), Session{WorkspaceID: "w", DeviceID: "device", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{rule}})
			if err != nil {
				t.Fatal(err)
			}
			client := proxyClient(t, session)
			defer client.CloseIdleConnections()
			response, err := client.Post(origin.URL, "application/json", bytes.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			actual, err := io.ReadAll(response.Body)
			response.Body.Close()
			if err != nil || response.StatusCode != 200 || direction == "response" && !bytes.Equal(actual, body) || direction == "request" && seen.Load() != 1 {
				t.Fatal("memory failure corrupted passthrough", len(actual), seen.Load(), err)
			}
			flow := savedFlow(t, n, "w")
			if !flow.Incomplete || !flow.Truncated {
				t.Fatal("rewrite memory failure hid evidence gap", flow)
			}
		})
	}
}
