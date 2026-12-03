package orchestrator

import (
	"archive/zip"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
)

type reproFixture struct {
	runID      string
	attemptID  string
	attempt    contracts.Attempt
	testFile   string
	helperFile string
	source     []byte
	helper     []byte
	selection  contracts.NetworkEnvironmentSelection
}

func TestReproExportImportRoundTrip(t *testing.T) {
	ctx := context.Background()
	orchestrator, workspace, root := openReproTestOrchestrator(t, "workspace_repro_export")
	fixture := seedReproFixture(t, ctx, orchestrator, workspace, root)

	exported, err := orchestrator.ExportRepro(ctx, workspace, fixture.runID, fixture.attemptID)
	if err != nil {
		t.Fatal(err)
	}
	prefix := fixture.runID[:8]
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(exported.Path) != filepath.Join(resolvedRoot, ".vilox", "repro") {
		t.Fatalf("archive directory = %s", filepath.Dir(exported.Path))
	}
	if filepath.Base(exported.Path) != "登录失败-"+prefix+".zip" {
		t.Fatalf("archive name = %s", filepath.Base(exported.Path))
	}

	entries := readReproArchive(t, exported.Path)
	for _, name := range []string{
		"repro.json",
		"brief.md",
		"case/cases/login.vilox.ts",
		"case/cases/helpers/flow.ts",
		"mocks/api.example.test/pause-ad.mock.json",
		"mocks/api.example.test/repro.mock.json",
		"mocks/scenes.json",
	} {
		if _, exists := entries[name]; !exists {
			t.Fatalf("archive is missing %s; entries = %v", name, reproArchiveNames(entries))
		}
	}
	if _, exists := entries["case/cases/other.vilox.ts"]; exists {
		t.Fatal("unreferenced case imported into reproduction archive")
	}
	if len(entries["brief.md"]) == 0 {
		t.Fatal("brief.md is empty")
	}
	var documentValue map[string]any
	if err = json.Unmarshal(entries["repro.json"], &documentValue); err != nil {
		t.Fatal(err)
	}
	for _, removed := range []string{"failedSteps", "error", "networkEnvironment", "environment"} {
		if _, exists := documentValue[removed]; exists {
			t.Fatalf("repro.json still contains %s", removed)
		}
	}
	var document contracts.ReproDocument
	if err = contracts.DecodeJSON(entries["repro.json"], &document); err != nil {
		t.Fatal(err)
	}
	if document.RunID != fixture.runID || document.AttemptID != fixture.attemptID || document.TestID != "test-login" {
		t.Fatalf("repro identity = %+v", document)
	}
	if document.Platform != "android" || document.DeviceModel != "Pixel Repo" || document.AppID != "tv.example" {
		t.Fatalf("repro environment facts = %+v", document)
	}
	if !reflect.DeepEqual(document.NetworkEnvironmentSelection, fixture.selection) {
		t.Fatalf("network environment selection = %#v", document.NetworkEnvironmentSelection)
	}
	if document.DescriptorCommits["bapis"] != "commit-abc" {
		t.Fatalf("descriptor commits = %#v", document.DescriptorCommits)
	}
	if !reflect.DeepEqual(document.Attempt, fixture.attempt) {
		t.Fatalf("sealed attempt was not preserved: got %+v, want %+v", document.Attempt, fixture.attempt)
	}

	importRoot := t.TempDir()
	importWorkspace := "workspace_repro_import"
	if err = orchestrator.Store.Put(ctx, "workspace", importWorkspace, importWorkspace, contracts.Workspace{
		WorkspaceID: importWorkspace,
		Name:        "repro import",
		Root:        importRoot,
		Apps:        map[string]string{},
		Policy:      map[string]any{},
		Evidence:    map[string]any{},
	}); err != nil {
		t.Fatal(err)
	}
	imported, err := orchestrator.ImportRepro(ctx, importWorkspace, exported.Path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(imported.CaseIDs, []string{"test-login"}) || imported.SceneID == "" {
		t.Fatalf("import result = %+v", imported)
	}
	if !reflect.DeepEqual(imported.EnvironmentSelection, fixture.selection) {
		t.Fatalf("imported environment selection = %#v", imported.EnvironmentSelection)
	}
	if !reflect.DeepEqual(imported.Attempt, document.Attempt) {
		t.Fatalf("imported attempt = %#v, want %#v", imported.Attempt, document.Attempt)
	}
	caseRoot := filepath.Join(importRoot, "repro", prefix, "cases")
	if body, err := os.ReadFile(filepath.Join(caseRoot, "login.vilox.ts")); err != nil || !reflect.DeepEqual(body, fixture.source) {
		t.Fatalf("imported case source = %q, %v", body, err)
	}
	if body, err := os.ReadFile(filepath.Join(caseRoot, "helpers", "flow.ts")); err != nil || !reflect.DeepEqual(body, fixture.helper) {
		t.Fatalf("imported helper source = %q, %v", body, err)
	}
	if _, err = os.Stat(filepath.Join(caseRoot, "other.vilox.ts")); !os.IsNotExist(err) {
		t.Fatalf("unreferenced source exists after import: %v", err)
	}
	library, err := orchestrator.Net.MockLibrary(ctx, importWorkspace)
	if err != nil {
		t.Fatal(err)
	}
	if len(library.Rules) != 2 {
		t.Fatalf("imported rules = %#v", library.Rules)
	}
	scene := reproMockSceneByID(library.Scenes, imported.SceneID)
	if scene == nil || scene.Name != "复现-"+prefix || len(scene.Selections) != 1 {
		t.Fatalf("imported scene = %#v", scene)
	}
	recordingRule := reproMockRuleByName(library.Rules, "repro")
	if recordingRule == nil || scene.Selections[recordingRule.RuleID] != recordingRule.Responses[0].ResponseID {
		t.Fatalf("recording selection = %#v", scene.Selections)
	}
	if library.ActiveSceneID != "default" {
		t.Fatalf("import activated scene %s", library.ActiveSceneID)
	}
	for _, name := range []string{
		filepath.Join(importRoot, "mocks", "api.example.test", "pause-ad.mock.json"),
		filepath.Join(importRoot, "mocks", "api.example.test", "repro.mock.json"),
		filepath.Join(importRoot, "mocks", "scenes.json"),
	} {
		if _, err = os.Stat(name); err != nil {
			t.Fatalf("merged Mock file %s: %v", name, err)
		}
	}
}

func openReproTestOrchestrator(t *testing.T, workspace string) (*Orchestrator, string, string) {
	t.Helper()
	root := t.TempDir()
	db, err := store.Open(filepath.Join(root, "state"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	evidenceStore, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	network := netplane.New(db, evidenceStore)
	t.Cleanup(func() { _ = network.Close() })
	if err = db.Put(context.Background(), "workspace", workspace, workspace, contracts.Workspace{
		WorkspaceID: workspace,
		Name:        "repro export",
		Root:        root,
		Apps:        map[string]string{"android:physical": "tv.example"},
		Policy:      map[string]any{},
		Evidence:    map[string]any{},
	}); err != nil {
		t.Fatal(err)
	}
	return &Orchestrator{Store: db, Evidence: evidenceStore, Net: network}, workspace, root
}

func seedReproFixture(t *testing.T, ctx context.Context, orchestrator *Orchestrator, workspace, root string) reproFixture {
	t.Helper()
	environment := contracts.NetworkEnvironment{
		HostsOverrides:         map[string]string{"api.example.test": "10.0.0.8"},
		RequestHeaderOverrides: map[string][]string{"x-bilispy-color": {"repro"}},
	}
	selection := contracts.NetworkEnvironmentSelection{
		PluginID:    "testenv",
		Environment: "uat",
		Color:       "blue",
		Overrides:   map[string]string{"x-bilispy-color": "repro"},
	}
	var workspaceRecord contracts.Workspace
	if _, err := orchestrator.Store.Get(ctx, "workspace", workspace, &workspaceRecord); err != nil {
		t.Fatal(err)
	}
	workspaceRecord.NetworkEnvironmentSelection = selection
	if err := orchestrator.Store.Put(ctx, "workspace", workspace, workspace, workspaceRecord); err != nil {
		t.Fatal(err)
	}
	workspaceSnapshot := map[string]any{
		"apps":               map[string]any{"android:physical": "tv.example"},
		"allowedApps":        map[string]any{},
		"backendOrigins":     []any{},
		"networkEnvironment": environment,
	}
	test := workersup.ManifestTest{TestID: "test-login", Title: "登录失败", File: "cases/login.vilox.ts", LineHash: "line-hash", Hash: "test-hash"}
	test.Options.Platforms = []string{"android"}
	test.Options.RuntimeKinds = []string{"physical"}
	source := []byte("import { flow } from \"./helpers/flow\";\nimport { test } from \"@vilox/test\";\ntest(\"登录失败\", async () => { flow; });\n")
	helper := []byte("export const flow = \"checkout\";\n")
	other := []byte("test(\"unrelated\", async () => {});\n")
	sourceFiles := map[string]string{}
	sourceGraph := map[string]string{}
	for name, body := range map[string][]byte{
		"cases/login.vilox.ts":  source,
		"cases/helpers/flow.ts": helper,
		"cases/other.vilox.ts":  other,
	} {
		sourceFiles[name] = base64.StdEncoding.EncodeToString(body)
		sourceGraph[name] = workersup.Hash(body)
	}
	config := map[string]any{"workspaceSnapshot": workspaceSnapshot}
	rawSnapshot := map[string]any{
		"version":         "1",
		"protocolVersion": contracts.ProtocolVersion,
		"bundle":          "",
		"bundleHash":      digest.Hash(nil),
		"manifest":        []workersup.ManifestTest{test},
		"assets":          map[string]any{},
		"config":          config,
		"sourceGraph":     sourceGraph,
		"sourceFiles":     sourceFiles,
	}
	raw, err := json.Marshal(rawSnapshot)
	if err != nil {
		t.Fatal(err)
	}
	snapshotHash, err := workersup.SnapshotHash(raw)
	if err != nil {
		t.Fatal(err)
	}
	rawSnapshot["hash"] = snapshotHash
	raw, err = json.Marshal(rawSnapshot)
	if err != nil {
		t.Fatal(err)
	}
	snapshotPath := filepath.Join(root, "definitions", "def-repro", "snapshot.json")
	if err = os.MkdirAll(filepath.Dir(snapshotPath), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(snapshotPath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	definition := workersup.Definition{
		DefinitionHash: "def-repro",
		SnapshotHash:   snapshotHash,
		WorkspaceID:    workspace,
		SnapshotPath:   snapshotPath,
		Manifest:       []workersup.ManifestTest{test},
		Config:         config,
		CreatedAt:      store.Now(),
	}
	if err = orchestrator.Store.Put(ctx, "definition", definition.DefinitionHash, workspace, definition); err != nil {
		t.Fatal(err)
	}
	if _, err = orchestrator.Net.SaveMockRule(ctx, workspace, "", contracts.MockRule{
		RuleID: "rule-pause",
		Name:   "pause-ad",
		Match:  contracts.MockMatch{Method: "GET", Host: "api.example.test", Path: "/pause"},
		Responses: []contracts.MockResponse{{
			Kind:       "replace",
			ResponseID: "response-pause",
			Name:       "暂停1",
			Status:     200,
			Headers:    map[string][]string{"Content-Type": {"application/json"}},
			Body:       `{"paused":true}`,
			BodyKind:   "json",
		}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err = orchestrator.Net.SaveMockRule(ctx, workspace, "", contracts.MockRule{
		RuleID: "rule-other",
		Name:   "other",
		Match:  contracts.MockMatch{Method: "GET", Host: "api.example.test", Path: "/other"},
		Responses: []contracts.MockResponse{{
			Kind:       "replace",
			ResponseID: "response-other",
			Name:       "other",
			Status:     200,
			Headers:    map[string][]string{"Content-Type": {"application/json"}},
			Body:       `{"other":true}`,
			BodyKind:   "json",
		}},
	}); err != nil {
		t.Fatal(err)
	}

	replay := contracts.NetworkReplayArchive{Version: 1, Entries: []contracts.NetworkReplayEntry{{
		Method:            "GET",
		URL:               "https://api.example.test/repro?x=1",
		RequestBodySHA256: digest.Hash(nil),
		Response:          contracts.NetworkMockResponse{Status: 200, Headers: map[string][]string{"Content-Type": {"application/json"}}, BodyBase64: base64.StdEncoding.EncodeToString([]byte(`{"ok":true}`))},
		SourceFlowID:      "flow-repro",
		SourceBindingID:   "binding-repro",
		EvidenceRefs:      []string{"ev_flow_repro"},
	}}}
	replayRaw, err := json.Marshal(replay)
	if err != nil {
		t.Fatal(err)
	}
	archiveItem, err := orchestrator.Evidence.Put(ctx, workspace, "network_replay_archive", replayRaw)
	if err != nil {
		t.Fatal(err)
	}
	recording := map[string]any{
		"workspaceId":  workspace,
		"recordingId":  "recording-repro",
		"bindingId":    "binding-repro",
		"attemptId":    "attempt-repro",
		"state":        "complete",
		"startedAt":    store.Now(),
		"afterSeq":     0,
		"count":        1,
		"evidenceRefs": []string{"ev_recording_repro"},
		"replay": map[string]any{
			"status":            "available",
			"archiveEvidenceId": archiveItem.EvidenceID,
			"archiveHash":       archiveItem.Hash,
		},
	}
	if err = orchestrator.Store.Put(ctx, "network_recording", "recording-repro", workspace, recording); err != nil {
		t.Fatal(err)
	}

	input := contracts.NativeInput{
		InputID:     "input-mock",
		OwnerID:     "run-repro",
		DeviceID:    "device-repro",
		AttemptID:   "attempt-repro",
		Epoch:       "epoch-1",
		PayloadHash: "payload-hash",
		Operation:   "net.mock",
		StudioState: "planned",
		Settlement:  "settled_ok",
		CreatedAt:   store.Now(),
		SessionID:   "session-repro",
		Payload:     map[string]any{"selections": []any{map[string]any{"ruleName": "pause-ad", "responseName": "暂停1"}}},
	}
	attempt := contracts.Attempt{
		AttemptID:          "attempt-repro",
		RunID:              "run-repro",
		TestID:             "test-login",
		DeviceID:           "device-repro",
		Index:              0,
		Lifecycle:          "failed",
		Checks:             []contracts.CheckResult{{ObligationID: "pause", Required: true, Source: "ui", Method: "deterministic", Status: "fail", Message: "pause banner missing", EvidenceRefs: []string{"ev_check_repro"}, AfterUnknownInput: false}},
		Obligations:        []contracts.Obligation{},
		Inputs:             []contracts.NativeInput{input},
		EvidenceRefs:       []string{"ev_check_repro"},
		EvidenceComplete:   true,
		Verdict:            contracts.Verdict{Headline: "fail", ExitCode: 1, Reasons: []string{"PAUSE_BANNER_MISSING"}, Flags: []string{}},
		SealedAt:           store.Now(),
		StartedAt:          store.Now(),
		FinishedAt:         store.Now(),
		DefinitionHash:     "def-repro",
		CellID:             "cell-repro",
		AssignmentRevision: 1,
		AuthorFailures: []contracts.AuthorFailure{{
			Stage:     "body",
			Index:     1,
			Code:      "CHECK_FAILED",
			CauseCode: "PAUSE_BANNER_MISSING",
			Message:   "pause banner missing",
			Stack:     "at pause (login.vilox.ts:12:3)",
		}},
	}
	run := contracts.Run{
		RunID:           "run-repro",
		WorkspaceID:     workspace,
		DefinitionHash:  "def-repro",
		DeviceIDs:       []string{"device-repro"},
		Kind:            "regression",
		Lifecycle:       "failed",
		AttemptIDs:      []string{attempt.AttemptID},
		Verdict:         contracts.Verdict{Headline: "fail", ExitCode: 1, Reasons: []string{"PAUSE_BANNER_MISSING"}, Flags: []string{}},
		Cleanup:         []contracts.ResourceClosure{},
		CreatedAt:       store.Now(),
		SealedAt:        store.Now(),
		CoverageTargets: []contracts.RunCoverageTarget{},
		Assignments:     []contracts.RunCellAssignment{},
	}
	runValue, err := json.Marshal(run)
	if err != nil {
		t.Fatal(err)
	}
	var runMap map[string]any
	if err = json.Unmarshal(runValue, &runMap); err != nil {
		t.Fatal(err)
	}
	runMap["descriptorCommits"] = map[string]string{"bapis": "commit-abc"}
	device := contracts.Device{DeviceID: "device-repro", PlatformIdentityRef: "device-identity", Platform: "android", Model: "Pixel Repo", OSVersion: "15", Epoch: "epoch-1", Readiness: map[string]contracts.Readiness{}, Capabilities: map[string]contracts.Capability{}, Kind: "physical"}
	payload := map[string]any{
		"version":     "1.0.0",
		"workspaceId": workspace,
		"run":         runMap,
		"attempts":    []contracts.Attempt{attempt},
		"sealedAt":    run.SealedAt,
		"devices":     []contracts.Device{device},
		"deviceSnapshots": []contracts.ReportDeviceSnapshot{
			{Device: device, Phase: "selection", CapturedAt: store.Now()},
			{Device: device, Phase: "attempt_start", CapturedAt: store.Now(), AttemptID: attempt.AttemptID},
		},
		"appReceipts": []contracts.ReportAppReceipt{},
		"definition": map[string]any{
			"definitionHash":    definition.DefinitionHash,
			"manifest":          []workersup.ManifestTest{test},
			"workspaceSnapshot": workspaceSnapshot,
		},
		"nativeInputs":            []contracts.NativeInput{input},
		"nativeInputOrigins":      []contracts.NativeInputOrigin{},
		"retryLinks":              []contracts.NativeRetryLink{},
		"matrix":                  []contracts.CaseResult{},
		"goals":                   []contracts.GoalView{},
		"networkBindingSnapshots": []contracts.NetworkBindingSnapshot{},
	}
	payloadRaw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	report := map[string]any{}
	for key, value := range payload {
		report[key] = value
	}
	report["manifestHash"] = digest.Hash(payloadRaw)
	report["sealedPayloadBase64"] = base64.StdEncoding.EncodeToString(payloadRaw)
	if err = orchestrator.Store.Put(ctx, "report", run.RunID, workspace, report); err != nil {
		t.Fatal(err)
	}
	return reproFixture{runID: run.RunID, attemptID: attempt.AttemptID, attempt: attempt, testFile: test.File, helperFile: "cases/helpers/flow.ts", source: source, helper: helper, selection: selection}
}

func readReproArchive(t *testing.T, archivePath string) map[string][]byte {
	t.Helper()
	reader, err := zip.OpenReader(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	entries := map[string][]byte{}
	for _, file := range reader.File {
		stream, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(stream)
		stream.Close()
		if err != nil {
			t.Fatal(err)
		}
		entries[file.Name] = body
	}
	return entries
}

func reproArchiveNames(entries map[string][]byte) string {
	names := []string{}
	for name := range entries {
		names = append(names, name)
	}
	return strings.Join(names, ", ")
}
