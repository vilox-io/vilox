package api

import (
	"archive/zip"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/authz"
	"github.com/vilox-io/vilox/engine/internal/store"
)

func seedDataScopeWorkspace(t *testing.T, server *Server, mutate func(*contracts.Workspace)) contracts.Workspace {
	t.Helper()
	workspace := contracts.Workspace{
		WorkspaceID: "ws-datascope",
		Name:        "Data scope fixture",
		Root:        t.TempDir(),
		AppID:       "reader",
		Apps:        map[string]string{"android": "com.example.reader", "harmony": "com.example.reader"},
		Applications: []contracts.Application{
			{ID: "shop", Name: "Shop", Targets: map[string]string{"android": "com.example.shop", "ios:simulator": "com.example.shop.sim"}},
		},
		BackendOrigins: []string{"http://127.0.0.1:8787"},
		Policy: map[string]any{
			"systemDialogs": "accept",
			"mcp":           map[string]any{"view": true},
		},
		CreatedAt: store.Now(),
	}
	if mutate != nil {
		mutate(&workspace)
	}
	if err := server.Store.Put(context.Background(), "workspace", workspace.WorkspaceID, workspace.WorkspaceID, workspace); err != nil {
		t.Fatalf("seed workspace: %v", err)
	}
	return workspace
}

func newDataScopeServer(t *testing.T) *Server {
	t.Helper()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return &Server{Store: db}
}

func rewriteDataScopeWorkspace(t *testing.T, server *Server, workspaceID string, mutate func(*contracts.Workspace)) contracts.Workspace {
	t.Helper()
	ctx := context.Background()
	workspace, err := server.workspace(ctx, workspaceID)
	if err != nil {
		t.Fatalf("load workspace: %v", err)
	}
	mutate(&workspace)
	if err := server.Store.Put(ctx, "workspace", workspaceID, workspaceID, workspace); err != nil {
		t.Fatalf("rewrite workspace: %v", err)
	}
	return workspace
}

func reviewedScopes(w contracts.Workspace, ids ...string) []map[string]string {
	var reviewed []map[string]string
	for _, id := range ids {
		snapshot, _ := workspaceDataScopeSnapshot(w, id)
		reviewed = append(reviewed, map[string]string{"appId": id, "fingerprint": dataScopeFingerprint(snapshot)})
	}
	return reviewed
}

func callSetDataScope(server *Server, principal authz.Principal, workspaceID string, params map[string]any) (any, error) {
	return server.workspaceOperation(context.Background(), principal, contracts.APIRequest{
		Method:      "workspace.setDataScope",
		WorkspaceID: workspaceID,
		Params:      params,
	})
}

func storedDataScopeEntry(t *testing.T, w contracts.Workspace, appID string) workspaceDataScopeEntry {
	t.Helper()
	scope, ok := w.Policy["dataScope"].(map[string]any)
	if !ok {
		t.Fatalf("policy dataScope missing: %#v", w.Policy)
	}
	list, ok := scope["resettableTest"].([]any)
	if !ok {
		t.Fatalf("resettableTest missing: %#v", scope)
	}
	for _, item := range list {
		entry, err := decodeWorkspaceDataScopeEntry(item)
		if err != nil {
			t.Fatalf("decode stored entry: %v", err)
		}
		if entry.AppID == appID {
			return entry
		}
	}
	t.Fatalf("no stored entry for %q in %#v", appID, list)
	return workspaceDataScopeEntry{}
}

