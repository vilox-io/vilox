package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/netplane"
)

func TestNetworkOriginalMetadataRequiresRawScopeAndOrdinaryViewsUseCurrentPrivacy(t *testing.T) {
	s, view := testAPI(t)
	ctx := context.Background()
	workspace := contracts.Workspace{WorkspaceID: "w", Policy: map[string]any{}, Privacy: map[string]any{}}
	if err := s.Store.Put(ctx, "workspace", "w", "w", workspace); err != nil {
		t.Fatal(err)
	}
	session := contracts.NetworkSession{SessionID: "network-session", WorkspaceID: "w", DeviceID: "phone"}
	if err := s.Store.Put(ctx, "network_session", session.SessionID, "w", session); err != nil {
		t.Fatal(err)
	}
	secret := "request-original-secret"
	flow := contracts.Flow{FlowID: "metadata-flow", SessionID: session.SessionID, BindingID: "binding", DeviceID: session.DeviceID, Generation: "1", Method: "GET", URL: "http://example.invalid/" + secret, SourceLevel: "L2", At: "2026-10-20", Lifecycle: "closed", RequestHeaders: map[string]string{"Token": secret}}
	if err := s.Store.Put(ctx, "flow", flow.FlowID, "w", flow); err != nil {
		t.Fatal(err)
	}
	var err error
	s.Evidence, err = evidence.New(s.Store, s.Privacy)
	if err != nil {
		t.Fatal(err)
	}
	s.Net = netplane.New(s.Store, s.Evidence, s.Privacy)
	status, reply := request(t, s, view, "network.flowRead", "w", client.RequestID(), map[string]any{"flowId": flow.FlowID})
	if status != 403 || reply.Error.Code == "" {
		t.Fatal("view auto-upgraded to raw", status, reply.Error)
	}
	reader, err := s.Auth.Client(ctx, "metadata-reader", "desktop", []string{"view", "evidence.raw"})
	if err != nil {
		t.Fatal(err)
	}
	status, reply = request(t, s, reader, "network.flowRead", "w", client.RequestID(), map[string]any{"flowId": flow.FlowID})
	if status != 200 || reply.Error.Code != "" {
		t.Fatal(status, reply.Error)
	}
	encoded, _ := json.Marshal(reply.Result)
	var original contracts.NetworkFlowRead
	if err = json.Unmarshal(encoded, &original); err != nil {
		t.Fatal(err)
	}
	data, err := base64.StdEncoding.DecodeString(original.Base64)
	if err != nil || !strings.Contains(string(data), secret) {
		t.Fatal("raw bytes changed", err)
	}
	// Adding a secret after capture affects current ordinary views, never the
	// saved metadata or exact raw-scope read.
	if err = s.Privacy.Keys.Set("secret/metadata", []byte(secret)); err != nil {
		t.Fatal(err)
	}
	// Register in the production privacy source via the workspace declaration.
	workspace.Policy["secretRefs"] = []string{"keychain:vilox/metadata"}
	if err = s.Store.Put(ctx, "workspace", "w", "w", workspace); err != nil {
		t.Fatal(err)
	}
	status, reply = request(t, s, view, "network.flows", "w", client.RequestID(), map[string]any{"sessionId": session.SessionID})
	if status != 200 || reply.Error.Code != "" {
		t.Fatal(status, reply.Error)
	}
	encoded, _ = json.Marshal(reply.Result)
	if strings.Contains(string(encoded), secret) {
		t.Fatal("ordinary summary leaked current-policy secret", string(encoded))
	}
	chunk := contracts.NetworkStreamChunk{ChunkID: "metadata-chunk", FlowID: flow.FlowID, SessionID: flow.SessionID, BindingID: flow.BindingID, DeviceID: flow.DeviceID, EvidenceID: "ev-metadata-chunk", Kind: "body", Direction: "response", Sequence: "1", Offset: "0", Size: "1", Hash: strings.Repeat("a", 64), At: flow.At}
	if err = s.Store.Put(ctx, "network_stream_chunk", chunk.ChunkID, "w", chunk); err != nil {
		t.Fatal(err)
	}
	status, reply = request(t, s, view, "network.streamChunks", "w", client.RequestID(), map[string]any{"flowId": flow.FlowID})
	if status != 200 || reply.Error.Code != "" {
		t.Fatal(status, reply.Error)
	}
	encoded, _ = json.Marshal(reply.Result)
	if strings.Contains(string(encoded), secret) || !strings.Contains(string(encoded), chunk.EvidenceID) {
		t.Fatal("stream metadata leaked current secret or changed controls", string(encoded))
	}
	mcp, err := s.Auth.Client(ctx, "metadata-mcp", "mcp", []string{"view", "evidence.raw"})
	if err != nil {
		t.Fatal(err)
	}
	status, reply = request(t, s, mcp, "network.flowRead", "w", client.RequestID(), map[string]any{"flowId": flow.FlowID})
	if status != 403 || reply.Error.Code != "MCP_ACTION_POLICY_DENIED" {
		t.Fatal("MCP view auto-upgraded", status, reply.Error)
	}
}
