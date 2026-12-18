package api

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/authz"
)

func TestWorkspaceCreateRejectsLegacyExampleParam(t *testing.T) {
	server := &Server{}
	for _, value := range []any{true, false, nil} {
		_, err := server.dispatch(context.Background(), authz.Operator(), contracts.APIRequest{
			Method: "workspace.create",
			Params: map[string]any{
				"name":    "Test",
				"example": value,
			},
		})
		if err == nil {
			t.Fatalf("workspace.create with example=%v succeeded", value)
		}
		if !strings.Contains(err.Error(), "WORKSPACE_EXAMPLE_UNSUPPORTED") {
			t.Fatalf("workspace.create with example=%v returned %q", value, err)
		}
	}
}

func TestWorkspaceUpdateProtectsManagedLabMapping(t *testing.T) {
	server := newLabTestServer(t)
	record := testLabInstallRecord("1.0.0", "android")
	workspace := seedLabWorkspace(t, server, labApplicationID, map[string]string{
		"android":           "dev.vilox.fixture",
		"android:simulator": "dev.vilox.fixture.sim",
	}, map[string][]byte{
		"apps/existing-android.apk": []byte("android artifact"),
	}, &record)
	update := func(params map[string]any) (any, error) {
		return server.workspaceOperation(context.Background(), authz.Operator(), contracts.APIRequest{
			Method:      "workspace.update",
			WorkspaceID: workspace.WorkspaceID,
			Params:      params,
		})
	}
	rejected := []map[string]any{
		{"workspaceId": workspace.WorkspaceID, "appId": "com.wrong.app"},
		{"workspaceId": workspace.WorkspaceID, "apps": map[string]string{"android": "com.wrong.app"}},
		{"workspaceId": workspace.WorkspaceID, "apps": map[string]string{"android:simulator": "dev.vilox.fixture.sim"}},
		{"workspaceId": workspace.WorkspaceID, "apps": map[string]string{"android": "dev.vilox.fixture", "ios": "dev.vilox.fixture"}},
	}
	for _, params := range rejected {
		if _, err := update(params); err == nil || !strings.Contains(err.Error(), "LAB_APPLICATION_MANAGED") {
			t.Fatalf("workspace.update %#v returned %v, want LAB_APPLICATION_MANAGED", params, err)
		}
	}
	raw, err := update(map[string]any{
		"workspaceId": workspace.WorkspaceID,
		"apps": map[string]string{
			"android":           "dev.vilox.fixture",
			"android:simulator": "dev.vilox.fixture.sim",
			"ios:simulator":     "com.example.ios.sim",
		},
	})
	if err != nil {
		t.Fatalf("workspace.update allowed extra override: %v", err)
	}
	allowed := raw.(contracts.Workspace)
	if allowed.AppID != labApplicationID ||
		allowed.Apps["android"] != "dev.vilox.fixture" ||
		allowed.Apps["android:simulator"] != "dev.vilox.fixture.sim" ||
		allowed.Apps["ios:simulator"] != "com.example.ios.sim" {
		t.Fatalf("allowed update result = %#v", allowed)
	}

	corrupt, err := server.workspace(context.Background(), workspace.WorkspaceID)
	if err != nil {
		t.Fatalf("load lab workspace: %v", err)
	}
	corrupt.AppID = "com.wrong.app"
	corrupt.Apps = map[string]string{
		"android":           "com.wrong.app",
		"android:simulator": "dev.vilox.fixture.sim",
	}
	if err := server.Store.Put(context.Background(), "workspace", corrupt.WorkspaceID, corrupt.WorkspaceID, corrupt); err != nil {
		t.Fatalf("corrupt lab workspace: %v", err)
	}
	repairedRaw, err := update(map[string]any{
		"workspaceId": workspace.WorkspaceID,
		"name":        "Renamed Lab",
	})
	if err != nil {
		t.Fatalf("workspace.update repair: %v", err)
	}
	repaired := repairedRaw.(contracts.Workspace)
	if repaired.Name != "Renamed Lab" || repaired.AppID != labApplicationID ||
		repaired.Apps["android"] != "dev.vilox.fixture" ||
		repaired.Apps["android:simulator"] != "dev.vilox.fixture.sim" {
		t.Fatalf("workspace.update did not repair Lab projection: %#v", repaired)
	}
}