func TestWorkspaceSetDataScopeComputesSnapshot(t *testing.T) {
	server := newDataScopeServer(t)
	workspace := seedDataScopeWorkspace(t, server, nil)

	raw, err := callSetDataScope(server, authz.Operator(), workspace.WorkspaceID, map[string]any{
		"applications": reviewedScopes(workspace, "reader", "shop"),
	})
	if err != nil {
		t.Fatalf("workspace.setDataScope: %v", err)
	}
	updated := raw.(contracts.Workspace)

	reader := storedDataScopeEntry(t, updated, "reader")
	if reader.Packages["android"] != "com.example.reader" || reader.Packages["harmony"] != "com.example.reader" || len(reader.Packages) != 2 {
		t.Fatalf("reader packages snapshot = %#v", reader.Packages)
	}
	shop := storedDataScopeEntry(t, updated, "shop")
	if shop.Packages["ios:simulator"] != "com.example.shop.sim" || len(shop.Packages) != 2 {
		t.Fatalf("shop packages snapshot = %#v", shop.Packages)
	}
	if len(reader.BackendOrigins) != 1 || reader.BackendOrigins[0] != "http://127.0.0.1:8787" {
		t.Fatalf("backendOrigins snapshot = %#v", reader.BackendOrigins)
	}
	if reader.NetworkEnvironmentDigest != "" {
		t.Fatalf("digest present without environment: %#v", reader)
	}
	encoded, err := json.Marshal(updated.Policy["dataScope"])
	if err != nil {
		t.Fatalf("marshal dataScope: %v", err)
	}
	if strings.Contains(string(encoded), "networkEnvironmentSelection") {
		t.Fatalf("selection serialized without environment: %s", encoded)
	}
	if updated.Policy["systemDialogs"] != "accept" {
		t.Fatalf("setDataScope dropped existing policy keys: %#v", updated.Policy)
	}

	reloaded, err := server.workspace(context.Background(), workspace.WorkspaceID)
	if err != nil {
		t.Fatalf("reload workspace: %v", err)
	}
	for _, appID := range []string{"reader", "shop"} {
		_, found, matched, err := resolveWorkspaceDataScope(reloaded, appID)
		if err != nil || !found || !matched {
			t.Fatalf("resolve %q = found %v matched %v err %v", appID, found, matched, err)
		}
	}
	if _, found, _, err := resolveWorkspaceDataScope(reloaded, "missing"); err != nil || found {
		t.Fatalf("resolve missing app = found %v err %v", found, err)
	}
}

func TestWorkspaceSetDataScopeEnvironmentDigest(t *testing.T) {
	server := newDataScopeServer(t)
	workspace := seedDataScopeWorkspace(t, server, func(w *contracts.Workspace) {
		w.NetworkEnvironment = &contracts.NetworkEnvironment{
			HostsOverrides: map[string]string{"qa.local": "127.0.0.1"},
		}
	})

	raw, err := callSetDataScope(server, authz.Operator(), workspace.WorkspaceID, map[string]any{
		"applications": reviewedScopes(workspace, "reader"),
	})
	if err != nil {
		t.Fatalf("workspace.setDataScope: %v", err)
	}
	entry := storedDataScopeEntry(t, raw.(contracts.Workspace), "reader")
	if !reflect.DeepEqual(entry.NetworkEnvironmentSelection, contracts.NetworkEnvironmentSelection{}) {
		t.Fatalf("selection snapshot = %#v", entry.NetworkEnvironmentSelection)
	}
	if !strings.HasPrefix(entry.NetworkEnvironmentDigest, "sha256:") || len(entry.NetworkEnvironmentDigest) != len("sha256:")+64 {
		t.Fatalf("digest shape = %q", entry.NetworkEnvironmentDigest)
	}

	reloaded, err := server.workspace(context.Background(), workspace.WorkspaceID)
	if err != nil {
		t.Fatalf("reload workspace: %v", err)
	}
	if _, found, matched, err := resolveWorkspaceDataScope(reloaded, "reader"); err != nil || !found || !matched {
		t.Fatalf("resolve unchanged environment = found %v matched %v err %v", found, matched, err)
	}

	changed := rewriteDataScopeWorkspace(t, server, workspace.WorkspaceID, func(w *contracts.Workspace) {
		w.NetworkEnvironment.HostsOverrides["extra.local"] = "127.0.0.2"
	})
	if _, found, matched, err := resolveWorkspaceDataScope(changed, "reader"); err != nil || !found || matched {
		t.Fatalf("resolve changed environment = found %v matched %v err %v, want mismatch", found, matched, err)
	}

	workspace = rewriteDataScopeWorkspace(t, server, workspace.WorkspaceID, func(w *contracts.Workspace) {
		w.NetworkEnvironmentSelection = contracts.NetworkEnvironmentSelection{
			PluginID:    "local-env",
			Environment: "reader",
		}
	})

	raw, err = callSetDataScope(server, authz.Operator(), workspace.WorkspaceID, map[string]any{
		"applications": reviewedScopes(workspace, "reader"),
	})
	if err != nil {
		t.Fatalf("workspace.setDataScope plugin environment: %v", err)
	}
	entry = storedDataScopeEntry(t, raw.(contracts.Workspace), "reader")
	if entry.NetworkEnvironmentSelection.PluginID != "local-env" || entry.NetworkEnvironmentSelection.Environment != "reader" {
		t.Fatalf("selection snapshot = %#v", entry.NetworkEnvironmentSelection)
	}
	if !strings.HasPrefix(entry.NetworkEnvironmentDigest, "sha256:") || len(entry.NetworkEnvironmentDigest) != len("sha256:")+64 {
		t.Fatalf("digest shape = %q", entry.NetworkEnvironmentDigest)
	}

	cleared := rewriteDataScopeWorkspace(t, server, workspace.WorkspaceID, func(w *contracts.Workspace) {
		w.NetworkEnvironment = nil
		w.NetworkEnvironmentSelection = contracts.NetworkEnvironmentSelection{}
	})
	if _, found, matched, err := resolveWorkspaceDataScope(cleared, "reader"); err != nil || !found || matched {
		t.Fatalf("resolve removed environment = found %v matched %v err %v, want mismatch", found, matched, err)
	}
}

