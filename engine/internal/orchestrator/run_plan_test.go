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
	"dev.vilox/engine/internal/testsupport/device"
	"dev.vilox/engine/internal/testsupport/worker"
	"dev.vilox/engine/internal/workersup"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"sync"
	"testing"
	"time"
)

func coverageTargetsForTest(devices map[string]contracts.Device) []contracts.RunCoverageTarget {
	ids := make([]string, 0, len(devices))
	for id := range devices {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	targets := make([]contracts.RunCoverageTarget, 0, len(ids))
	for _, id := range ids {
		device := devices[id]
		targets = append(targets, contracts.RunCoverageTarget{Platform: device.Platform, RuntimeKind: device.Kind, RequiredDeviceID: id})
	}
	return targets
}

func TestRunPlanFreezesOnlyExplicitlySelectedOriginalTests(t *testing.T) {
	manifest := []workersup.ManifestTest{{TestID: "passed", Title: "already passed"}, {TestID: "failed", Title: "failed case"}}
	definition := workersup.Definition{Manifest: manifest, Config: map[string]any{"run": map[string]any{"testIds": []string{"failed"}}}}
	run := contracts.Run{RunID: "focused", WorkspaceID: "w", DefinitionHash: "frozen", DeviceIDs: []string{"android"}}
	run.CoverageTargets = coverageTargetsForTest(map[string]contracts.Device{"android": {Platform: "android", Kind: "simulator"}})
	plan, err := makeRunPlan(run, definition)
	if err != nil || len(plan.Cells) != 1 || plan.Cells[0].TestID != "failed" || !plan.Cells[0].Applicable || plan.Hash != runPlanHash(plan) {
		t.Fatal("focused plan changed or expanded selected work", plan, err)
	}
	if !reflect.DeepEqual(definition.Manifest, manifest) {
		t.Fatal("selection rewrote the frozen author manifest")
	}
	for _, ids := range []any{nil, []string{}, []string{"failed", "failed"}, []string{"missing"}, []string{""}, []any{17}, "failed"} {
		definition.Config["run"] = map[string]any{"testIds": ids}
		if _, err := makeRunPlan(run, definition); err == nil {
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
	ev, e := evidence.New(s)
	if e != nil {
		t.Fatal(e)
	}
	fakeProvider, e := testdevice.New(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer fakeProvider.Close()
	auth := authz.New(s)
	a := authority.New(s, ev, []providers.Provider{fakeProvider})
	if _, e = a.List(ctx, true); e != nil {
		t.Fatal(e)
	}
	if e = a.ProbeControls(ctx); e != nil {
		t.Fatal(e)
	}
	net := netplane.New(s, ev)
	defer net.Close()
	node, e := exec.LookPath("node")
	if e != nil {
		t.Fatal(e)
	}
	bootstrap := testworker.Write(t, "export const audit=true;\n", `import fs from 'node:fs';const s=JSON.parse(fs.readFileSync(process.argv[3],'utf8'));const t=s.manifest.find(t=>t.testId===process.argv[4]);await new Promise(r=>setTimeout(r,120));emitResult({testId:t.testId,hash:t.hash,status:'completed',error:'',fenced:false});`)
	sup := &workersup.Supervisor{Store: s, Node: node, Bootstrap: bootstrap}
	defer func() {
		if err := sup.Close(context.Background()); err != nil {
			t.Error(err)
		}
	}()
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
	snap := workersup.Snapshot{Version: "1.0.0", ProtocolVersion: contracts.ProtocolVersion, BundleHash: workersup.Hash(nil), Manifest: []workersup.ManifestTest{excluded, one, two}, Config: config}
	raw, _ := json.Marshal(snap)
	valueHash, hashErr := workersup.SnapshotHash(raw)
	if hashErr != nil {
		t.Fatal(hashErr)
	}
	snap.Hash = valueHash
	raw, _ = json.Marshal(snap)
	path := filepath.Join(t.TempDir(), "snapshot.json")
	if e = os.WriteFile(path, raw, 0400); e != nil {
		t.Fatal(e)
	}
	def := workersup.Definition{WorkspaceID: "w", SnapshotPath: path, SnapshotHash: workersup.Hash(raw), Manifest: snap.Manifest, Config: config}
	def.DefinitionHash = workersup.DefinitionIdentity("w", def.SnapshotHash, nil)
	w := contracts.Workspace{WorkspaceID: "w", Apps: map[string]string{"android": "dev.vilox.fixture"}, Policy: map[string]any{}, Evidence: map[string]any{}}
	if e = s.Put(ctx, "workspace", "w", "w", w); e != nil {
		t.Fatal(e)
	}
	if _, e = a.Prepare(ctx, "fake-device", providers.Preparation{WorkspaceID: "w"}); e != nil {
		t.Fatal(e)
	}
	if e = s.Put(ctx, "definition", def.DefinitionHash, "w", def); e != nil {
		t.Fatal(e)
	}
	if e = s.Put(ctx, "case_version", "case:1", "w", contracts.CaseVersion{WorkspaceID: "w", CaseID: "case", Version: 1, DefinitionHash: def.DefinitionHash}); e != nil {
		t.Fatal(e)
	}
	o := New(s, a, auth, ev, net, sup)
	r, e := o.Start(ctx, "w", def.DefinitionHash, []string{"fake-device"}, "regression", StartOptions{})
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
	item, e := ev.Put(ctx, "w", "tree", []byte(`{"observed":true}`))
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
	run.CoverageTargets = coverageTargetsForTest(map[string]contracts.Device{"android": {Platform: "android", Kind: "physical"}, "ios": {Platform: "ios", Kind: "simulator"}})
	plan, err := makeRunPlan(run, workersup.Definition{Manifest: []workersup.ManifestTest{test}})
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
	run.CoverageTargets = coverageTargetsForTest(map[string]contracts.Device{"device": {Platform: "android", Kind: "unknown"}})
	plan, err := makeRunPlan(run, workersup.Definition{Manifest: []workersup.ManifestTest{{TestID: "first"}, {TestID: "second"}}})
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
