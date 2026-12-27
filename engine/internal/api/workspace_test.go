package api

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/authz"
	"github.com/vilox-io/vilox/engine/internal/rundir"
	"github.com/vilox-io/vilox/engine/internal/store"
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

// Exercise both storage entry points against the real store and disposable
// run directories. A bad last target must not cause a partial first deletion.
func TestWorkspaceRetentionIntegration(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	server := &Server{Store: db}
	w := contracts.Workspace{WorkspaceID: "sample", Name: "Example", Root: t.TempDir()}
	if err := db.Put(ctx, "workspace", w.WorkspaceID, w.WorkspaceID, w); err != nil {
		t.Fatal(err)
	}
	record := func(dir, id string) string {
		t.Helper()
		path := filepath.Join(w.Root, "runs", dir)
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(rundir.Record{RunID: id, Status: rundir.StatusPassed,
			FinishedAt: time.Now().UTC().Add(-10 * 24 * time.Hour).Format(time.RFC3339Nano)})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "run.json"), data, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	first := record("a", "a")
	if err := db.Put(ctx, storageSettingsKind, storageSettingsID, "", map[string]any{"maxBytes": nil}); err != nil {
		t.Fatal(err)
	}
	if _, err := server.CleanupStorage(ctx); err == nil {
		t.Fatal("invalid policy allowed scheduled cleanup")
	}
	const precise = 3<<29 + 17
	set := func(params map[string]any) contracts.StorageStatus {
		t.Helper()
		result, err := server.dispatch(ctx, authz.Operator(), contracts.APIRequest{Method: "engine.storageSet", Params: params})
		if err != nil {
			t.Fatal(err)
		}
		return result.(contracts.StorageStatus)
	}
	set(map[string]any{"retentionDays": 30, "maxBytes": precise})
	if got := set(map[string]any{"retentionDays": 7}); got.Settings.MaxBytes != precise {
		t.Fatalf("partial update changed capacity to %d", got.Settings.MaxBytes)
	}
	record("b", "wrong")
	if _, err := server.dispatch(ctx, authz.Operator(), contracts.APIRequest{Method: "engine.storageCleanup"}); err == nil || !strings.Contains(err.Error(), "RUN_ID_MISMATCH") {
		t.Fatalf("cleanup did not reject mismatched record: %v", err)
	}
	if _, err := os.Stat(first); err != nil {
		t.Fatalf("a valid archive was removed before validating b: %v", err)
	}
	record("b", "b")
	status, err := server.CleanupStorage(ctx)
	if err != nil || status.LastCleanupRemovedRuns != 2 || status.RunCount != 0 {
		t.Fatalf("valid cleanup: %+v, %v", status, err)
	}
}