func TestWorkspaceSetDataScopeHumanRequired(t *testing.T) {
	server := newDataScopeServer(t)
	workspace := seedDataScopeWorkspace(t, server, nil)
	for _, principal := range []authz.Principal{
		authz.Client("mcp"),
		authz.Client("program"),
		authz.Worker("attempt-1"),
	} {
		if _, err := callSetDataScope(server, principal, workspace.WorkspaceID, map[string]any{"applications": reviewedScopes(workspace, "reader")}); err == nil || !strings.Contains(err.Error(), "HUMAN_REQUIRED") {
			t.Fatalf("principal %q error = %v, want HUMAN_REQUIRED", principal.Kind, err)
		}
	}
	stored, err := server.workspace(context.Background(), workspace.WorkspaceID)
	if err != nil {
		t.Fatalf("reload workspace: %v", err)
	}
	if _, exists := stored.Policy["dataScope"]; exists {
		t.Fatalf("non-operator call persisted dataScope: %#v", stored.Policy)
	}
}

func TestWorkspaceSetDataScopeRejectsForgedSnapshots(t *testing.T) {
	server := newDataScopeServer(t)
	workspace := seedDataScopeWorkspace(t, server, nil)
	forged := []map[string]any{
		{"applications": reviewedScopes(workspace, "reader"), "packages": map[string]any{"android": "com.fake"}},
		{"applications": reviewedScopes(workspace, "reader"), "backendOrigins": []any{"http://attacker.example"}},
		{"applications": reviewedScopes(workspace, "reader"), "networkEnvironmentDigest": "sha256:" + strings.Repeat("0", 64)},
		{"applications": reviewedScopes(workspace, "reader"), "resettableTest": []any{}},
		{"applications": reviewedScopes(workspace, "reader"), "dataScope": map[string]any{}},
	}
	for _, params := range forged {
		_, err := callSetDataScope(server, authz.Operator(), workspace.WorkspaceID, params)
		if err == nil || !strings.Contains(err.Error(), "WORKSPACE_DATA_SCOPE_PARAMS_INVALID") {
			t.Fatalf("params %#v error = %v, want WORKSPACE_DATA_SCOPE_PARAMS_INVALID", params, err)
		}
	}
	stored, err := server.workspace(context.Background(), workspace.WorkspaceID)
	if err != nil {
		t.Fatalf("reload workspace: %v", err)
	}
	if _, exists := stored.Policy["dataScope"]; exists {
		t.Fatalf("forged params persisted dataScope: %#v", stored.Policy)
	}
}

