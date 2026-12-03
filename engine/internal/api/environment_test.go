package api

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/extensions"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/store"
)

func TestNetworkEnvironmentSetPersistsAndHotApplies(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "vilox-plugin.json"), []byte(`{
  "schemaVersion": 1,
  "id": "testenv",
  "name": "Test Environment",
  "version": "1.0.0",
  "kind": "cli",
  "description": "fixture",
  "command": "testenv",
  "entrypoint": "run.sh",
  "environment": {"command": "environment resolve", "options": ["lab"], "captureHosts": ["*.example.test"]},
  "commands": [{"name": "environment resolve", "description": "resolve fixture"}]
}`), 0o600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\ncat >/dev/null\nprintf '%s' '{\"networkEnvironment\":{\"hostsOverrides\":{\"api.example.test\":\"127.0.0.1\"},\"requestHeaderOverrides\":{\"x-test\":[\"1\"]}}}'\n"
	if err := os.WriteFile(filepath.Join(source, "run.sh"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := (extensions.Manager{Root: db.Root, Kind: "cli"}).Install(ctx, source, nil); err != nil {
		t.Fatal(err)
	}
	workspace := "workspace_environment_test"
	if err := db.Put(ctx, "workspace", workspace, workspace, contracts.Workspace{
		WorkspaceID: workspace,
		Name:        "environment test",
		Root:        t.TempDir(),
		Apps:        map[string]string{},
		Policy:      map[string]any{},
		Evidence:    map[string]any{},
		CreatedAt:   store.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	net := netplane.New(db, ev)
	session, err := net.Open(ctx, netplane.Session{
		WorkspaceID: workspace,
		Owner:       contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: "operator_test"},
		Address:     "127.0.0.1:0",
		Rules:       []netplane.Rule{},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = net.CloseSession(context.Background(), workspace, session.SessionID)
	})
	server := &Server{Store: db, Net: net}
	status, err := server.networkEnvironmentSet(ctx, contracts.APIRequest{WorkspaceID: workspace, Params: map[string]any{
		"pluginId":    "testenv",
		"environment": "lab",
	}})
	if err != nil {
		t.Fatal(err)
	}
	if status.PluginID != "testenv" || status.Environment != "lab" || len(status.Options) != 1 || len(status.SuggestedCaptureHosts) != 1 {
		t.Fatalf("status = %#v", status)
	}
	var saved contracts.Workspace
	if _, err := db.Get(ctx, "workspace", workspace, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.NetworkEnvironment == nil || saved.NetworkEnvironment.HostsOverrides["api.example.test"] != "127.0.0.1" {
		t.Fatalf("workspace environment = %#v", saved.NetworkEnvironment)
	}
	if saved.NetworkEnvironmentSelection.PluginID != "testenv" || saved.NetworkEnvironmentSelection.Environment != "lab" {
		t.Fatalf("workspace selection = %#v", saved.NetworkEnvironmentSelection)
	}
	var current contracts.NetworkSession
	if _, err := db.Get(ctx, "network_session", session.SessionID, &current); err != nil {
		t.Fatal(err)
	}
	var binding contracts.Binding
	if _, err := db.Get(ctx, "binding", current.BindingID, &binding); err != nil {
		t.Fatal(err)
	}
	if binding.Environment == nil || binding.Environment.HostsOverrides["api.example.test"] != "127.0.0.1" {
		t.Fatalf("binding environment = %#v", binding.Environment)
	}
	if values := binding.Environment.RequestHeaderOverrides["X-Test"]; len(values) != 1 || values[0] != "1" {
		t.Fatalf("binding headers = %#v", binding.Environment.RequestHeaderOverrides)
	}
	if _, err := server.workspaceOperation(ctx, authz.Principal{}, contracts.APIRequest{WorkspaceID: workspace, Method: "workspace.update", Params: map[string]any{
		"captureHosts": []any{"*.example.test"},
	}}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Get(ctx, "workspace", workspace, &saved); err != nil {
		t.Fatal(err)
	}
	if len(saved.CaptureHosts) != 1 || saved.CaptureHosts[0] != "*.example.test" {
		t.Fatalf("capture hosts = %#v", saved.CaptureHosts)
	}
}
