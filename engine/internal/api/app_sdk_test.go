package api

import (
	"context"
	"testing"

	"dev.vilox/engine/internal/appsdk"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
)

func TestSDKRPCRejectsConflictingAppBeforeBridgeDispatch(t *testing.T) {
	s, token := testAPI(t)
	ctx := context.Background()
	p, err := s.Auth.Authenticate(ctx, "Bearer "+token)
	if err != nil {
		t.Fatal(err)
	}
	s.Authority = authority.New(s.Store, s.Evidence, nil)
	// A zero manager has no bridge. Conflicting identities must be rejected
	// at the owning RPC boundary before any manager dispatch can be reached.
	s.SDK = &appsdk.Manager{}
	if err := s.Store.Put(ctx, "workspace", "sdk-conflict", "sdk-conflict", contracts.Workspace{WorkspaceID: "sdk-conflict", Apps: map[string]string{"android": "first.app"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.Put(ctx, "hold", "hold-sdk-conflict", "sdk-conflict", contracts.Hold{HoldID: "hold-sdk-conflict", WorkspaceID: "sdk-conflict", PrincipalID: p.ID, OwnerKind: "manual"}); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"device.app.sdk.connect", "device.app.sdk.call"} {
		t.Run(method, func(t *testing.T) {
			q := map[string]any{"pluginId": "sdk-fixture", "pluginVersion": "1.0.0", "bridgeId": "tools", "app": "second.app"}
			if method == "device.app.sdk.call" {
				q["inputId"] = "sdk-conflict-input"
				q["tool"] = "read"
				q["params"] = map[string]any{}
			}
			status, response := request(t, s, token, method, "sdk-conflict", client.RequestID(), map[string]any{"holdId": "hold-sdk-conflict", "app": "first.app", "request": q})
			if status != 200 || response.Error.Code != "INVALID_METHOD_PARAMETERS" {
				t.Fatal(status, response.Error)
			}
		})
	}
}