func TestWorkspaceSetDataScopeParamShape(t *testing.T) {
	server := newDataScopeServer(t)
	workspace := seedDataScopeWorkspace(t, server, nil)
	cases := []map[string]any{
		{},
		{"applications": reviewedScopes(workspace, "reader"), "clear": true},
		{"clear": false},
		{"clear": "yes"},
		{"applications": []any{}},
		{"applications": "reader"},
		{"applications": nil},
	}
	for _, params := range cases {
		_, err := callSetDataScope(server, authz.Operator(), workspace.WorkspaceID, params)
		if err == nil || !strings.Contains(err.Error(), "WORKSPACE_DATA_SCOPE_PARAMS_INVALID") {
			t.Fatalf("params %#v error = %v, want WORKSPACE_DATA_SCOPE_PARAMS_INVALID", params, err)
		}
	}
}

func TestWorkspaceSetDataScopeDuplicateAndUnknownApp(t *testing.T) {
	server := newDataScopeServer(t)
	workspace := seedDataScopeWorkspace(t, server, nil)
	if _, err := callSetDataScope(server, authz.Operator(), workspace.WorkspaceID, map[string]any{"applications": reviewedScopes(workspace, "reader", "reader")}); err == nil || !strings.Contains(err.Error(), "APPLICATION_DUPLICATE") {
		t.Fatalf("duplicate appIds error = %v, want APPLICATION_DUPLICATE", err)
	}
	if _, err := callSetDataScope(server, authz.Operator(), workspace.WorkspaceID, map[string]any{"applications": reviewedScopes(workspace, "ghost")}); err == nil || !strings.Contains(err.Error(), "APPLICATION_NOT_FOUND") {
		t.Fatalf("unknown appIds error = %v, want APPLICATION_NOT_FOUND", err)
	}
}

func TestWorkspaceSetDataScopeClear(t *testing.T) {
	server := newDataScopeServer(t)
	workspace := seedDataScopeWorkspace(t, server, nil)
	if _, err := callSetDataScope(server, authz.Operator(), workspace.WorkspaceID, map[string]any{"applications": reviewedScopes(workspace, "reader")}); err != nil {
		t.Fatalf("set scope: %v", err)
	}
	raw, err := callSetDataScope(server, authz.Operator(), workspace.WorkspaceID, map[string]any{"clear": true})
	if err != nil {
		t.Fatalf("clear scope: %v", err)
	}
	cleared := raw.(contracts.Workspace)
	if _, exists := cleared.Policy["dataScope"]; exists {
		t.Fatalf("clear left dataScope: %#v", cleared.Policy)
	}
	if cleared.Policy["systemDialogs"] != "accept" {
		t.Fatalf("clear dropped other policy keys: %#v", cleared.Policy)
	}
	if _, err := callSetDataScope(server, authz.Operator(), workspace.WorkspaceID, map[string]any{"clear": true}); err != nil {
		t.Fatalf("clear of absent scope must be idempotent: %v", err)
	}
	reloaded, err := server.workspace(context.Background(), workspace.WorkspaceID)
	if err != nil {
		t.Fatalf("reload workspace: %v", err)
	}
	if _, found, _, err := resolveWorkspaceDataScope(reloaded, "reader"); err != nil || found {
		t.Fatalf("resolve after clear = found %v err %v", found, err)
	}
}

