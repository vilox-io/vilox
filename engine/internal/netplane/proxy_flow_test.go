package netplane

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/store"
)

// A live capture session owns its flows. Source association rows are useful
// metadata, not a prerequisite for committing the request that is already on
// the listener.
func TestHTTPFlowFromActiveSessionIsStoredWithoutSourceRow(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	workspace := "workspace_flow_test"
	if err := db.Put(ctx, "workspace", workspace, workspace, contracts.Workspace{WorkspaceID: workspace}); err != nil {
		t.Fatal(err)
	}
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	n := New(db, ev)
	plan, err := compileRulePlan(ctx, n.ruleMemory, workspace, []Rule{{
		ID: "flow-rule", Method: http.MethodGet, Host: "example.test", Path: "/hello",
		Action: "mock", Status: http.StatusOK, Body: "captured",
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer plan.close()
	bindingContext, cancel := context.WithCancel(ctx)
	defer cancel()
	binding := &runtimeBinding{Info: contracts.Binding{
		BindingID: "binding_flow_test", SessionID: "session_flow_test", DeviceID: "device_test",
		OwnerID: "session_flow_test", OwnerScope: "manual", Revision: "1", State: "active", Ready: true,
	}, Rules: plan.rules, plan: plan, baseRulesHash: rulesHash(plan.rules), Ready: make(chan struct{}),
		ctx: bindingContext, cancel: cancel}
	close(binding.Ready)
	session := Session{
		SessionID: "session_flow_test", WorkspaceID: workspace, DeviceID: "device_test",
		State: "active", Generation: "1", BindingID: binding.Info.BindingID,
		Owner: contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: "operator_test"},
	}
	if err := db.Put(ctx, "network_session", session.SessionID, workspace, session); err != nil {
		t.Fatal(err)
	}
	if err := db.Put(ctx, "binding", binding.Info.BindingID, workspace, binding.Info); err != nil {
		t.Fatal(err)
	}
	listener := &listener{workspaceID: workspace, deviceID: session.DeviceID, session: session, current: binding, conns: map[*boundConn]bool{}}
	sourceContext, cancelSource := context.WithCancel(ctx)
	defer cancelSource()
	conn := &boundConn{owner: n, listener: listener, binding: binding, sourceContext: sourceContext, cancelSource: cancelSource, sourceGrant: sourceGrant(session, binding.Info), sourceID: "ingress_test"}
	request := httptest.NewRequest(http.MethodGet, "http://example.test/hello", nil)
	request.Proto, request.ProtoMajor, request.ProtoMinor = "HTTP/2.0", 2, 0
	response := httptest.NewRecorder()
	n.forward(listener, conn, response, request)
	if response.Code != http.StatusOK || response.Body.String() != "captured" {
		t.Fatalf("proxy response = %d %q", response.Code, response.Body.String())
	}

	page, err := n.FlowPage(ctx, workspace, session.SessionID, "", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Flows) != 1 {
		t.Fatalf("stored flows = %d, want 1", len(page.Flows))
	}
	read, err := n.FlowRead(ctx, workspace, page.Flows[0].FlowID, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if read.SessionID != session.SessionID || read.BindingID != session.BindingID {
		t.Fatalf("flow lineage = %#v", read)
	}
}
