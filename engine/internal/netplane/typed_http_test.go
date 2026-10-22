package netplane

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

var typedSchema = map[string]string{"value.proto": `syntax="proto3"; package test; message Value { int64 id = 1; string label = 2; }`}

func typedPatchRule(direction, onError string) Rule {
	return Rule{ID: "typed-edit", Action: "patch", Direction: direction, OnError: onError, MessageType: "test.Value", SchemaSources: typedSchema, SchemaRoots: []string{"value.proto"}, Patches: []Patch{{Path: []string{"id"}, Op: "set", Value: json.RawMessage(`9007199254740993`)}}}
}

func TestTypedHTTPRewriteRecordsOriginalAndActualBodiesAndInspectsActualEncoding(t *testing.T) {
	for _, direction := range []string{"request", "response"} {
		t.Run(direction, func(t *testing.T) {
			n := setupNet(t)
			schemas, err := CompileProto(context.Background(), typedSchema, []string{"value.proto"})
			if err != nil {
				t.Fatal(err)
			}
			protobuf, err := schemas.FromJSON("test.Value", []byte(`{"id":"1","label":"origin"}`))
			if err != nil {
				t.Fatal(err)
			}
			original := gzipForTest(t, protobuf)
			seen := make(chan []byte, 1)
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				seen <- body
				w.Header().Set("Content-Type", "application/x-protobuf")
				w.Header().Set("Content-Encoding", "gzip")
				w.Write(original)
			}))
			defer origin.Close()
			session, err := n.Open(context.Background(), Session{WorkspaceID: "w", DeviceID: "device", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{typedPatchRule(direction, "failClosed")}})
			if err != nil {
				t.Fatal(err)
			}
			client := proxyClient(t, session)
			client.Transport.(*http.Transport).DisableCompression = true
			defer client.CloseIdleConnections()
			request, _ := http.NewRequest(http.MethodPost, origin.URL, bytes.NewReader(original))
			request.Header.Set("Content-Type", "application/x-protobuf")
			request.Header.Set("Content-Encoding", "gzip")
			response, err := client.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			delivered, err := io.ReadAll(response.Body)
			response.Body.Close()
			if err != nil || response.StatusCode != 200 {
				t.Fatal(response.StatusCode, err)
			}
			upstream := <-seen
			flow := savedFlow(t, n, "w")
			if flow.Incomplete || flow.Lifecycle != "closed" {
				t.Fatal(flow)
			}
			actualRef, actual := flow.ForwardedRequestBodyRef, upstream
			if direction == "response" {
				actualRef, actual = flow.DeliveredResponseBodyRef, delivered
				if !bytes.Equal(rawEvidence(t, n, flow.ResponseBodyRef), original) || response.Header.Get("Content-Encoding") != "" {
					t.Fatal("response rewrite lost compressed origin", flow)
				}
			} else if !bytes.Equal(rawEvidence(t, n, flow.RequestBodyRef), original) {
				t.Fatal("request rewrite lost compressed origin", flow)
			}
			if !bytes.Equal(rawEvidence(t, n, actualRef), actual) {
				t.Fatal("modified body did not refer to actual delivered bytes", flow)
			}
			inspected, err := n.DecodeProto(context.Background(), "w", "test-human", contracts.ProtoDecodeParams{FlowID: flow.FlowID, EvidenceID: actualRef, MessageType: "test.Value", SchemaSources: typedSchema, SchemaRoots: []string{"value.proto"}})
			if err != nil || !strings.Contains(inspected.(map[string]any)["json"].(string), "9007199254740993") {
				t.Fatal("actual decompressed rewrite was not inspectable", inspected, err)
			}
		})
	}
}

func TestTypedRewriteBudgetFailureRespectsAtomicErrorPolicy(t *testing.T) {
	for _, policy := range []string{"passThrough", "failClosed"} {
		t.Run(policy, func(t *testing.T) {
			n := setupNet(t)
			n.captureMemory = newCaptureMemory(2048, 2048)
			original := []byte{0x08, 0x01}
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/x-protobuf")
				w.Write(original)
			}))
			defer origin.Close()
			session, err := n.Open(context.Background(), Session{WorkspaceID: "w", DeviceID: "device", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{typedPatchRule("response", policy)}})
			if err != nil {
				t.Fatal(err)
			}
			client := proxyClient(t, session)
			defer client.CloseIdleConnections()
			response, err := client.Get(origin.URL)
			if err != nil {
				t.Fatal(err)
			}
			actual, err := io.ReadAll(response.Body)
			response.Body.Close()
			if err != nil {
				t.Fatal(err)
			}
			if policy == "passThrough" && (response.StatusCode != 200 || !bytes.Equal(actual, original)) {
				t.Fatal("budget failure leaked partial typed mutation", response.StatusCode, actual)
			}
			if policy == "failClosed" && response.StatusCode != 502 {
				t.Fatal("budget failure ignored failClosed", response.StatusCode)
			}
			if flow := savedFlow(t, n, "w"); !flow.Incomplete {
				t.Fatal("budget failure was certified as complete typed evidence", flow)
			}
		})
	}
}