func TestResolveWorkspaceDataScopeMismatchOnDrift(t *testing.T) {
	server := newDataScopeServer(t)
	workspace := seedDataScopeWorkspace(t, server, nil)
	if _, err := callSetDataScope(server, authz.Operator(), workspace.WorkspaceID, map[string]any{"applications": reviewedScopes(workspace, "shop")}); err != nil {
		t.Fatalf("set scope: %v", err)
	}

	packages := rewriteDataScopeWorkspace(t, server, workspace.WorkspaceID, func(w *contracts.Workspace) {
		w.Applications[0].Targets["android"] = "com.example.other"
	})
	if _, found, matched, err := resolveWorkspaceDataScope(packages, "shop"); err != nil || !found || matched {
		t.Fatalf("package drift = found %v matched %v err %v, want mismatch", found, matched, err)
	}

	origins := rewriteDataScopeWorkspace(t, server, workspace.WorkspaceID, func(w *contracts.Workspace) {
		w.Applications[0].Targets["android"] = "com.example.shop"
		w.BackendOrigins = []string{"http://127.0.0.1:8787", "http://127.0.0.1:9999"}
	})
	if _, found, matched, err := resolveWorkspaceDataScope(origins, "shop"); err != nil || !found || matched {
		t.Fatalf("origin drift = found %v matched %v err %v, want mismatch", found, matched, err)
	}

	restored := rewriteDataScopeWorkspace(t, server, workspace.WorkspaceID, func(w *contracts.Workspace) {
		w.BackendOrigins = []string{"http://127.0.0.1:8787"}
	})
	if _, found, matched, err := resolveWorkspaceDataScope(restored, "shop"); err != nil || !found || !matched {
		t.Fatalf("restored mapping = found %v matched %v err %v, want match", found, matched, err)
	}

	removed := rewriteDataScopeWorkspace(t, server, workspace.WorkspaceID, func(w *contracts.Workspace) {
		w.Applications = nil
	})
	if _, found, matched, err := resolveWorkspaceDataScope(removed, "shop"); err != nil || !found || matched {
		t.Fatalf("removed app = found %v matched %v err %v, want declared but unmatched", found, matched, err)
	}
}

func TestValidateWorkspaceDataScopeStrictShape(t *testing.T) {
	server := newDataScopeServer(t)
	base := seedDataScopeWorkspace(t, server, nil)
	validEntry := func(mutate func(*workspaceDataScopeEntry)) map[string]any {
		entry := workspaceDataScopeEntry{
			AppID:          "shop",
			Packages:       map[string]string{"android": "com.example.shop"},
			BackendOrigins: []string{"http://127.0.0.1:8787"},
		}
		if mutate != nil {
			mutate(&entry)
		}
		raw, err := json.Marshal(entry)
		if err != nil {
			t.Fatalf("marshal entry: %v", err)
		}
		var stored any
		if err := json.Unmarshal(raw, &stored); err != nil {
			t.Fatalf("normalize entry: %v", err)
		}
		return map[string]any{"resettableTest": []any{stored}}
	}
	validate := func(scope any) error {
		workspace, err := server.workspace(context.Background(), base.WorkspaceID)
		if err != nil {
			t.Fatalf("load workspace: %v", err)
		}
		workspace.Policy = map[string]any{"dataScope": scope}
		return validateWorkspaceDataScope(workspace)
	}

	for name, scope := range map[string]any{
		"not an object":       "nope",
		"unknown key":         map[string]any{"resettableTest": []any{}, "forged": true},
		"missing list":        map[string]any{},
		"empty list":          map[string]any{"resettableTest": []any{}},
		"list wrong type":     map[string]any{"resettableTest": "reader"},
		"entry unknown field": map[string]any{"resettableTest": []any{map[string]any{"appId": "shop", "packages": map[string]any{}, "backendOrigins": []any{}, "packages2": map[string]any{}}}},
	} {
		if err := validate(scope); err == nil || !strings.Contains(err.Error(), "INVALID_DATA_SCOPE_POLICY") {
			t.Fatalf("%s error = %v, want INVALID_DATA_SCOPE_POLICY", name, err)
		}
	}

	if err := validate(validEntry(func(e *workspaceDataScopeEntry) { e.AppID = "ghost" })); err == nil || !strings.Contains(err.Error(), "INVALID_DATA_SCOPE_POLICY") {
		t.Fatalf("unknown app error = %v", err)
	}
	if err := validate(validEntry(func(e *workspaceDataScopeEntry) { e.AppID = "1bad" })); err == nil || !strings.Contains(err.Error(), "INVALID_DATA_SCOPE_POLICY") {
		t.Fatalf("invalid appId error = %v", err)
	}
	if err := validate(validEntry(func(e *workspaceDataScopeEntry) { e.Packages = nil })); err == nil || !strings.Contains(err.Error(), "packages required") {
		t.Fatalf("missing packages error = %v", err)
	}
	if err := validate(validEntry(func(e *workspaceDataScopeEntry) { e.Packages["android"] = "not a package!!" })); err == nil || !strings.Contains(err.Error(), "INVALID_DATA_SCOPE_POLICY") {
		t.Fatalf("invalid package error = %v", err)
	}
	if err := validate(validEntry(func(e *workspaceDataScopeEntry) { e.Packages = map[string]string{} })); err == nil || !strings.Contains(err.Error(), "packages empty") {
		t.Fatalf("empty packages error = %v", err)
	}
	if err := validate(validEntry(func(e *workspaceDataScopeEntry) { e.Packages = map[string]string{"windows": "com.example.shop"} })); err == nil || !strings.Contains(err.Error(), "packages invalid") {
		t.Fatalf("unknown platform key error = %v", err)
	}
	if err := validate(validEntry(func(e *workspaceDataScopeEntry) { e.BackendOrigins = nil })); err == nil || !strings.Contains(err.Error(), "backendOrigins required") {
		t.Fatalf("missing backendOrigins error = %v", err)
	}
	if err := validate(validEntry(func(e *workspaceDataScopeEntry) {
		e.NetworkEnvironmentSelection = contracts.NetworkEnvironmentSelection{PluginID: "local-env"}
		e.NetworkEnvironmentDigest = "sha256:zz"
	})); err == nil || !strings.Contains(err.Error(), "networkEnvironmentDigest invalid") {
		t.Fatalf("bad digest error = %v", err)
	}
	if err := validate(validEntry(func(e *workspaceDataScopeEntry) {
		e.NetworkEnvironmentSelection = contracts.NetworkEnvironmentSelection{PluginID: "local-env"}
	})); err == nil || !strings.Contains(err.Error(), "requires digest") {
		t.Fatalf("selection without digest error = %v", err)
	}
	if err := validate(validEntry(func(e *workspaceDataScopeEntry) {
		e.NetworkEnvironmentDigest = "sha256:" + strings.Repeat("a", 64)
	})); err != nil {
		t.Fatalf("manual digest-only entry rejected: %v", err)
	}
	if err := validate(validEntry(nil)); err != nil {
		t.Fatalf("valid entry rejected: %v", err)
	}

	duplicate := validEntry(nil)
	entries := duplicate["resettableTest"].([]any)
	duplicate["resettableTest"] = append(entries, entries[0])
	if err := validate(duplicate); err == nil || !strings.Contains(err.Error(), "APPLICATION_DUPLICATE") {
		t.Fatalf("duplicate entry error = %v, want APPLICATION_DUPLICATE", err)
	}
}

