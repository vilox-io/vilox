package api

import (
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/proxyroute"
	"testing"
)

func TestCaptureDoesNotRequireAppNativeOrProxyRoute(t *testing.T) {
	s, _ := testAPI(t)
	ctx := context.Background()
	if err := s.Store.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w"}); err != nil {
		t.Fatal(err)
	}
	device := contracts.Device{DeviceID: "phone", Platform: "android", Kind: "physical"}
	if err := s.Store.Put(ctx, "device", device.DeviceID, "", device); err != nil {
		t.Fatal(err)
	}
	ev, err := evidence.New(s.Store, s.Privacy)
	if err != nil {
		t.Fatal(err)
	}
	s.Authority = authority.New(s.Store, ev, s.Privacy, nil)
	s.Net = netplane.New(s.Store, ev, s.Privacy)
	t.Cleanup(func() { _ = s.Net.Close() })
	value, err := s.dispatch(ctx, authz.Principal{ID: "desktop"}, contracts.APIRequest{WorkspaceID: "w", Method: "network.open", Params: map[string]any{
		"deviceId": device.DeviceID, "listenAddress": "127.0.0.1:0", "sourceAddress": "127.0.0.1",
	}})
	if err != nil {
		t.Fatal(err)
	}
	session := value.(netplane.Session)
	if session.RouteID != "" || session.State != "active" || !s.Net.Configured(device.DeviceID) {
		t.Fatal("capture gained an App/native/route prerequisite", session)
	}
	// Explicit route creation fails before another listener is established.
	s.Net.Routes = proxyroute.New(s.Store, nil, "studio", s.Net.ClaimProxyRoute, s.Net.VerifyProxyListener)
	_, err = s.dispatch(ctx, authz.Principal{ID: "desktop"}, contracts.APIRequest{WorkspaceID: "w", Method: "network.open", Params: map[string]any{
		"deviceId": device.DeviceID, "listenAddress": "127.0.0.1:0", "sourceAddress": "127.0.0.1", "route": map[string]any{"kind": "direct"},
	}})
	if err == nil {
		t.Fatal("unverified route accepted")
	}
	sessions, err := s.Net.Sessions(ctx, "w")
	if err != nil || len(sessions) != 1 || sessions[0].SessionID != session.SessionID {
		t.Fatal("preflight created another session or replaced capture", sessions, err)
	}
}
