package orchestrator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/workersup"
)

func TestProjectInlineSourceRequiresExplicitSelectionAndRetainsOriginalDraft(t *testing.T) {
	ctx := context.Background()
	o, root := flowArchiveFixture(t)
	config := []byte(`import {defineConfig} from '@vilox/test';export default defineConfig({projects:[{name:'android-main',platform:'android',use:{app:'example.app'}}]});`)
	if err := os.WriteFile(filepath.Join(root, "vilox.config.ts"), config, 0600); err != nil {
		t.Fatal(err)
	}
	draft, err := o.SaveDraft(ctx, "export-workspace", "", "exact source", generatedUIFlow, "typescript", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	caseID := draft["caseId"].(string)
	var before json.RawMessage
	revision, err := o.Store.GetInWorkspace(ctx, "case_draft", caseID, "export-workspace", &before)
	if err != nil {
		t.Fatal(err)
	}
	source := draft["source"].(string)
	for _, collect := range []func() error{
		func() error {
			_, err := o.TryDraft(ctx, "export-workspace", caseID, revision, []string{"device"}, nil, "")
			return err
		},
		func() error {
			_, err := o.QualifyDraft(ctx, "export-workspace", caseID, revision, []string{"device"}, nil, "")
			return err
		},
		func() error { _, err := o.Freeze(ctx, "export-workspace", caseID, "", &revision, ""); return err },
	} {
		var author *workersup.AuthorError
		if err := collect(); !errors.As(err, &author) || author.Phase != "collect" {
			t.Fatal("draft source entry inferred a project", err)
		}
	}
	for _, selection := range []string{"", "missing", "android-main"} {
		definition, err := o.collectTypeScript(ctx, "export-workspace", nil, &source, nil, selection)
		if selection == "android-main" {
			if err != nil {
				t.Fatal(err)
			}
			selected := definition.Config["selectedProject"].(map[string]any)
			if selected["name"] != selection {
				t.Fatal(definition.Config)
			}
			body, err := os.ReadFile(definition.SnapshotPath)
			var snapshot workersup.Snapshot
			if err != nil || json.Unmarshal(body, &snapshot) != nil || snapshot.SourceGraph["__vilox_draft__.vilox.ts"] != workersup.Hash([]byte(source)) || snapshot.SourceGraph["vilox.config.ts"] != workersup.Hash(config) {
				t.Fatal("source project lost the exact config/source closure", err, snapshot.SourceGraph)
			}
		} else {
			var author *workersup.AuthorError
			if !errors.As(err, &author) || author.Phase != "collect" {
				t.Fatal("source path did not enforce explicit declared project", err)
			}
		}
	}
	var after json.RawMessage
	current, err := o.Store.GetInWorkspace(ctx, "case_draft", caseID, "export-workspace", &after)
	if err != nil || current != revision || !bytes.Equal(before, after) {
		t.Fatal("project selection rewrote the original draft revision", current, revision, err)
	}
	for _, kind := range []string{"run", "hold", "attempt", "input"} {
		rows, err := o.Store.List(ctx, kind, "export-workspace")
		if err != nil || len(rows) != 0 {
			t.Fatal("source collection acquired an execution owner", kind, len(rows), err)
		}
	}
	version, err := o.Freeze(ctx, "export-workspace", caseID, "", &revision, "android-main")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.Freeze(ctx, "export-workspace", "", version.DefinitionHash, nil, "android-main"); err == nil || err.Error() != "FROZEN_PROJECT_SELECTION_NOT_ALLOWED" {
		t.Fatal("frozen collection accepted a live project override", err)
	}
	if _, err := o.SubmitVerification(ctx, "export-workspace", "", nil, "", version.DefinitionHash, []string{"device"}, "", nil, nil, false, nil, false, nil, nil, "android-main"); err == nil || err.Error() != "FROZEN_PROJECT_SELECTION_NOT_ALLOWED" {
		t.Fatal("frozen verification accepted a live project override", err)
	}
}

func TestProjectGoalVerificationPropagatesSelectionBeforeDeviceAdmission(t *testing.T) {
	ctx := context.Background()
	o, root := flowArchiveFixture(t)
	workspace := contracts.Workspace{WorkspaceID: "w", Root: root, Apps: map[string]string{"android": "example.app"}, Policy: map[string]any{}}
	if err := o.Store.Put(ctx, "workspace", "w", "w", workspace); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "vilox.config.ts"), []byte(`export default {projects:[{name:'android-main',platform:'android'}]};`), 0600); err != nil {
		t.Fatal(err)
	}
	var err error
	o.Evidence, err = evidence.New(o.Store)
	if err != nil {
		t.Fatal(err)
	}
	o.Authority = authority.New(o.Store, o.Evidence, nil)
	if err := o.Store.Put(ctx, "device", "wrong-platform", "", contracts.Device{DeviceID: "wrong-platform", Platform: "ios"}); err != nil {
		t.Fatal(err)
	}
	gateway, _ := localMockPlanner(t, o, plannerOutput(generatedUIPlan(), nil))
	_, err = o.SubmitVerification(ctx, "w", "Verify greeting", nil, "", "", []string{"wrong-platform"}, "", nil, nil, true, nil, false, nil, gateway, "android-main")
	var verification *VerificationError
	if !errors.As(err, &verification) || verification.Cause.Error() != "PROJECT_DEVICE_PLATFORM_MISMATCH" {
		t.Fatal("goal verification lost its explicit project before device admission", err)
	}
	var request map[string]any
	if _, err := o.Store.GetInWorkspace(ctx, "verification_request", verification.VerificationID, "w", &request); err != nil || request["project"] != "android-main" {
		t.Fatal(request, err)
	}
	definitions, err := o.Store.List(ctx, "definition", "w")
	if err != nil || len(definitions) != 1 {
		t.Fatal("goal did not collect its source using the real project configuration", len(definitions), err)
	}
	var definition workersup.Definition
	if err := json.Unmarshal(definitions[0], &definition); err != nil || definition.Config["selectedProject"].(map[string]any)["name"] != "android-main" {
		t.Fatal(definition.Config, err)
	}
	for _, kind := range []string{"run", "hold", "attempt", "input"} {
		rows, err := o.Store.List(ctx, kind, "w")
		if err != nil || len(rows) != 0 {
			t.Fatal("invalid generated project dispatched", kind, len(rows), err)
		}
	}
}
