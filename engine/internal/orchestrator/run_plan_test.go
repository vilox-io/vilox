package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/testsupport/device"
	"dev.vilox/engine/internal/testsupport/worker"
	"dev.vilox/engine/internal/workersup"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"
)

func TestRunPlanFreezesOnlyExplicitlySelectedOriginalTests(t *testing.T) {
	manifest := []workersup.ManifestTest{{TestID: "passed", Title: "already passed"}, {TestID: "failed", Title: "failed case"}}
	definition := workersup.Definition{Manifest: manifest, Config: map[string]any{"run": map[string]any{"testIds": []string{"failed"}}}}
	run := contracts.Run{RunID: "focused", WorkspaceID: "w", DefinitionHash: "frozen", DeviceIDs: []string{"android"}}
	plan, err := makeRunPlan(run, definition, map[string]contracts.Device{"android": {Platform: "android", Kind: "simulator"}})
	if err != nil || len(plan.Cells) != 1 || plan.Cells[0].TestID != "failed" || !plan.Cells[0].Applicable || plan.Hash != runPlanHash(plan) {
		t.Fatal("focused plan changed or expanded selected work", plan, err)
	}
	if !reflect.DeepEqual(definition.Manifest, manifest) {
		t.Fatal("selection rewrote the frozen author manifest")
	}
	for _, ids := range []any{nil, []string{}, []string{"failed", "failed"}, []string{"missing"}, []string{""}, []any{17}, "failed"} {
		definition.Config["run"] = map[string]any{"testIds": ids}
		if _, err := makeRunPlan(run, definition, map[string]contracts.Device{}); err == nil {
			t.Fatal("invalid selection became a run", ids)
		}
	}
}

