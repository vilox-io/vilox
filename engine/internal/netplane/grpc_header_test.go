package netplane

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"testing"
)

func TestCompressedGrpcMockUsesCaseInsensitiveHeaderOnActualHTTP(t *testing.T) {
	for _, header := range []string{"grpc-encoding", "gRpC-eNcOdInG", "Grpc-Encoding"} {
		t.Run(header, func(t *testing.T) {
			n := setupNet(t)
			message := []byte{0x0a, 0x04, 'c', 'a', 's', 'e'}
			wire, err := EncodeUnary(message, "gzip")
			if err != nil {
				t.Fatal(err)
			}
			session, err := n.Open(context.Background(), Session{WorkspaceID: "w", DeviceID: "device", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{{ID: "gzip", Action: "mock", Status: 200, Grpc: true, Method: "POST", Trailers: map[string][]string{"grpc-status": {"0"}}, GrpcTrailersOnly: grpcMockShape(false), Headers: map[string][]string{header: {"gzip"}}, BodyBase64: base64.StdEncoding.EncodeToString(wire)}}})
			if err != nil {
				t.Fatal(err)
			}
			client := proxyClient(t, session)
			defer client.CloseIdleConnections()
			response, err := client.Post("http://upstream.invalid/rpc", "application/grpc+proto", bytes.NewReader(nil))
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(response.Body)
			response.Body.Close()
			if err != nil {
				t.Fatal(err)
			}
			decoded, err := DecodeUnary(body, response.Header.Get("Grpc-Encoding"))
			if err != nil || !bytes.Equal(decoded, message) || response.StatusCode != 200 {
				t.Fatal(decoded, response.StatusCode, err)
			}
		})
	}
}

func TestTypedGrpcMockAndDuplicateCasedHeaders(t *testing.T) {
	rule := Rule{ID: "typed", Action: "mock", Status: 200, Grpc: true, Method: "POST", Trailers: map[string][]string{"grpc-status": {"0"}}, GrpcTrailersOnly: grpcMockShape(false), Headers: map[string][]string{"grpc-encoding": {"gzip"}}, MessageType: "test.Message", SchemaRoots: []string{"message.proto"}, SchemaSources: map[string]string{"message.proto": `syntax="proto3"; package test; message Message { string label = 1; }`}, Body: `{"label":"case"}`}
	body, err := mockBody(context.Background(), rule)
	if err != nil {
		t.Fatal(err)
	}
	if body[0] != 1 {
		t.Fatal("typed mock ignored lower-case advertised compression")
	}
	if _, err := DecodeUnary(body, "gzip"); err != nil {
		t.Fatal(err)
	}
	rule.Headers["Grpc-Encoding"] = []string{"identity"}
	if err := ValidateRules(context.Background(), []Rule{rule}); err == nil {
		t.Fatal("conflicting case-insensitive rule headers accepted")
	}
}
