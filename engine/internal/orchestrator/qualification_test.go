package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	testdevice "dev.vilox/engine/internal/testsupport/device"
	"dev.vilox/engine/internal/workersup"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

const qualificationSourceTS = `import {test,expect} from '@vilox/test';
test.beforeEach(async context => { await context.app.terminate(); await context.app.launch(); });
test.afterEach(async context => { await context.app.terminate(); });
test('fixed requirement',{requires:{shown:'ui'}},async context=>{
 await expect(context.ui.getByTestId('greeting'),'shown').toHaveText('你好，林同学');
});
`

func actualQualificationDefinition(t *testing.T, source string) workersup.Definition {
	t.Helper()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	bootstrap, err := filepath.Abs("../../../worker/dist/runner.js")
	if err != nil {
		t.Fatal(err)
	}
	sup := &workersup.Supervisor{Store: db, Node: node, Bootstrap: bootstrap}
	t.Cleanup(func() {
		if err := sup.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	definition, err := sup.CollectSource(context.Background(), "w", t.TempDir(), source, map[string]any{"qualification": map[string]any{"caseId": "case", "revision": 1, "mode": "zero-model", "modelPolicy": "forbidden"}, "authoring": map[string]any{"kind": "typescript"}})
	if err != nil {
		t.Fatal(err)
	}
	return definition
}

func TestQualificationRejectsModelDependentAndUnspecifiedLifecycle(t *testing.T) {
	for _, source := range []string{
		`import {test,expect} from '@vilox/test';test('a',{requires:{x:'ui'}},async context=>{await expect(context.ui.getByTestId('a'),'x').toBeVisible()});`,
		`import {test,expect} from '@vilox/test';test.beforeEach(async c=>{await c.app.launch()});test('a',{requires:{x:'ui'}},async context=>{await expect(context.ui.getByTestId('a'),'x').toBeVisible()});`,
		`import {test} from '@vilox/test';test.beforeEach(async c=>{await c.app.launch()});test.afterEach(async c=>{await c.app.terminate()});test('a',{requires:{}},async context=>{});`,
		`import {test} from '@vilox/test';test.beforeEach(async c=>{await c.app.launch()});test.afterEach(async c=>{await c.app.terminate()});test('a',{requires:{x:'ui'}},async context=>{await context.agent.act('inspect')});`,
	} {
		if err := validateQualificationDefinition(actualQualificationDefinition(t, source)); err == nil {
			t.Fatal("unproven source became eligible", source)
		}
	}
	if err := validateQualificationDefinition(actualQualificationDefinition(t, qualificationSourceTS)); err != nil {
		t.Fatal(err)
	}
	o, _, a := liveAgentAttempt(t)
	if err := o.Store.Put(context.Background(), "run", a.RunID, "w", contracts.Run{RunID: a.RunID, WorkspaceID: "w", Kind: "qualification"}); err != nil {
		t.Fatal(err)
	}
	principal := authz.Principal{Kind: "worker", AttemptID: a.AttemptID, Scopes: []string{"attempt"}, Workspaces: []string{"w"}}
	for _, op := range []string{"agent.act", "agent.query", "agent.locate", "agent.check", "agent.readText"} {
		if _, err := o.Op(context.Background(), principal, "w", a.AttemptID, op, map[string]any{}); err == nil || err.Error() != "MODEL_CALLS_FORBIDDEN" {
			t.Fatal(op, err)
		}
	}
}

// Real collector, author runtime, scheduler, API envelope, evidence and input
// ownership run against an explicit test transport, not a mobile acceptance.
func TestQualificationRunsTwoFreshControlledAttemptsAndSealsCoverage(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	device, err := testdevice.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer device.Close()
	a := authority.New(db, ev, []providers.Provider{device})
	if _, err = a.List(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err = a.ProbeControls(ctx); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err = db.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Root: root, Apps: map[string]string{"android": "dev.vilox.fixture"}, Policy: map[string]any{}, Evidence: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	bootstrap, err := filepath.Abs("../../../worker/dist/runner.js")
	if err != nil {
		t.Fatal(err)
	}
	auth := authz.New(db)
	network := netplane.New(db, ev)
	defer network.Close()
	socketDir, err := os.MkdirTemp("/tmp", "vilox-qual-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(socketDir)
	socket := filepath.Join(socketDir, "rpc.sock")
	sup := &workersup.Supervisor{Store: db, Node: node, Bootstrap: bootstrap, Socket: socket}
	defer func() {
		if err := sup.Close(context.Background()); err != nil {
			t.Error(err)
		}
	}()
	o := New(db, a, auth, ev, network, sup)
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		principal, err := auth.Authenticate(r.Context(), r.Header.Get("Authorization"))
		if err != nil {
			http.Error(w, "unauthorized", 401)
			return
		}
		var request contracts.APIRequest
		if json.NewDecoder(r.Body).Decode(&request) != nil || request.Method != "attempt.op" {
			http.Error(w, "invalid", 400)
			return
		}
		result, err := o.Op(r.Context(), principal, request.WorkspaceID, getString(request.Params, "attemptId"), getString(request.Params, "operation"), object(request.Params, "params"))
		w.Header().Set("Content-Type", "application/json")
		if err != nil {
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": err.Error(), "message": err.Error()}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"result": result})
	})}
	go server.Serve(listener)
	defer server.Close()
	draft, err := o.SaveDraft(ctx, "w", "", "fixed requirement", qualificationSourceTS, "typescript", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	run, err := o.QualifyDraft(ctx, "w", draft["caseId"].(string), 1, []string{"fake-device"}, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	defer o.Cancel(context.Background(), "w", run.RunID)
	deadline := time.NewTimer(30 * time.Second)
	defer deadline.Stop()
	for run.SealedAt == "" {
		wake := db.Wake()
		run, err = o.Status(ctx, "w", run.RunID)
		if err != nil {
			t.Fatal(err)
		}
		if run.SealedAt != "" {
			break
		}
		select {
		case <-wake:
		case <-deadline.C:
			t.Fatal("qualification did not finish", run)
		}
	}
	report, err := o.Report(ctx, "w", run.RunID)
	if err != nil {
		t.Fatal(err)
	}
	proof, ok := report["qualification"].(map[string]any)
	if !ok || proof["status"] != "qualified" || len(run.AttemptIDs) != 2 || run.Verdict.Headline != "pass" {
		t.Fatal(run, proof, report)
	}
	for _, id := range run.AttemptIDs {
		var attempt contracts.Attempt
		if _, err := db.Get(ctx, "attempt", id, &attempt); err != nil || attempt.PreviousAttemptID != "" || attempt.RetryReason != "" {
			t.Fatal("qualification was disguised as a retry", attempt, err)
		}
	}
	if versions, err := db.List(ctx, "case_version", "w"); err != nil || len(versions) != 0 {
		t.Fatal("qualification accepted a baseline", versions, err)
	}
	if _, err := o.QualifyDraft(ctx, "w", draft["caseId"].(string), 2, []string{"fake-device"}, nil, ""); !errors.Is(err, store.ErrConflict) {
		t.Fatal("wrong source revision qualified", err)
	}
}

func TestQualificationCoverageSkipsInapplicableCellsButCannotQualifyAnEmptySelection(t *testing.T) {
	definition := actualQualificationDefinition(t, qualificationSourceTS)
	run := contracts.Run{Verdict: contracts.Verdict{Headline: "pass"}}
	attempts := []contracts.Attempt{
		{TestID: "test", DeviceID: "android", Lifecycle: "completed", Verdict: contracts.Verdict{Headline: "pass"}},
		{TestID: "test", DeviceID: "android", Lifecycle: "completed", Verdict: contracts.Verdict{Headline: "pass"}},
	}
	matrix := []CaseResult{
		{TestID: "test", DeviceID: "android", Applicable: true, Verdict: contracts.Verdict{Headline: "pass"}},
		{TestID: "test", DeviceID: "ios", Applicable: false},
	}
	proof, err := qualificationProof(run, definition, attempts, matrix)
	if err != nil || proof["status"] != "qualified" {
		t.Fatal(proof, err)
	}
	coverage := proof["coverage"].([]map[string]any)
	if coverage[1]["state"] != "not_applicable" || coverage[1]["attempts"] != 0 {
		t.Fatal(coverage)
	}
	proof, err = qualificationProof(run, definition, nil, matrix[1:])
	if err != nil || proof["status"] != "not_qualified" {
		t.Fatal("empty coverage became qualified", proof, err)
	}
}