func TestWorkspaceUpdateIgnoresPolicyParam(t *testing.T) {
	server := newDataScopeServer(t)
	workspace := seedDataScopeWorkspace(t, server, nil)
	if _, err := callSetDataScope(server, authz.Operator(), workspace.WorkspaceID, map[string]any{"applications": reviewedScopes(workspace, "reader")}); err != nil {
		t.Fatalf("set scope: %v", err)
	}
	raw, err := server.workspaceOperation(context.Background(), authz.Operator(), contracts.APIRequest{
		Method:      "workspace.update",
		WorkspaceID: workspace.WorkspaceID,
		Params: map[string]any{
			"name": "Renamed",
			"policy": map[string]any{
				"dataScope": map[string]any{"resettableTest": []any{map[string]any{
					"appId":          "shop",
					"packages":       map[string]any{"android": "com.fake"},
					"backendOrigins": []any{},
				}}},
			},
		},
	})
	if err != nil {
		t.Fatalf("workspace.update: %v", err)
	}
	updated := raw.(contracts.Workspace)
	entry, found, matched, err := resolveWorkspaceDataScope(updated, "reader")
	if err != nil || !found || !matched {
		t.Fatalf("existing scope after update = found %v matched %v err %v", found, matched, err)
	}
	if entry.Packages["android"] != "com.example.reader" {
		t.Fatalf("update rewrote scope entry: %#v", entry)
	}
	if _, found, _, err := resolveWorkspaceDataScope(updated, "shop"); err != nil || found {
		t.Fatalf("update smuggled shop scope = found %v err %v", found, err)
	}
}

