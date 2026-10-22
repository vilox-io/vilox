package api

import (
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/orchestrator"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/testsupport/worker"
	"dev.vilox/engine/internal/workersup"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// Production authenticated API and Supervisor with a collection-protocol
// fixture. Its iOS-only manifest cannot run on Android: this asserts snapshot
// persistence, never real device correctness or successful native execution.
func mockDraftAPI(t *testing.T) (*Server, string) {
	t.Helper()
	s, token := testAPI(t)
	ev, err := evidence.New(s.Store, s.Privacy)
	if err != nil {
		t.Fatal(err)
	}
	s.Evidence = ev
	s.Authority = authority.New(s.Store, ev, s.Privacy, nil)
	root := t.TempDir()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	script := `import fs from 'node:fs';import {createHash} from 'node:crypto';import {fileURLToPath} from 'node:url';
const hash=v=>createHash('sha256').update(v).digest('hex');
if(process.argv[2]!=='collect')throw Error('unexpected worker execution');
const input=JSON.parse(fs.readFileSync(process.argv[3],'utf8'));
// These protocol fixtures contain no UI selectors. Preserve exact Flow bytes
// even though they never execute an author test or native input.
const assets={};const flowSelectors=[];
if(input.flowSource){const source=input.flowSource;assets['case.flow.yaml']={path:'case.flow.yaml',hash:hash(source),base64:Buffer.from(source).toString('base64')};flowSelectors.push({kind:'asset',path:'case.flow.yaml',sourceHash:hash(source),selectors:[]});}
const data={version:'1.0.0',protocolVersion:'1.0.0',runtimeHash:JSON.parse(fs.readFileSync(fileURLToPath(new URL('./runtime.json',import.meta.url)))).sdkHash,bundle:'',bundleHash:hash(''),manifest:[{testId:'ios-only',title:'protocol fixture',hash:'fixture',options:{platforms:['ios']}}],assets,flowSelectors,config:input.config,sourceGraph:{}};
fs.writeFileSync(process.argv[4],JSON.stringify({...data,hash:hash(JSON.stringify(data))}));console.log('{}');`
	bootstrap := testworker.Write(t, "export const collectionProtocolFixture=true;\n", script)
	s.Orchestrator = orchestrator.New(s.Store, s.Authority, s.Auth, ev, nil, &workersup.Supervisor{Store: s.Store, Node: node, Bootstrap: bootstrap}, s.Privacy)
	if err = s.Store.Batch(context.Background(), []store.Doc{{Kind: "workspace", ID: "w", Workspace: "w", Value: contracts.Workspace{WorkspaceID: "w", Root: root, Policy: map[string]any{}, Privacy: map[string]any{}}}, {Kind: "device", ID: "android", Value: contracts.Device{DeviceID: "android", Platform: "android", Kind: "simulator"}}}, "fixture", "mock-draft", nil); err != nil {
		t.Fatal(err)
	}
	return s, token
}
func savedScopeRules() map[string]any {
	return map[string]any{"search": []any{map[string]any{"id": "search-empty", "action": "mock", "method": "GET", "host": "api.example.test", "path": "/search", "status": 200, "body": `{"items":[]}`}}}
}
func jsonEqual(t *testing.T, got, want any) {
	t.Helper()
	a, e := json.Marshal(got)
	if e != nil {
		t.Fatal(e)
	}
	b, e := json.Marshal(want)
	if e != nil {
		t.Fatal(e)
	}
	if string(a) != string(b) {
		t.Fatalf("got %s want %s", a, b)
	}
}
func TestCaseSaveMockEditFreezeTryAndClearViaAPI(t *testing.T) {
	s, token := mockDraftAPI(t)
	ctx := context.Background()
	source := "case: Search\nrequires: {hit: network}\nnetwork: {scope: search}\nsteps:\n  - launch\n  - check: {id: hit, network: {rule: search-empty}}\n"
	save := func(params map[string]any) map[string]any {
		t.Helper()
		status, response := request(t, s, token, "case.save", "w", fmt.Sprintf("%d:%s", time.Now().UnixMilli(), store.ID("mock")), params)
		if status != 200 || response.Error.Code != "" {
			t.Fatal(status, response.Error)
		}
		return response.Result.(map[string]any)
	}
	draft := save(map[string]any{"title": "Search", "source": source, "sourceKind": "flow", "mockScopes": savedScopeRules(), "inputs": map[string]string{"credentials": "test/data.json"}})
	caseID := draft["caseId"].(string)
	// Editing source must preserve omitted Mock and inputs, but cannot carry
	// stale planning context forward or reread code implicitly.
	var stored map[string]any
	if _, err := s.Store.Get(ctx, "case_draft", caseID, &stored); err != nil {
		t.Fatal(err)
	}
	stored["contextDigest"] = "old-context"
	stored["contextRefs"] = []any{}
	if err := s.Store.Put(ctx, "case_draft", caseID, "w", stored); err != nil {
		t.Fatal(err)
	}
	revision, err := s.Store.GetInWorkspace(ctx, "case_draft", caseID, "w", &stored)
	if err != nil {
		t.Fatal(err)
	}
	draft = save(map[string]any{"caseId": caseID, "expectedRevision": revision, "title": "Search edited", "source": source + "# reviewed\n", "sourceKind": "flow"})
	jsonEqual(t, draft["mockScopes"], savedScopeRules())
	jsonEqual(t, draft["inputs"], map[string]string{"credentials": "test/data.json"})
	if draft["contextDigest"] != nil || draft["contextRefs"] != nil {
		t.Fatal("source edit retained stale planning context", draft)
	}
	status, freeze := request(t, s, token, "case.freeze", "w", fmt.Sprintf("%d:%s", time.Now().UnixMilli(), store.ID("mock")), map[string]any{"caseId": caseID, "expectedRevision": draft["revision"]})
	if status != 200 || freeze.Error.Code != "" {
		t.Fatal(status, freeze.Error)
	}
	definitionHash := freeze.Result.(map[string]any)["definitionHash"].(string)
	status, tried := request(t, s, token, "case.tryDraft", "w", fmt.Sprintf("%d:%s", time.Now().UnixMilli(), store.ID("mock")), map[string]any{"caseId": caseID, "expectedRevision": draft["revision"], "deviceIds": []string{"android"}})
	if status != 200 || tried.Error.Code != "" {
		t.Fatal(status, tried.Error)
	}
	var run contracts.Run
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := s.Store.Get(ctx, "run", tried.Result.(map[string]any)["runId"].(string), &run); err != nil {
			t.Fatal(err)
		}
		if run.SealedAt != "" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if run.SealedAt == "" || run.DefinitionHash != definitionHash || run.Verdict.Headline != "incomplete" {
		t.Fatal("expected same snapshot, all-skipped incomplete result", run)
	}
	var def workersup.Definition
	if _, err := s.Store.Get(ctx, "definition", definitionHash, &def); err != nil {
		t.Fatal(err)
	}
	jsonEqual(t, def.Config["mockScopes"], savedScopeRules())
	raw, err := os.ReadFile(def.SnapshotPath)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := workersup.VerifySnapshot(raw)
	if err != nil {
		t.Fatal(err)
	}
	jsonEqual(t, snapshot.Config["mockScopes"], savedScopeRules())
	draft = save(map[string]any{"caseId": caseID, "expectedRevision": draft["revision"], "title": "UI only", "source": "case: UI only\nrequires: {}\nsteps: [launch]\n", "sourceKind": "flow", "mockScopes": map[string]any{}, "inputs": map[string]string{}})
	jsonEqual(t, draft["mockScopes"], map[string]any{})
	jsonEqual(t, draft["inputs"], map[string]string{})
	if _, err = s.Store.Get(ctx, "definition", definitionHash, &def); err != nil {
		t.Fatal(err)
	}
	jsonEqual(t, def.Config["mockScopes"], savedScopeRules())
}
func TestCaseSaveRejectsInvalidRulesAndJSONWithoutUpdatingDraft(t *testing.T) {
	s, token := mockDraftAPI(t)
	valid := map[string]any{"title": "Search", "source": "case: Search\nrequires: {}\nsteps: [launch]\n", "sourceKind": "flow", "mockScopes": savedScopeRules()}
	status, saved := request(t, s, token, "case.save", "w", fmt.Sprintf("%d:%s", time.Now().UnixMilli(), store.ID("mock")), valid)
	if status != 200 || saved.Error.Code != "" {
		t.Fatal(status, saved.Error)
	}
	caseID := saved.Result.(map[string]any)["caseId"].(string)
	var before map[string]any
	if _, err := s.Store.Get(context.Background(), "case_draft", caseID, &before); err != nil {
		t.Fatal(err)
	}
	invalid := []any{
		map[string]any{" ": []any{map[string]any{"id": "r", "action": "pass"}}},
		map[string]any{"s": []any{}},
		map[string]any{"s": []any{map[string]any{"id": "r", "action": "pass", "unexpected": true}}},
		map[string]any{"s": []any{map[string]any{"id": "r", "action": "mock"}}},
		map[string]any{"s": []any{map[string]any{"id": "r", "action": "pass"}, map[string]any{"id": "r", "action": "pass"}}},
		nil, "not-an-object",
	}
	for _, bad := range invalid {
		params := map[string]any{"caseId": caseID, "expectedRevision": saved.Result.(map[string]any)["revision"], "title": "changed", "source": "changed", "sourceKind": "flow", "mockScopes": bad}
		_, response := request(t, s, token, "case.save", "w", fmt.Sprintf("%d:%s", time.Now().UnixMilli(), store.ID("mock")), params)
		if response.Error.Code == "" {
			t.Fatal("invalid Mock accepted", bad)
		}
		var after map[string]any
		if _, err := s.Store.Get(context.Background(), "case_draft", caseID, &after); err != nil {
			t.Fatal(err)
		}
		jsonEqual(t, after, before)
	}
	r := httptest.NewRequest("POST", "/rpc", strings.NewReader(`{"method":"case.save","workspaceId":"w","params":{"mockScopes":`))
	r.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	s.rpc(response, r)
	if response.Code != 400 || !strings.Contains(response.Body.String(), "INVALID_JSON") {
		t.Fatal(response.Code, response.Body.String())
	}
}
