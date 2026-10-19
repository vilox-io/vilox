package netplane

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestPatchedUnaryGRPCPreservesTerminalTrailers(t *testing.T) {
	n := setupNet(t)
	wire, err := EncodeUnary([]byte{0x0a, 0x03, 'o', 'l', 'd'}, "")
	if err != nil {
		t.Fatal(err)
	}
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/grpc+proto")
		w.Header().Add("Trailer", "Grpc-Status")
		w.Write(wire)
		w.Header().Set("Grpc-Status", "0")
	}))
	defer origin.Close()
	session, err := n.Open(context.Background(), Session{WorkspaceID: "w", DeviceID: "device", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{{ID: "patch", Action: "patch", MessageType: "test.Value", SchemaRoots: []string{"value.proto"}, SchemaSources: map[string]string{"value.proto": `syntax="proto3"; package test; message Value { string label = 1; }`}, GRPC: true, Patches: []Patch{{Path: []string{"label"}, Op: "set", Value: json.RawMessage(`"new"`)}}}}})
	if err != nil {
		t.Fatal(err)
	}
	proxy, _ := url.Parse("http://" + session.Address)
	transport := &http.Transport{Proxy: http.ProxyURL(proxy)}
	defer transport.CloseIdleConnections()
	response, err := (&http.Client{Transport: transport}).Post(origin.URL, "application/grpc+proto", bytes.NewReader(wire))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeUnary(body, "")
	if err != nil || !bytes.Equal(decoded, []byte{0x0a, 0x03, 'n', 'e', 'w'}) {
		t.Fatal(decoded, err)
	}
	if response.Trailer.Get("Grpc-Status") != "0" {
		t.Fatal("terminal grpc-status was dropped", response.Trailer, response.Header)
	}
}