func TestCancelledDeviceAfterSuccessfulWorkerRetainsUnstartedCase(t *testing.T) {
	ctx := context.Background()
	s, e := store.Open(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	keys := privacy.NewMemoryKeys()
	p := privacy.New(keys)
	ev, e := evidence.New(s, p)
	if e != nil {
		t.Fatal(e)
	}
	fakeProvider, e := testdevice.New(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer fakeProvider.Close()
	auth := authz.New(s, keys)
	a := authority.New(s, ev, p, []providers.Provider{fakeProvider})
	if _, e = a.List(ctx, true); e != nil {
		t.Fatal(e)
	}
	if e = a.ProbeControls(ctx); e != nil {
		t.Fatal(e)
	}
	net := netplane.New(s, ev, p)
	defer net.Close()
	node, e := exec.LookPath("node")
	if e != nil {
		t.Fatal(e)
	}
	bootstrap := testworker.Write(t, "export const audit=true;\n", `import fs from 'node:fs';const s=JSON.parse(fs.readFileSync(process.argv[3],'utf8'));const t=s.manifest.find(t=>t.testId===process.argv[4]);await new Promise(r=>setTimeout(r,120));console.log(JSON.stringify({testId:t.testId,hash:t.hash,status:'completed',error:'',fenced:false}));`)
	sup := &workersup.Supervisor{Store: s, Node: node, Bootstrap: bootstrap}
	id, e := sup.Identity(ctx)
	if e != nil {
		t.Fatal(e)
	}
	one := workersup.ManifestTest{TestID: "one", Title: "first", Hash: "first"}
	one.Options.Requires = map[string]json.RawMessage{"visible": json.RawMessage(`"ui"`)}
	one.Options.TimeoutMs = 3000
	two := one
	two.TestID = "two"
	two.Title = "second"
	two.Hash = "second"
	excluded := one
	excluded.TestID, excluded.Title, excluded.Hash = "already-passed", "not selected", "not-selected"
	config := map[string]any{"run": map[string]any{"testIds": []string{"one", "two"}}, "workspaceSnapshot": map[string]any{"apps": map[string]any{"android": "dev.vilox.fixture"}}}
	snap := workersup.Snapshot{FlowSelectors: json.RawMessage(`[]`), Version: "1.0.0", ProtocolVersion: "1.0.0", RuntimeHash: id.SDKHash, BundleHash: workersup.Hash(nil), Manifest: []workersup.ManifestTest{excluded, one, two}, Config: config}
	raw, _ := json.Marshal(snap)
	suffix := `,"hash":""}`
	if string(raw[len(raw)-len(suffix):]) != suffix {
		t.Fatal(string(raw))
	}
	snap.Hash = workersup.Hash(append(raw[:len(raw)-len(suffix)], '}'))
	raw, _ = json.Marshal(snap)
	path := filepath.Join(t.TempDir(), "snapshot.json")
	if e = os.WriteFile(path, raw, 0400); e != nil {
		t.Fatal(e)
	}
	def := workersup.Definition{WorkspaceID: "w", SnapshotPath: path, SnapshotHash: workersup.Hash(raw), Runtime: id, Manifest: snap.Manifest, Config: config}
	def.DefinitionHash = workersup.DefinitionIdentity("w", def.SnapshotHash, id, nil)
	w := contracts.Workspace{WorkspaceID: "w", Apps: map[string]string{"android": "dev.vilox.fixture"}, Policy: map[string]any{}, Privacy: map[string]any{}}
	if e = s.Put(ctx, "workspace", "w", "w", w); e != nil {
		t.Fatal(e)
	}
	if e = s.Put(ctx, "definition", def.DefinitionHash, "w", def); e != nil {
		t.Fatal(e)
	}
	if e = s.Put(ctx, "case_version", "case:1", "w", contracts.CaseVersion{WorkspaceID: "w", CaseID: "case", Version: 1, DefinitionHash: def.DefinitionHash}); e != nil {
		t.Fatal(e)
	}
	o := New(s, a, auth, ev, net, sup, p)
	r, e := o.Start(ctx, "w", def.DefinitionHash, []string{"fake-device"}, "regression", false, false)
	if e != nil {
		t.Fatal(e)
	}
	defer o.Cancel(ctx, "w", r.RunID)
	if _, e = o.runPlan(ctx, r); e != nil {
		t.Fatal("run queued without its immutable plan", e)
	}
	var attempt contracts.Attempt
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		rows, _ := s.List(ctx, "attempt", "w")
		if len(rows) > 0 {
			json.Unmarshal(rows[0], &attempt)
			break
		}
		time.Sleep(time.Millisecond)
	}
	if attempt.AttemptID == "" || attempt.TestID != "one" {
		t.Fatal("first selected attempt never registered or an excluded test ran", attempt)
	}
	rawLeave, e := o.enterAttemptOp(attempt.AttemptID)
	if e != nil {
		t.Fatal(e)
	}
	var once sync.Once
	leave := func() { once.Do(rawLeave) }
	defer leave()
	// Wait until runAttempt has published preparation and issued the worker token.
	for time.Now().Before(deadline) {
		rows, _ := s.List(ctx, "principal", "w")
		issued := false
		for _, raw := range rows {
			var principal authz.Principal
			json.Unmarshal(raw, &principal)
			issued = issued || principal.AttemptID == attempt.AttemptID
		}
		if issued {
			break
		}
		time.Sleep(time.Millisecond)
	}
	item, e := ev.Put(ctx, "w", "tree", []byte(`{"observed":true}`), false, "masked")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = o.recordCheck(ctx, w, attempt, "visible", "ui", "platform-tree", "pass", []string{item.EvidenceID}, ""); e != nil {
		t.Fatal(e)
	}
	ops := o.operations(attempt.AttemptID)
	closing := false
	for time.Now().Before(deadline) {
		ops.mu.Lock()
		closing = ops.closing
		ops.mu.Unlock()
		if closing {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if !closing {
		leave()
		t.Fatal("successful worker did not reach finish barrier")
	}
	if _, e = o.CancelDevice(ctx, "w", r.RunID, "fake-device"); e != nil {
		leave()
		t.Fatal(e)
	}
	leave()
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, e = s.Get(ctx, "run", r.RunID, &r); e != nil {
			t.Fatal(e)
		}
		if r.SealedAt != "" {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if r.SealedAt == "" || r.Verdict.Headline != "incomplete" || r.Verdict.ExitCode != 3 || len(r.AttemptIDs) != 1 || len(r.CancelledDeviceIDs) != 1 {
		t.Fatalf("cancelled required work was omitted: %+v", r)
	}
	report, e := o.Report(ctx, "w", r.RunID)
	if e != nil {
		t.Fatal(e)
	}
	b, _ := json.Marshal(report["matrix"])
	var matrix []CaseResult
	if e = json.Unmarshal(b, &matrix); e != nil {
		t.Fatal(e)
	}
	if len(matrix) != 2 || matrix[1].Status != "not_started" || matrix[1].Verdict.Headline != "incomplete" || !contains(matrix[1].Verdict.Reasons, "cancelled_before_start") {
		t.Fatalf("unstarted case is missing from sealed report: %s", b)
	}
	t.Logf("run=%s/%d; matrix=%s", r.Verdict.Headline, r.Verdict.ExitCode, b)
}

func TestRunPlanSkipsInapplicablePlatformsWithoutCreatingAttempts(t *testing.T) {
	run := contracts.Run{RunID: "r", WorkspaceID: "w", DefinitionHash: "frozen", DeviceIDs: []string{"android", "ios"}, SealedAt: store.Now()}
	test := workersup.ManifestTest{TestID: "android-test", Title: "Android only"}
	test.Options.Platforms = []string{"android"}
	plan, err := makeRunPlan(run, workersup.Definition{Manifest: []workersup.ManifestTest{test}}, map[string]contracts.Device{"android": {Platform: "android", Kind: "physical"}, "ios": {Platform: "ios", Kind: "simulator"}})
	if err != nil {
		t.Fatal(err)
	}
	attempt := cleanAttempt()
	attempt.TestID = test.TestID
	attempt.DeviceID = "android"
	attempt.SealedAt = store.Now()
	attempt.Verdict = Verdict(attempt)
	matrix := caseResults(run, plan, []contracts.Attempt{attempt})
	if len(matrix) != 2 || matrix[1].Applicable || matrix[1].Status != "skip" || matrixVerdict(matrix).Headline != "pass" {
		t.Fatal(matrix, matrixVerdict(matrix))
	}
	// The same frozen plan is still authoritative if current inventory were to change.
	run.CancelledDeviceIDs = []string{"ios"}
	if result := matrixVerdict(caseResults(run, plan, []contracts.Attempt{attempt})); result.Headline != "pass" {
		t.Fatal(result)
	}
	if result := matrixVerdict(matrix[1:]); result.Headline != "incomplete" || !contains(result.Reasons, "all_skipped") {
		t.Fatal(result)
	}
}
func TestCancelledUnstartedCaseDoesNotEraseEarlierValidFailure(t *testing.T) {
	run := contracts.Run{RunID: "r", WorkspaceID: "w", DefinitionHash: "d", DeviceIDs: []string{"device"}, CancelRequested: true, SealedAt: store.Now()}
	plan, err := makeRunPlan(run, workersup.Definition{Manifest: []workersup.ManifestTest{{TestID: "first"}, {TestID: "second"}}}, map[string]contracts.Device{"device": {Platform: "android", Kind: "unknown"}})
	if err != nil {
		t.Fatal(err)
	}
	failed := cleanAttempt()
	failed.TestID = "first"
	failed.DeviceID = "device"
	failed.SealedAt = store.Now()
	failed.Checks[0].Status = "fail"
	failed.Verdict = Verdict(failed)
	result := matrixVerdict(caseResults(run, plan, []contracts.Attempt{failed}))
	if result.Headline != "fail" || result.ExitCode != 1 || !contains(result.Flags, "cancelled") {
		t.Fatal(result)
	}
}
