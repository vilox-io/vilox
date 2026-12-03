package netplane

import (
	"context"
	"path/filepath"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/store"
)

func TestFlowPageTextMatchesURLRequestAndResponseBodies(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	workspace := "workspace_flow_text_test"
	if err := db.Put(ctx, "workspace", workspace, workspace, contracts.Workspace{WorkspaceID: workspace}); err != nil {
		t.Fatal(err)
	}
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	sessionID, bindingID := "session_text", "binding_text"
	if err := db.Put(ctx, "network_session", sessionID, workspace, contracts.NetworkSession{SessionID: sessionID, WorkspaceID: workspace, DeviceID: "device_text", State: "active", Address: "127.0.0.1:0", Rules: []contracts.NetworkRule{}}); err != nil {
		t.Fatal(err)
	}
	requestBody, err := ev.Put(ctx, workspace, "request_body", []byte("hello NEEDLE request"))
	if err != nil {
		t.Fatal(err)
	}
	responseBody, err := ev.Put(ctx, workspace, "response_body", []byte("hello needle response"))
	if err != nil {
		t.Fatal(err)
	}
	flows := []contracts.Flow{
		{FlowID: "flow_url", BindingID: bindingID, SessionID: sessionID, DeviceID: "device_text", Generation: "1", Method: "GET", URL: "https://api.example.test/needle/path", SourceLevel: "L3", At: store.Now(), DurationMs: 125, SizeBytes: 42},
		{FlowID: "flow_request", BindingID: bindingID, SessionID: sessionID, DeviceID: "device_text", Generation: "1", Method: "POST", URL: "https://api.example.test/request", SourceLevel: "L3", At: store.Now(), RequestBodyRef: requestBody.EvidenceID},
		{FlowID: "flow_response", BindingID: bindingID, SessionID: sessionID, DeviceID: "device_text", Generation: "1", Method: "GET", URL: "https://api.example.test/response", SourceLevel: "L3", At: store.Now(), ResponseBodyRef: responseBody.EvidenceID},
		{FlowID: "flow_none", BindingID: bindingID, SessionID: sessionID, DeviceID: "device_text", Generation: "1", Method: "GET", URL: "https://api.example.test/other", SourceLevel: "L3", At: store.Now()},
	}
	for _, flow := range flows {
		if err := db.Put(ctx, "flow", flow.FlowID, workspace, flow); err != nil {
			t.Fatal(err)
		}
	}
	n := New(db, ev)
	page, err := n.FlowPageWithText(ctx, workspace, sessionID, "", "", 10, "needle")
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Flows) != 3 {
		t.Fatalf("flows = %#v", page.Flows)
	}
	want := []string{"flow_url", "flow_request", "flow_response"}
	for index, flowID := range want {
		if page.Flows[index].FlowID != flowID {
			t.Fatalf("flow %d = %q, want %q", index, page.Flows[index].FlowID, flowID)
		}
	}
	if page.Flows[0].DurationMs != 125 || page.Flows[0].SizeBytes != 42 {
		t.Fatalf("metrics = %d/%d", page.Flows[0].DurationMs, page.Flows[0].SizeBytes)
	}
	first, err := n.FlowPageWithText(ctx, workspace, sessionID, "", "", 2, "NEEDLE")
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Flows) != 2 || first.NextCursor == "" {
		t.Fatalf("first page = %#v", first)
	}
	second, err := n.FlowPageWithText(ctx, workspace, sessionID, "", first.NextCursor, 2, "NEEDLE")
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Flows) != 1 || second.Flows[0].FlowID != "flow_response" || second.NextCursor != "" {
		t.Fatalf("second page = %#v", second)
	}
}