func TestWorkspaceProjectionUsesInstallRecordVersion(t *testing.T) {
	server := newLabTestServer(t)
	record := testLabInstallRecord("1.2.3", "android")
	workspace := seedLabWorkspace(t, server, labApplicationID, map[string]string{
		"android": "dev.vilox.fixture",
	}, map[string][]byte{
		"apps/existing-android.apk": []byte("android artifact"),
		labExampleManifest:          []byte(`{"name":"Lab","case":"cases/first-run.vilox.ts","apps":{"android":"dev.vilox.fixture"}}`),
		labExampleConfig:            []byte(archiveConfig("android", "dev.vilox.fixture", "apps/existing-android.apk")),
		labExampleCase:              []byte(labTestCaseSource),
	}, &record)
	ctx := context.Background()

	got, err := server.workspace(ctx, workspace.WorkspaceID)
	if err != nil {
		t.Fatalf("read recorded Lab workspace: %v", err)
	}
	if got.ExampleVersion != "1.2.3" {
		t.Fatalf("workspace read version = %q, want 1.2.3", got.ExampleVersion)
	}
	listed := listedWorkspace(t, listWorkspacesViaDispatch(t, server), workspace.WorkspaceID)
	if listed.ExampleVersion != "1.2.3" {
		t.Fatalf("workspace list version = %q, want 1.2.3", listed.ExampleVersion)
	}

	raw, err := server.workspaceOperation(ctx, authz.Operator(), contracts.APIRequest{
		Method:      "workspace.update",
		WorkspaceID: workspace.WorkspaceID,
		Params: map[string]any{
			"workspaceId": workspace.WorkspaceID,
			"name":        "Lab Renamed",
			"apps":        map[string]string{"android": "dev.vilox.fixture"},
		},
	})
	if err != nil {
		t.Fatalf("workspace.update recorded Lab: %v", err)
	}
	updated := raw.(contracts.Workspace)
	if updated.Name != "Lab Renamed" || updated.ExampleVersion != "1.2.3" {
		t.Fatalf("workspace.update changed source version or name: %#v", updated)
	}
	var persisted contracts.Workspace
	if _, err := server.Store.Get(ctx, "workspace", workspace.WorkspaceID, &persisted); err != nil {
		t.Fatalf("read stored updated Lab: %v", err)
	}
	if persisted.ExampleVersion != "1.2.3" {
		t.Fatalf("workspace.update persisted version = %q, want 1.2.3", persisted.ExampleVersion)
	}
	got, err = server.workspace(ctx, workspace.WorkspaceID)
	if err != nil || got.ExampleVersion != "1.2.3" {
		t.Fatalf("workspace read after update = %q, err %v", got.ExampleVersion, err)
	}
	listed = listedWorkspace(t, listWorkspacesViaDispatch(t, server), workspace.WorkspaceID)
	if listed.ExampleVersion != "1.2.3" {
		t.Fatalf("workspace list after update = %q, want 1.2.3", listed.ExampleVersion)
	}
}

func TestWorkspaceLegacyLabWithoutRecordHasUnknownVersion(t *testing.T) {
	server := newLabTestServer(t)
	workspace := seedLabWorkspace(t, server, labApplicationID, map[string]string{
		"android": "dev.vilox.fixture",
	}, map[string][]byte{
		"apps/legacy-android.apk": []byte("legacy android artifact"),
		labExampleManifest:        []byte(`{"name":"Lab","case":"cases/first-run.vilox.ts","apps":{"android":"dev.vilox.fixture"}}`),
		labExampleConfig:          []byte(archiveConfig("android", "dev.vilox.fixture", "apps/legacy-android.apk")),
		labExampleCase:            []byte(labTestCaseSource),
	}, nil)
	ctx := context.Background()

	got, err := server.workspace(ctx, workspace.WorkspaceID)
	if err != nil {
		t.Fatalf("read legacy Lab workspace: %v", err)
	}
	if got.ExampleVersion != "" {
		t.Fatalf("legacy workspace read fabricated version %q", got.ExampleVersion)
	}
	listed := listedWorkspace(t, listWorkspacesViaDispatch(t, server), workspace.WorkspaceID)
	if listed.ExampleVersion != "" {
		t.Fatalf("legacy workspace list fabricated version %q", listed.ExampleVersion)
	}
	encoded, err := json.Marshal(listed)
	if err != nil {
		t.Fatalf("marshal legacy workspace: %v", err)
	}
	if bytes.Contains(encoded, []byte(`"exampleVersion"`)) {
		t.Fatalf("legacy workspace JSON contains exampleVersion: %s", encoded)
	}

	raw, err := server.workspaceOperation(ctx, authz.Operator(), contracts.APIRequest{
		Method:      "workspace.update",
		WorkspaceID: workspace.WorkspaceID,
		Params: map[string]any{
			"workspaceId": workspace.WorkspaceID,
			"name":        "Legacy Lab Renamed",
		},
	})
	if err != nil {
		t.Fatalf("workspace.update legacy Lab: %v", err)
	}
	updated := raw.(contracts.Workspace)
	if updated.ExampleVersion != "" {
		t.Fatalf("legacy workspace.update fabricated version %q", updated.ExampleVersion)
	}
	listed = listedWorkspace(t, listWorkspacesViaDispatch(t, server), workspace.WorkspaceID)
	if listed.ExampleVersion != "" {
		t.Fatalf("legacy workspace list after update fabricated version %q", listed.ExampleVersion)
	}
}
