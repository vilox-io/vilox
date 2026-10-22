package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/testsupport/worker"
	"dev.vilox/engine/internal/workersup"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func verificationFixture(t *testing.T) (*Orchestrator, string) {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	priv := privacy.New(privacy.NewMemoryKeys())
	ev, err := evidence.New(db, priv)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	w := contracts.Workspace{WorkspaceID: "w", Root: root, Policy: map[string]any{}, Privacy: map[string]any{}}
	// There is deliberately no available native transport or provider. Planning
	// must describe this selection without taking control or running an attempt.
	d := contracts.Device{DeviceID: "android", Platform: "android", Kind: "simulator"}
	if err = db.Batch(ctx, []store.Doc{{Kind: "workspace", ID: "w", Workspace: "w", Value: w}, {Kind: "device", ID: "android", Value: d}}, "fixture", "verification", nil); err != nil {
		t.Fatal(err)
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	// This is a collection-protocol fixture, not device acceptance. The real
	// Supervisor verifies and publishes its immutable snapshot; no attempt can
	// run, because this fixture contains only an iOS case and an Android target.
	script := `import fs from 'node:fs';import {createHash} from 'node:crypto';import {fileURLToPath} from 'node:url';
const hash=v=>createHash('sha256').update(v).digest('hex');
if(process.argv[2]!=='collect')throw Error('unexpected worker execution');
const input=JSON.parse(fs.readFileSync(process.argv[3],'utf8'));
// These protocol fixtures contain no UI selectors. Preserve exact Flow bytes
// even though they never execute an author test or native input.
const assets={};const flowSelectors=[];
if(input.flowSource){const source=input.flowSource;assets['case.flow.yaml']={path:'case.flow.yaml',hash:hash(source),base64:Buffer.from(source).toString('base64')};flowSelectors.push({kind:'asset',path:'case.flow.yaml',sourceHash:hash(source),selectors:[]});}
const data={version:'1.0.0',protocolVersion:'1.0.0',runtimeHash:JSON.parse(fs.readFileSync(fileURLToPath(new URL('./runtime.json',import.meta.url)))).sdkHash,bundle:'',bundleHash:hash(''),manifest:[{testId:'ios-case',title:'iOS case',hash:'isolated',options:{platforms:['ios']}}],assets,flowSelectors,config:input.config,sourceGraph:{}};
fs.writeFileSync(process.argv[4],JSON.stringify({...data,hash:hash(JSON.stringify(data))}));console.log('{}');`
	bootstrap := testworker.Write(t, "export const isolatedCollectionProtocol=true;\n", script)
	o := New(db, authority.New(db, ev, priv, nil), nil, ev, nil, &workersup.Supervisor{Store: db, Node: node, Bootstrap: bootstrap}, priv)
	draft, err := o.SaveDraft(ctx, "w", "", "planned test", "case: planned\nsteps: []\n", "flow", nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return o, draft["caseId"].(string)
}

func waitVerificationRun(t *testing.T, o *Orchestrator, id string) contracts.Run {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		run, err := o.Status(context.Background(), "w", id)
		if err != nil {
			t.Fatal(err)
		}
		if run.SealedAt != "" {
			return run
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("isolated run did not seal")
	return contracts.Run{}
}

func TestGoalVerificationDraftWithoutDevicesPreservesContextAndNeverStartsExecution(t *testing.T) {
	for _, selection := range []struct {
		name    string
		devices []string
	}{{"omitted", nil}, {"empty", []string{}}} {
		t.Run(selection.name, func(t *testing.T) {
			ctx := context.Background()
			o, _ := verificationFixture(t)
			workspace, err := o.Workspace(ctx, "w")
			if err != nil {
				t.Fatal(err)
			}
			if err = os.Mkdir(filepath.Join(workspace.Root, ".knowledge"), 0700); err != nil {
				t.Fatal(err)
			}
			for path, content := range map[string]string{"search.ts": "GET https://api.example.test/search returns {items:[]}", ".knowledge/search.md": "No search results renders No results."} {
				if err = os.WriteFile(filepath.Join(workspace.Root, path), []byte(content), 0600); err != nil {
					t.Fatal(err)
				}
			}
			before, err := o.Authority.Device(ctx, "android")
			if err != nil {
				t.Fatal(err)
			}
			gateway, requestBody := localMockPlanner(t, o, plannerOutput(generatedMockFlow, nil))
			expected := map[string]any{"empty": "No results"}
			result, err := o.SubmitVerification(ctx, "w", "Verify search empty state", expected, "", "", selection.devices, nil,
				"Open Search and submit", proposedScopes(), []string{"search.ts"}, []string{".knowledge"}, false, false, false, nil, gateway)
			if err != nil || result["state"] != "draft" || result["run"] != nil || result["plan"] != nil {
				t.Fatal("device-free request did not remain a reviewable draft", result, err)
			}
			draft, ok := result["draft"].(map[string]any)
			if !ok || draft["draft"] != true || draft["source"] != generatedMockFlow || draft["userPath"] != "Open Search and submit" || draft["contextDigest"] == "" || draft["contextRefs"] == nil {
				t.Fatal("draft context was lost", draft)
			}
			assertSameJSON(t, draft["mockScopes"], proposedScopes())
			assertSameJSON(t, draft["expected"], expected)
			for _, want := range []string{"search.ts", "api.example.test/search", ".knowledge/search.md", "Open Search and submit", "No results", "search-response"} {
				if !strings.Contains(requestBody(), want) {
					t.Fatal("planner did not receive supplied context", want)
				}
			}
			var stored map[string]any
			if _, err = o.Store.Get(ctx, "case_draft", draft["caseId"].(string), &stored); err != nil {
				t.Fatal(err)
			}
			assertSameJSON(t, stored, draft)
			verificationID := result["verificationId"].(string)
			status, err := o.VerificationStatus(ctx, "w", verificationID)
			if err != nil || status["state"] != "draft" || status["runId"] != nil || status["plan"] != nil {
				t.Fatal("draft acquired execution state", status, err)
			}
			assertSameJSON(t, status["deviceIds"], []string{})
			assertSameJSON(t, status["mock"], proposedScopes())
			assertSameJSON(t, status["sourceRefs"], []string{"search.ts"})
			assertSameJSON(t, status["knowledgeRoots"], []string{".knowledge"})
			if status["contextDigest"] != draft["contextDigest"] {
				t.Fatal("verification detached from draft context", status)
			}
			report, err := o.VerificationReport(ctx, "w", verificationID)
			if err != nil || report["state"] != "draft" || report["reportAvailable"] != false || report["report"] != nil {
				t.Fatal("draft advertised an execution report", report, err)
			}
			for _, kind := range []string{"run", "run_plan", "run_native_scope", "hold", "input", "attempt", "network_session", "case_version"} {
				rows, listErr := o.Store.List(ctx, kind, "")
				if listErr != nil || len(rows) != 0 {
					t.Fatal("draft planning created execution or frozen state", kind, len(rows), listErr)
				}
			}
			after, err := o.Authority.Device(ctx, "android")
			if err != nil || !reflect.DeepEqual(before, after) {
				t.Fatal("draft planning changed device ownership", before, after, err)
			}
		})
	}
}

func TestVerificationRequiresDevicesForExecutionAndFrozenPlanning(t *testing.T) {
	ctx := context.Background()
	o, caseID := verificationFixture(t)
	version, err := o.Freeze(ctx, "w", caseID, "", draftRevision(t, o, "w", caseID))
	if err != nil {
		t.Fatal(err)
	}
	for _, request := range []struct {
		name, goal, caseID, definition string
		execute                        bool
	}{
		{"new-execution", "Search", "", "", true},
		{"no-goal", "", "", "", false},
		{"case-plan", "", caseID, "", false},
		{"case-plan-with-goal", "Search", caseID, "", false},
		{"definition-plan", "", "", version.DefinitionHash, false},
		{"definition-plan-with-goal", "Search", "", version.DefinitionHash, false},
		{"case-execution", "", caseID, "", true},
		{"definition-execution", "", "", version.DefinitionHash, true},
	} {
		t.Run(request.name, func(t *testing.T) {
			for _, devices := range [][]string{nil, {}} {
				result, submitErr := o.SubmitVerification(ctx, "w", request.goal, nil, request.caseID, request.definition, devices, nil, "", nil, nil, nil, request.execute, false, false, nil, nil)
				if submitErr == nil || submitErr.Error() != "VERIFICATION_DEVICES_REQUIRED" || result != nil {
					t.Fatal("missing explicit target was accepted", result, submitErr)
				}
			}
		})
	}
	for _, devices := range [][]string{{""}, {"android", "android"}} {
		if _, err = o.SubmitVerification(ctx, "w", "Search", nil, "", "", devices, nil, "", nil, nil, nil, false, false, false, nil, nil); err == nil || err.Error() != "VERIFICATION_DEVICE_SELECTION_INVALID" {
			t.Fatal("invalid explicit device selection accepted for draft", devices, err)
		}
	}
	for _, kind := range []string{"verification_request", "run", "run_plan", "hold", "input", "attempt", "network_session"} {
		rows, listErr := o.Store.List(ctx, kind, "")
		if listErr != nil || len(rows) != 0 {
			t.Fatal("rejected selection persisted a task or execution", kind, len(rows), listErr)
		}
	}
}

func TestFrozenVerificationPlanningNeverStartsRunAndStatusUsesActualLifecycle(t *testing.T) {
	ctx := context.Background()
	o, caseID := verificationFixture(t)
	version, err := o.Freeze(ctx, "w", caseID, "", draftRevision(t, o, "w", caseID))
	if err != nil {
		t.Fatal(err)
	}
	before, err := o.Authority.Device(ctx, "android")
	if err != nil {
		t.Fatal(err)
	}
	for _, selection := range []struct{ caseID, definition string }{{caseID, ""}, {"", version.DefinitionHash}} {
		result, err := o.SubmitVerification(ctx, "w", "", nil, selection.caseID, selection.definition, []string{"android"}, nil, "", nil, nil, nil, false, false, false, nil, nil)
		if err != nil || result["state"] != "planned" {
			t.Fatal("execute=false did not produce a frozen plan", result, err)
		}
		plan, ok := result["plan"].(RunPlan)
		if !ok || plan.RunID != "" || plan.DefinitionHash != version.DefinitionHash || len(plan.Cells) != 1 || plan.Cells[0].DeviceID != "android" || plan.Cells[0].Platform != "android" || plan.Cells[0].Applicable || plan.Hash != runPlanHash(plan) {
			t.Fatal("plan did not describe the actual target matrix", result)
		}
		status, err := o.VerificationStatus(ctx, "w", result["verificationId"].(string))
		if err != nil || status["state"] != "planned" || status["runId"] != nil || status["plan"] == nil {
			t.Fatal(status, err)
		}
	}
	for _, kind := range []string{"run", "run_plan", "run_native_scope", "hold", "input", "attempt"} {
		rows, err := o.Store.List(ctx, kind, "")
		if err != nil || len(rows) != 0 {
			t.Fatal("planning created execution state", kind, len(rows), err)
		}
	}
	after, err := o.Authority.Device(ctx, "android")
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("planning changed device ownership", before, after, err)
	}
	// Execution remains explicit. This all-skipped fixture produces a real
	// sealed incomplete run, not a fabricated successful device result.
	result, err := o.SubmitVerification(ctx, "w", "", nil, caseID, "", []string{"android"}, nil, "", nil, nil, nil, true, false, false, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	run := waitVerificationRun(t, o, result["run"].(contracts.Run).RunID)
	if run.Lifecycle != "finished" || run.Verdict.Headline != "incomplete" {
		t.Fatal(run)
	}
	verificationID := result["verificationId"].(string)
	status, err := o.VerificationStatus(ctx, "w", verificationID)
	if err != nil || status["state"] != run.Lifecycle {
		t.Fatal("status retained stale running state", status, err)
	}
	report, err := o.VerificationReport(ctx, "w", verificationID)
	if err != nil || report["state"] != run.Lifecycle || report["reportAvailable"] != true {
		t.Fatal(report, err)
	}
	var original map[string]any
	if _, err = o.Store.Get(ctx, "verification_request", verificationID, &original); err != nil || original["state"] != "running" {
		t.Fatal("status rewrote original request", original, err)
	}
}

func TestFrozenVerificationPlanRejectsUnfrozenAndForeignDefinitions(t *testing.T) {
	ctx := context.Background()
	o, _ := verificationFixture(t)
	definition, err := o.Collect(ctx, "w", nil, nil, "case: draft\nsteps: []\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = o.SubmitVerification(ctx, "w", "", nil, "", definition.DefinitionHash, []string{"android"}, nil, "", nil, nil, nil, false, false, false, nil, nil)
	if err == nil || err.Error() != "FROZEN_CASE_REQUIRED" {
		t.Fatal("unfrozen definition planned as regression", err)
	}
	definition.WorkspaceID = "foreign"
	definition.DefinitionHash = workersup.DefinitionIdentity("foreign", definition.SnapshotHash, definition.Runtime, nil)
	if err = o.Store.Put(ctx, "definition", definition.DefinitionHash, "foreign", definition); err != nil {
		t.Fatal(err)
	}
	_, err = o.SubmitVerification(ctx, "w", "", nil, "", definition.DefinitionHash, []string{"android"}, nil, "", nil, nil, nil, false, false, false, nil, nil)
	if err == nil || err.Error() != "FORBIDDEN" {
		t.Fatal("foreign definition planned", err)
	}
}

func TestPlannerContextIsFrozenByTryAndFreezeAndSurvivesDraftRevision(t *testing.T) {
	ctx := context.Background()
	o, caseID := verificationFixture(t)
	w, err := o.Workspace(ctx, "w")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(filepath.Join(w.Root, ".knowledge"), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(w.Root, ".knowledge", "search.md")
	if err = os.WriteFile(path, []byte("Search returns the server-provided result."), 0600); err != nil {
		t.Fatal(err)
	}
	bundle, err := o.LoadContext(ctx, "w", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var draft map[string]any
	if _, err = o.Store.Get(ctx, "case_draft", caseID, &draft); err != nil {
		t.Fatal(err)
	}
	draft["contextDigest"], draft["contextRefs"] = bundle.Digest, bundle.Documents
	draft["expected"], draft["userPath"] = map[string]any{"result": "the requested result"}, "Open Search, enter a query, and submit."
	// This fixture write advances the document; its embedded identity must agree.
	draft["revision"] = int64(2)
	if err = o.Store.Put(ctx, "case_draft", caseID, "w", draft); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, []byte("A later implementation has different behavior."), 0600); err != nil {
		t.Fatal(err)
	}
	version, err := o.Freeze(ctx, "w", caseID, "", draftRevision(t, o, "w", caseID))
	if err != nil {
		t.Fatal(err)
	}
	run, err := o.TryDraft(ctx, "w", caseID, *draftRevision(t, o, "w", caseID), []string{"android"})
	if err != nil {
		t.Fatal(err)
	}
	run = waitVerificationRun(t, o, run.RunID)
	if run.DefinitionHash != version.DefinitionHash {
		t.Fatal("try and freeze used different draft context", run.DefinitionHash, version.DefinitionHash)
	}
	var definition workersup.Definition
	if _, err = o.Store.Get(ctx, "definition", version.DefinitionHash, &definition); err != nil {
		t.Fatal(err)
	}
	frozen, ok := definition.Config["planningContext"].(map[string]any)
	if !ok || frozen["contextDigest"] != bundle.Digest || frozen["userPath"] != draft["userPath"] {
		t.Fatal("planner context omitted from immutable definition", definition.Config)
	}
	raw, err := os.ReadFile(definition.SnapshotPath)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := workersup.VerifySnapshot(raw)
	if err != nil || !reflect.DeepEqual(snapshot.Config["planningContext"], frozen) {
		t.Fatal("context did not enter hashed worker snapshot", snapshot.Config, err)
	}
	if _, err = o.SaveDraft(ctx, "w", caseID, "changed", "case: replacement\nsteps: []\n", "flow", nil, nil, draftRevision(t, o, "w", caseID)); err != nil {
		t.Fatal(err)
	}
	report, err := o.Report(ctx, "w", run.RunID)
	if err != nil {
		t.Fatal(err)
	}
	reportedDefinition, _ := report["definition"].(map[string]any)
	if !reflect.DeepEqual(reportedDefinition["planningContext"], frozen) {
		t.Fatal("report read revised draft instead of frozen planning context", reportedDefinition)
	}
	refs := frozen["contextRefs"].([]any)
	if len(refs) != 1 || refs[0].(map[string]any)["text"] != "Search returns the server-provided result." {
		t.Fatal("context was reread from changed source", refs)
	}
	withoutContext, err := draftCollectionConfig(collectionDraft{SourceRefs: []string{}, KnowledgeRoots: []string{}, Expected: map[string]any{"manual": true}, UserPath: "manual"})
	if err != nil || withoutContext["planningContext"] != nil {
		t.Fatal("invented planner context for ordinary case", withoutContext, err)
	}
	var changed collectionDraft
	if _, err = o.Store.Get(ctx, "case_draft", caseID, &changed); err != nil {
		t.Fatal(err)
	}
	if changed.ContextDigest != "" || len(changed.ContextRefs) != 0 {
		t.Fatal("source revision retained stale planner facts", changed)
	}
}

func TestPlannerContextRejectsDamagedDigestBeforeCollect(t *testing.T) {
	ctx := context.Background()
	o, caseID := verificationFixture(t)
	var draft map[string]any
	if _, err := o.Store.Get(ctx, "case_draft", caseID, &draft); err != nil {
		t.Fatal(err)
	}
	draft["contextDigest"] = workersup.Hash([]byte("different context"))
	draft["contextRefs"] = []ContextDocument{}
	// This fixture write advances the document; its embedded identity must agree.
	draft["revision"] = int64(2)
	if err := o.Store.Put(ctx, "case_draft", caseID, "w", draft); err != nil {
		t.Fatal(err)
	}
	if _, err := o.Freeze(ctx, "w", caseID, "", draftRevision(t, o, "w", caseID)); err == nil || err.Error() != "DRAFT_CONTEXT_DIGEST_MISMATCH" {
		t.Fatal("freeze accepted damaged provenance", err)
	}
	if _, err := o.TryDraft(ctx, "w", caseID, *draftRevision(t, o, "w", caseID), []string{"android"}); err == nil || err.Error() != "DRAFT_CONTEXT_DIGEST_MISMATCH" {
		t.Fatal("try accepted damaged provenance", err)
	}
	rows, err := o.Store.List(ctx, "definition", "w")
	if err != nil || len(rows) != 0 {
		t.Fatal("invalid provenance reached collection", len(rows), err)
	}
	if _, err := o.Store.Get(ctx, "case_version", caseID+":1", nil); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("damaged provenance was frozen", err)
	}
}

func TestPlanningContextReportPreservesCausalHashesAndMasksBusinessFields(t *testing.T) {
	ctx := context.Background()
	o, caseID := verificationFixture(t)
	refs := []ContextDocument{{Path: ".knowledge/search.md", SHA256: workersup.Hash([]byte("Search behavior")), Text: "Search behavior"}}
	rawRefs, _ := json.Marshal(refs)
	digest := workersup.Hash(rawRefs)
	var draft map[string]any
	if _, err := o.Store.Get(ctx, "case_draft", caseID, &draft); err != nil {
		t.Fatal(err)
	}
	draft["contextDigest"], draft["contextRefs"] = digest, refs
	draft["expected"] = map[string]any{"contextDigest": digest[:8], "result": "Search behavior"}
	draft["userPath"] = "Search then submit"
	// This fixture write advances the document; its embedded identity must agree.
	draft["revision"] = int64(2)
	if err := o.Store.Put(ctx, "case_draft", caseID, "w", draft); err != nil {
		t.Fatal(err)
	}
	version, err := o.Freeze(ctx, "w", caseID, "", draftRevision(t, o, "w", caseID))
	if err != nil {
		t.Fatal(err)
	}
	w, err := o.Workspace(ctx, "w")
	if err != nil {
		t.Fatal(err)
	}
	for key, secret := range map[string]string{"context": digest[:8], "document": refs[0].SHA256[:8], "business": "Search", "path": "search"} {
		if err = o.Privacy.Keys.Set("secret/"+key, []byte(secret)); err != nil {
			t.Fatal(err)
		}
	}
	w.Policy["secretRefs"] = []any{"keychain:vilox/context", "keychain:vilox/document", "keychain:vilox/business", "keychain:vilox/path"}
	if err = o.Store.Put(ctx, "workspace", "w", "w", w); err != nil {
		t.Fatal(err)
	}
	run, err := o.Start(ctx, "w", version.DefinitionHash, []string{"android"}, "draft", false, false)
	if err != nil {
		t.Fatal(err)
	}
	waitVerificationRun(t, o, run.RunID)
	for _, mode := range []string{"sealed", "protected-view"} {
		var report map[string]any
		if mode == "sealed" {
			_, err = o.Store.Get(ctx, "report", run.RunID, &report)
		} else {
			report, err = o.Report(ctx, "w", run.RunID)
		}
		if err != nil {
			t.Fatal(err)
		}
		definition := report["definition"].(map[string]any)
		planning := definition["planningContext"].(map[string]any)
		contextRefs := planning["contextRefs"].([]any)
		document := contextRefs[0].(map[string]any)
		if planning["contextDigest"] != digest || document["sha256"] != refs[0].SHA256 {
			t.Fatal(mode, "causal context hashes were changed", planning)
		}
		for _, business := range []any{planning["expected"], planning["userPath"], document["text"], document["path"]} {
			encoded, _ := json.Marshal(business)
			if strings.Contains(string(encoded), "Search") || strings.Contains(string(encoded), "search") || strings.Contains(string(encoded), digest[:8]) {
				t.Fatal(mode, "business field bypassed masking", business)
			}
		}
	}
}
