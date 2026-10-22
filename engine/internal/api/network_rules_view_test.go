package api

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/netplane"
	"encoding/json"
	"testing"
)

func TestReadOnlyStatusAndSnapshotOmitRawMockRulesWithoutChangingExecution(t *testing.T) {
	s, _ := testAPI(t)
	ctx := context.Background()
	workspace := contracts.Workspace{WorkspaceID: "w", Policy: map[string]any{}, Privacy: map[string]any{}}
	if err := s.Store.Put(ctx, "workspace", "w", "w", workspace); err != nil {
		t.Fatal(err)
	}
	secret := "raw-cookie-original"
	session := contracts.NetworkSession{SessionID: "session", WorkspaceID: "w", DeviceID: "phone", Rules: []contracts.NetworkRule{{ID: "rule", Action: "mock", Status: 200, Headers: map[string][]string{"Set-Cookie": {secret}}, BodyBase64: "raw-base64-body"}}}
	if err := s.Store.Put(ctx, "network_session", session.SessionID, "w", session); err != nil {
		t.Fatal(err)
	}
	s.Net = netplane.New(s.Store, nil, s.Privacy)
	for _, principal := range []authz.Principal{
		{ID: "ai", Kind: "mcp", Scopes: []string{"view"}, Workspaces: []string{"w"}},
		{ID: "author", Kind: "wright", Scopes: []string{"view"}, Workspaces: []string{"w"}},
	} {
		for _, method := range []string{"network.status", "studio.snapshot"} {
			value, err := s.dispatch(ctx, principal, contracts.APIRequest{WorkspaceID: "w", Method: method, Params: map[string]any{}})
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := json.Marshal(value)
			if bytes.Contains(raw, []byte(secret)) || bytes.Contains(raw, []byte("raw-base64-body")) || !bytes.Contains(raw, []byte(`"rulesOmitted":true`)) {
				t.Fatal("raw rule entered a read-only response", method, string(raw))
			}
		}
	}
	human := authz.Principal{ID: "desktop", Kind: "desktop", Scopes: []string{"view", "evidence.raw"}, Workspaces: []string{"w"}}
	value, err := s.dispatch(ctx, human, contracts.APIRequest{WorkspaceID: "w", Method: "network.status", Params: map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(value)
	if !bytes.Contains(raw, []byte(secret)) {
		t.Fatal("human editing no longer receives its original rule")
	}
	var saved contracts.NetworkSession
	_, _ = s.Store.Get(ctx, "network_session", session.SessionID, &saved)
	if len(saved.Rules) != 1 || saved.Rules[0].Headers["Set-Cookie"][0] != secret {
		t.Fatal("read view changed actual execution rules")
	}
}
