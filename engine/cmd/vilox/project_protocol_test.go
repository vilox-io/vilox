package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	productcli "dev.vilox/engine/internal/cli"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/workersup"
)

func TestProductProjectsCollectFreezeAndExecuteImmutableDefinitions(t *testing.T) {
	h := newBlackBoxHost(t, 0)
	workspace := h.workspace(t, "real named projects")
	rpcValue[contracts.Workspace](t, h.desktop, "workspace.update", workspace, map[string]any{"allowedApps": map[string][]string{"android": {"dev.vilox.second"}}})
	source := `import {test,expect} from '@vilox/test';
test.beforeEach(async()=>{});
test('same source under each project',{requires:{greeting:'ui'}},async context=>{await context.app.launch();await expect(context.app.getByTestId('greeting'),'greeting').toHaveText('你好，林同学');});`
	if err := os.WriteFile(filepath.Join(h.root, "projects.vilox.ts"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	config := `import {defineConfig} from '@vilox/test';
export default defineConfig({projects:[
{name:'main',platform:'android',deviceIds:['fake-device-1'],use:{app:'dev.vilox.fixture',network:{vars:{project:'main'}},retry:0}},
{name:'second',platform:'android',deviceIds:['fake-device-2'],use:{app:'dev.vilox.fixture',network:{vars:{project:'second'}},retry:4,recovery:{max:4,baseline:'beforeEach',timeoutMs:400001},timeoutMs:86400001}}
]});`
	if err := os.WriteFile(filepath.Join(h.root, "vilox.config.ts"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	definitions := []workersup.Definition{}
	for index, name := range []string{"main", "second"} {
		args := []string{"projects.vilox.ts", "--project", name}
		if index == 1 {
			args = append(args, "--device", "fake-device-2")
		}
		options, err := productcli.ParseTest(args)
		if err != nil {
			t.Fatal(err)
		}
		var stdout, stderr bytes.Buffer
		if code := executeTestSession(ctx, h.cli, workspace, options, "", &stdout, &stderr, nil); code != 0 {
			t.Fatal(code, stdout.String(), stderr.String())
		}
		var run contracts.Run
		if err = contracts.DecodeJSON(stdout.Bytes(), &run); err != nil || run.SealedAt == "" {
			t.Fatal(stdout.String(), err)
		}
		var definition workersup.Definition
		if _, err = h.db.GetInWorkspace(ctx, "definition", run.DefinitionHash, workspace, &definition); err != nil {
			t.Fatal(err)
		}
		selected, _ := definition.Config["selectedProject"].(map[string]any)
		if selected["name"] != name || definition.Config["projectSelection"] != nil {
			t.Fatal(definition.Config)
		}
		reportRaw, err := h.cli.Call(ctx, "report.get", workspace, map[string]any{"runId": run.RunID})
		if err != nil {
			t.Fatal(err)
		}
		report, err := productcli.SealedReport(reportRaw, workspace, run.RunID)
		if err != nil {
			t.Fatal(err)
		}
		sealedProject, _ := report.Definition["selectedProject"].(map[string]any)
		if sealedProject["name"] != name {
			t.Fatal("original report omitted project identity", report.Definition)
		}
		junit, err := productcli.JUnit(report)
		if err != nil || !bytes.Contains(junit, []byte(`name="vilox.project" value="`+name+`"`)) {
			t.Fatal("project identity missing from CI report", string(junit), err)
		}
		if !reflect.DeepEqual(run.DeviceIDs, []string{[]string{"fake-device-1", "fake-device-2"}[index]}) {
			t.Fatal(run.DeviceIDs)
		}
		var snapshot workersup.Snapshot
		body, err := os.ReadFile(definition.SnapshotPath)
		if err != nil || json.Unmarshal(body, &snapshot) != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(config))
		if snapshot.SourceGraph["vilox.config.ts"] != hex.EncodeToString(sum[:]) || snapshot.SourceFiles["vilox.config.ts"] == "" {
			t.Fatal("project config is not frozen from bundle source bytes", snapshot.SourceGraph)
		}
		definitions = append(definitions, definition)
	}
	if definitions[0].DefinitionHash == definitions[1].DefinitionHash || definitions[0].Manifest[0].TestID != definitions[1].Manifest[0].TestID {
		t.Fatal("projects lost explicit definition identity or changed author test identity", definitions)
	}
	before, err := h.db.List(ctx, "run", workspace)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.cli.Call(ctx, "run.start", workspace, map[string]any{"definitionHash": definitions[0].DefinitionHash, "deviceIds": []string{"fake-device-2"}}); err == nil || cliErrorExit(err) != 64 {
		t.Fatal("direct RPC bypassed the frozen project device set", err)
	}
	after, err := h.db.List(ctx, "run", workspace)
	if err != nil || len(before) != len(after) {
		t.Fatal("rejected frozen project created a run", len(before), len(after), err)
	}
	for index, app := range []string{"dev.vilox.fixture", "dev.vilox.fixture"} {
		snapshot := definitions[index].Config["workspaceSnapshot"].(map[string]any)
		if snapshot["apps"].(map[string]any)["android"] != app || definitions[index].Manifest[0].Options.Network.Vars["project"] != []string{"main", "second"}[index] {
			t.Fatal(definitions[index].Config, definitions[index].Manifest)
		}
	}
	// Starting an existing definition reads its frozen config and source, never
	// the workspace's current project declaration or current primary App.
	if err := os.WriteFile(filepath.Join(h.root, "vilox.config.ts"), []byte(`throw new Error('must not load live configuration for frozen definition');`), 0600); err != nil {
		t.Fatal(err)
	}
	rpcValue[contracts.Workspace](t, h.desktop, "workspace.update", workspace, map[string]any{"apps": map[string]string{"android": "dev.vilox.second"}, "allowedApps": map[string][]string{"android": {"dev.vilox.fixture"}}})
	var stdout, stderr bytes.Buffer
	if code := executeTestSession(ctx, h.cli, workspace, productcli.TestOptions{Definition: definitions[0].DefinitionHash, Devices: []string{"fake-device-1"}}, "", &stdout, &stderr, nil); code != 0 {
		t.Fatal(code, stdout.String(), stderr.String())
	}
	launches := 0
	for _, command := range h.devices.Devices["fake-device-1"].Commands() {
		if command.Operation == "launch" {
			launches++
			if command.Params["app"] != "dev.vilox.fixture" {
				t.Fatal("live workspace replaced the frozen project's App", command)
			}
		}
	}
	if launches != 2 {
		t.Fatal("project did not dispatch both real lifecycle launches", launches)
	}
}

func TestProductProjectSelectionErrorsNeverDispatchOrAcquireDevice(t *testing.T) {
	for _, tc := range []struct{ name, config, project, device string }{
		{"undeclared workspace alias", `{}`, "android", ""},
		{"missing explicit selection", `{projects:[{name:'main',platform:'android',deviceIds:['fake-device-1']}]}`, "", "fake-device-1"},
		{"duplicate name", `{projects:[{name:'same',platform:'android'},{name:'same',platform:'ios'}]}`, "same", "fake-device-1"},
		{"wrong platform", `{projects:[{name:'ios',platform:'ios',deviceIds:['fake-device-1']}]}`, "ios", ""},
		{"outside device set", `{projects:[{name:'main',platform:'android',deviceIds:['fake-device-1']}]}`, "main", "fake-device-2"},
		{"unauthorized App", `{projects:[{name:'main',platform:'android',deviceIds:['fake-device-1'],use:{app:'foreign.app'}}]}`, "main", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newBlackBoxHost(t, 0)
			workspace := h.workspace(t, tc.name)
			rpcValue[contracts.Workspace](t, h.desktop, "workspace.update", workspace, map[string]any{"devices": map[string]string{"android": "fake-device-1"}})
			if err := os.WriteFile(filepath.Join(h.root, "vilox.config.ts"), []byte("export default "+tc.config+";"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(h.root, "projects.vilox.ts"), []byte(`import {test} from '@vilox/test';test('must not dispatch',{requires:{}},async context=>{await context.app.launch();});`), 0600); err != nil {
				t.Fatal(err)
			}
			options := productcli.TestOptions{Files: []string{"projects.vilox.ts"}, Project: tc.project}
			if tc.device != "" {
				options.Devices = []string{tc.device}
			}
			_, err := productcli.StartTest(context.Background(), h.cli, workspace, options)
			if err == nil || cliErrorExit(err) != 64 {
				t.Fatal("invalid project was admitted", err, cliErrorExit(err))
			}
			for _, kind := range []string{"run", "hold", "attempt", "input"} {
				rows, err := h.db.List(context.Background(), kind, workspace)
				if err != nil || len(rows) != 0 {
					t.Fatal("invalid project acquired execution ownership", kind, len(rows), err)
				}
			}
			for _, device := range h.devices.Devices {
				if len(device.Commands()) != 0 {
					t.Fatal("invalid project dispatched a native command", device.Commands())
				}
			}
		})
	}
}

func TestProductSourceProjectsTrialQualifyAndFreezeThroughActualWorker(t *testing.T) {
	h := newBlackBoxHost(t, 0)
	workspace := h.workspace(t, "source project entry points")
	if err := os.WriteFile(filepath.Join(h.root, "vilox.config.ts"), []byte(`export default {projects:[{name:'selected',platform:'android',deviceIds:['fake-device-1']}]};`), 0600); err != nil {
		t.Fatal(err)
	}
	source := `import {test,expect} from '@vilox/test';
test.beforeEach(async context=>{await context.app.launch();});
test.afterEach(async context=>{await context.app.terminate();});
test('source project',{requires:{greeting:'ui'}},async context=>{await expect(context.app.getByTestId('greeting'),'greeting').toHaveText('你好，林同学');});`
	draft := rpcValue[contracts.CaseDraft](t, h.cli, "case.save", workspace, map[string]any{"title": "source project", "source": source, "sourceKind": "typescript"})
	var original json.RawMessage
	if _, err := h.db.GetInWorkspace(context.Background(), "case_draft", draft.CaseID, workspace, &original); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"case.tryDraft", "case.qualify", "case.freeze"} {
		params := map[string]any{"caseId": draft.CaseID, "expectedRevision": draft.Revision}
		if method != "case.freeze" {
			params["deviceIds"] = []string{"fake-device-1"}
		}
		if _, err := h.cli.Call(context.Background(), method, workspace, params); err == nil || cliErrorExit(err) != 64 {
			t.Fatal("source entry inferred an undeclared default selection", method, err)
		}
	}
	for _, method := range []string{"case.tryDraft", "case.qualify"} {
		run := rpcValue[contracts.Run](t, h.cli, method, workspace, map[string]any{"caseId": draft.CaseID, "expectedRevision": draft.Revision, "deviceIds": []string{"fake-device-1"}, "project": "selected"})
		finished := h.waitRun(t, workspace, run.RunID)
		if finished.Verdict.ExitCode != 0 {
			report := rpcValue[contracts.RunReport](t, h.cli, "report.get", workspace, map[string]any{"runId": run.RunID})
			t.Fatal(method, finished.Verdict, report.Attempts)
		}
		report := rpcValue[contracts.RunReport](t, h.cli, "report.get", workspace, map[string]any{"runId": run.RunID})
		if report.Definition["selectedProject"].(map[string]any)["name"] != "selected" || method == "case.qualify" && report.Qualification.Status != "qualified" {
			t.Fatal(method, report.Definition, report.Qualification)
		}
	}
	version := rpcValue[contracts.CaseVersion](t, h.cli, "case.freeze", workspace, map[string]any{"caseId": draft.CaseID, "expectedRevision": draft.Revision, "project": "selected"})
	if _, err := h.cli.Call(context.Background(), "case.freeze", workspace, map[string]any{"collectionId": version.DefinitionHash, "project": "selected"}); err == nil || cliErrorExit(err) != 64 {
		t.Fatal("frozen collection accepted a project override", err)
	}
	for _, params := range []map[string]any{
		{"definitionHash": version.DefinitionHash, "deviceIds": []string{"fake-device-1"}, "execute": false, "project": "selected"},
		{"definitionHash": version.DefinitionHash, "deviceIds": []string{"fake-device-2"}, "execute": false},
	} {
		if _, err := h.cli.Call(context.Background(), "verification.submit", workspace, params); err == nil || cliErrorExit(err) != 64 {
			t.Fatal("frozen planning bypassed project identity/device admission", err)
		}
	}
	planned := rpcValue[map[string]any](t, h.cli, "verification.submit", workspace, map[string]any{"definitionHash": version.DefinitionHash, "deviceIds": []string{"fake-device-1"}, "execute": false})
	if planned["state"] != "planned" || planned["run"] != nil {
		t.Fatal(planned)
	}
	var unchanged json.RawMessage
	if revision, err := h.db.GetInWorkspace(context.Background(), "case_draft", draft.CaseID, workspace, &unchanged); err != nil || revision != draft.Revision || !bytes.Equal(original, unchanged) {
		t.Fatal("execution selection changed a general source draft", revision, err)
	}
}
