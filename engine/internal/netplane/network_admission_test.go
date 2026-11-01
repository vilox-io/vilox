package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"io"
	"testing"
)

func TestAbsentRunAdmissionCannotTakeLaterForeignManualSession(t *testing.T) {
	n := setupNet(t)
	ctx := context.Background()
	admitted, err := n.Borrow(ctx, "w", "", "device", "run")
	if err == nil || err.Error() != "NETWORK_SESSION_NOT_CONFIGURED" || admitted != "" {
		t.Fatal(admitted, err)
	}
	if err := n.DB.Put(ctx, "workspace", "other", "other", contracts.Workspace{WorkspaceID: "other", Policy: map[string]any{}, Evidence: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	session, err := n.Open(ctx, Session{WorkspaceID: "other", DeviceID: "device", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{{ID: "manual", Action: "mock", Status: 200, Body: "foreign-manual"}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, claimed := range []string{admitted, session.SessionID} {
		if _, err := n.ActivateRun(ctx, "w", "device", "run", claimed, "attempt", endpointTestClient(), "", nil, contracts.NetworkEnvironment{}); err == nil {
			t.Fatal("later listener became run authority", claimed)
		}
	}
	n.mu.Lock()
	binding := n.listeners[session.SessionID].current.Info
	n.mu.Unlock()
	if binding.OwnerScope != "manual" || binding.OwnerID != session.SessionID || binding.BindingID != session.BindingID {
		t.Fatal(binding)
	}
	client := proxyClient(t, session)
	defer client.CloseIdleConnections()
	response, err := client.Get("http://upstream.invalid/home")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || string(body) != "foreign-manual" {
		t.Fatal(string(body), err)
	}
}

func TestRunActivationRequiresExactBorrowAndCannotSurviveRestore(t *testing.T) {
	n := setupNet(t)
	ctx := context.Background()
	session := openMock(t, n, "manual")
	if _, err := n.ActivateRun(ctx, "w", "device", "run", session.SessionID, "attempt", endpointTestClient(), "", nil, contracts.NetworkEnvironment{}); err == nil {
		t.Fatal("unborrowed manual listener stolen")
	}
	admitted, err := n.Borrow(ctx, "w", session.SessionID, "device", "run")
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ workspace, owner, session string }{{"other", "run", admitted}, {"w", "different", admitted}, {"w", "run", "replaced"}} {
		if _, err := n.ActivateRun(ctx, test.workspace, "device", test.owner, test.session, "attempt", endpointTestClient(), "", nil, contracts.NetworkEnvironment{}); err == nil {
			t.Fatal("changed admission accepted", test)
		}
	}
	if _, err := n.ActivateRun(ctx, "w", "device", "run", admitted, "attempt", endpointTestClient(), "", nil, contracts.NetworkEnvironment{}); err != nil {
		t.Fatal(err)
	}
	if _, err := n.CloseRun(ctx, "w", session.SessionID, "device", "run"); err != nil {
		t.Fatal(err)
	}
	if _, err := n.Resume(ctx, "w", capturedSession(t, n, session.SessionID)); err != nil {
		t.Fatal(err)
	}
	if _, err := n.ActivateRun(ctx, "w", "device", "run", admitted, "stale-attempt", endpointTestClient(), "", nil, contracts.NetworkEnvironment{}); err == nil {
		t.Fatal("restored manual session stolen by stale run admission")
	}
}