func TestWorkspaceCreateDropsDataScopePolicy(t *testing.T) {
	server := newDataScopeServer(t)
	raw, err := server.workspaceOperation(context.Background(), authz.Operator(), contracts.APIRequest{
		Method: "workspace.create",
		Params: map[string]any{
			"name":  "Created",
			"appId": "reader",
			"apps":  map[string]any{"android": "com.example.reader"},
			"policy": map[string]any{
				"dataScope": map[string]any{"resettableTest": []any{map[string]any{
					"appId":          "reader",
					"packages":       map[string]any{"android": "com.fake"},
					"backendOrigins": []any{},
				}}},
			},
		},
	})
	if err != nil {
		t.Fatalf("workspace.create: %v", err)
	}
	created := raw.(contracts.Workspace)
	if _, exists := created.Policy["dataScope"]; exists {
		t.Fatalf("workspace.create carried dataScope: %#v", created.Policy)
	}
	if _, found, _, err := resolveWorkspaceDataScope(created, "reader"); err != nil || found {
		t.Fatalf("resolve created workspace = found %v err %v", found, err)
	}
}

func TestWorkspaceExportImportDropsDataScope(t *testing.T) {
	server := newDataScopeServer(t)
	workspace := seedDataScopeWorkspace(t, server, nil)
	if _, err := callSetDataScope(server, authz.Operator(), workspace.WorkspaceID, map[string]any{"applications": reviewedScopes(workspace, "reader")}); err != nil {
		t.Fatalf("set scope: %v", err)
	}
	granted, err := server.workspace(context.Background(), workspace.WorkspaceID)
	if err != nil {
		t.Fatalf("reload workspace: %v", err)
	}

	archive, err := exportWorkspaceArchive(server.Store, granted)
	if err != nil {
		t.Fatalf("export workspace: %v", err)
	}
	reader, err := zip.OpenReader(archive)
	if err != nil {
		t.Fatalf("open archive: %v", err)
	}
	var manifestEntry *zip.File
	for _, item := range reader.File {
		if item.Name == workspaceTransferManifest {
			manifestEntry = item
		}
	}
	if manifestEntry == nil {
		reader.Close()
		t.Fatalf("archive misses %s", workspaceTransferManifest)
	}
	manifestBytes, err := readWorkspaceZipFile(manifestEntry)
	reader.Close()
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	if strings.Contains(string(manifestBytes), "dataScope") {
		t.Fatalf("export manifest carries dataScope: %s", manifestBytes)
	}
	if strings.Contains(string(manifestBytes), "resettableTest") {
		t.Fatalf("export manifest carries resettableTest: %s", manifestBytes)
	}

	imported, err := importWorkspaceArchive(context.Background(), server.Store, archive, "Imported")
	if err != nil {
		t.Fatalf("import workspace: %v", err)
	}
	if _, exists := imported.Policy["dataScope"]; exists {
		t.Fatalf("imported workspace carries dataScope: %#v", imported.Policy)
	}
	if _, found, _, err := resolveWorkspaceDataScope(imported, "reader"); err != nil || found {
		t.Fatalf("resolve imported workspace = found %v err %v", found, err)
	}
}

func TestWorkspaceImportRejectsSmuggledDataScope(t *testing.T) {
	server := newDataScopeServer(t)
	archive := filepath.Join(t.TempDir(), "smuggled.vilox-workspace.zip")
	file, err := os.Create(archive)
	if err != nil {
		t.Fatalf("create archive: %v", err)
	}
	writer := zip.NewWriter(file)
	entry, err := writer.Create(workspaceTransferManifest)
	if err != nil {
		t.Fatalf("create manifest entry: %v", err)
	}
	manifest := `{"schemaVersion":1,"name":"Smuggled","apps":{},"dataScope":{"resettableTest":[]},"files":[]}`
	if _, err := entry.Write([]byte(manifest)); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close zip writer: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("close archive: %v", err)
	}
	if _, err := importWorkspaceArchive(context.Background(), server.Store, archive, ""); err == nil || !strings.Contains(err.Error(), "WORKSPACE_IMPORT_MANIFEST_INVALID") {
		t.Fatalf("smuggled import error = %v, want WORKSPACE_IMPORT_MANIFEST_INVALID", err)
	}
}
