package orchestrator

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/netplane"
	"github.com/vilox-io/vilox/engine/internal/rundir"
	"github.com/vilox-io/vilox/engine/internal/store"
	"github.com/vilox-io/vilox/engine/internal/workersup"
)

// Exercise both Worker processes and the real run archive. No device RPCs.
func TestWorkerRunInputsIntegration(t *testing.T) {
	root := admissionTempDir(t)
	worker := &workersup.Supervisor{
		Store:     &store.Store{Root: t.TempDir()},
		Node:      "node",
		Bootstrap: "../../../worker/dist/runner.js",
	}
	defer worker.Close(context.Background())
	ctx := t.Context()
	write := func(name, contents string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	collect := func(entry string) workersup.Definition {
		t.Helper()
		def, err := worker.Collect(ctx, root, []string{entry}, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { worker.ReleaseDefinition(def) })
		if len(def.Manifest) != 2 || def.Manifest[0].TestID == def.Manifest[1].TestID {
			t.Fatalf("expected two distinct rows, got %+v", def.Manifest)
		}
		return def
	}

	const source = `import { asset, data, test } from '@vilox/test';
const rows = data.csv(['rows', 'csv'].join('.'));
test.each(rows)('check $name', {id: 'example.rows'}, async ctx => {
  // The next path must survive this comment's unmatched quote.
  const file = 'fixtures/value.txt';
  if (asset(file).toString() !== ctx.row.value) throw Error('input drift');
});`
	if err := os.Mkdir(filepath.Join(root, "fixtures"), 0700); err != nil {
		t.Fatal(err)
	}
	const entry = "original.vilox.ts"
	write(entry, source)
	write("rows.csv", "name,value\none,original\ntwo,other\n")
	write("fixtures/value.txt", "original")
	def := collect(entry)
	id := def.Manifest[0].TestID
	run, err := rundir.Create(root, rundir.Plan{
		Cases:   []rundir.Case{{CaseID: entry + "#" + id, Path: entry, TestID: id}},
		Devices: []string{"offline"},
		Repeat:  1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer run.Finish(rundir.StatusCancelled)
	scene, err := netplane.InspectRunScene(ctx, root, "")
	if err != nil {
		t.Fatal(err)
	}
	inputs, err := collectRunInputs(root, []string{entry}, def)
	if err != nil {
		t.Fatal(err)
	}
	if err := archiveRunInputs(scene, root, run, inputs, def); err != nil {
		t.Fatal(err)
	}

	// Change both the registration input and the file read only in the body.
	write("rows.csv", "value,name\noriginal,one\nother,two\n")
	write("fixtures/value.txt", "edited")
	replay, err := worker.AdoptSnapshot(rundir.InputsSnapshotPath(run.Dir()), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer worker.ReleaseDefinition(replay)
	if _, err := worker.ExecuteAttempt(ctx, replay, "workspace", rundir.InputsWorkspaceRoot(run.Dir()),
		id, "attempt_1", "offline", "android", "simulator", "example.app", time.Minute); err != nil {
		t.Fatalf("replay did not read frozen inputs: %v", err)
	}
	// Re-register against an empty workspace. A missing dataset must carry
	// author diagnostics across the lane, even before a step can run.
	_, err = worker.ExecuteAttempt(ctx, replay, "workspace", t.TempDir(),
		id, "attempt_2", "offline", "android", "simulator", "example.app", time.Minute)
	var registration *workersup.AuthorError
	if !errors.As(err, &registration) || registration.Phase != "registration" ||
		len(registration.Failures) != 1 || !strings.Contains(registration.Failures[0].Message, "rows.csv") {
		t.Fatalf("missing registration diagnostics: %+v (%v)", registration, err)
	}
	changes, err := inspectRunInputs(ctx, root, run)
	if err != nil {
		t.Fatal(err)
	}
	if row := changes[entry]; row.Source != "unchanged" || row.Dependencies != "changed" {
		t.Fatalf("expected dependency-only drift, got %+v", row)
	}

	const moved = "renamed.vilox.ts"
	write(moved, strings.Replace(source, "check $name", "renamed $name", 1))
	renamed := collect(moved)
	for i, row := range def.Manifest {
		if renamed.Manifest[i].TestID != row.TestID {
			t.Fatalf("explicit identity changed after move, title and column reorder: %s", row.Title)
		}
	}
	duplicate, err := worker.Collect(ctx, root, []string{entry, moved}, nil, nil)
	defer worker.ReleaseDefinition(duplicate)
	var author *workersup.AuthorError
	if !errors.As(err, &author) || author.Phase != "collect" || !strings.Contains(author.Message, "example.rows") {
		t.Fatalf("expected duplicate identity rejection during collection, got %v", err)
	}

	checkRecordingApplications(t, ctx, worker, root, write)
}

func checkRecordingApplications(t *testing.T, ctx context.Context, worker *workersup.Supervisor, root string, write func(string, string)) {
	t.Helper()
	// A recording prefix is collected as inline source, even for a packaged case.
	w := contracts.Workspace{Root: root, Name: "Primary", AppID: "a",
		Apps:         map[string]string{"android": "example.primary"},
		Applications: []contracts.Application{{ID: "b", Name: "Secondary", Targets: map[string]string{"android": "example.secondary"}}},
	}
	config := map[string]any{"workspaceSnapshot": WorkspaceSnapshot{AppID: w.AppID, Apps: w.Apps, Applications: w.Applications}}
	const secondarySource = `import {test} from '@vilox/test';
test('launch', {appId: 'b', reset: {android: 'app-data'}}, async context => {
  await context.app.launch();
});`
	genericSource := strings.Replace(secondarySource, "appId: 'b', ", "", 1)
	collectPrefix := func(path, source string) workersup.Definition {
		t.Helper()
		write(path, source)
		prefix, err := worker.CollectSource(ctx, root, source, config, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { worker.ReleaseDefinition(prefix) })
		return prefix
	}
	const standalone = "secondary.vilox.ts"
	const legacy = "legacy.vilox.ts"
	secondary := collectPrefix(standalone, secondarySource)
	generic := collectPrefix(legacy, genericSource)
	checkPrefix := func(def workersup.Definition, path, requested, wantID, wantPackage string) {
		t.Helper()
		item, err := recordingPrefixCase(w, path, requested, def)
		if err != nil {
			t.Fatal(err)
		}
		test := def.Manifest[0]
		if item.AppID != wantID || item.Path != path || item.TestID != test.TestID || test.File == path {
			t.Fatalf("prefix identity mismatch: case=%+v registration=%+v", item, test)
		}
		target, err := definitionWorkspaceSnapshot(def).resolveRunApp(contracts.Device{Platform: "android", Kind: "simulator"}, item.AppID)
		if err != nil || target != wantPackage {
			t.Fatalf("prefix target = %q, want %q, error = %v", target, wantPackage, err)
		}
	}
	checkPrefix(secondary, standalone, "", "b", "example.secondary")
	checkPrefix(secondary, standalone, "b", "b", "example.secondary")
	checkPrefix(generic, legacy, "", "a", "example.primary")
	if _, err := recordingPrefixCase(w, standalone, "a", secondary); err == nil || err.Error() != "CASE_APPLICATION_CONFLICT" {
		t.Fatalf("expected recording request conflict, got %v", err)
	}
	const packaged = "cases/sample/launch.vilox.ts"
	if err := os.MkdirAll(filepath.Dir(filepath.Join(root, packaged)), 0700); err != nil {
		t.Fatal(err)
	}
	const manifest = `{"schemaVersion":1,"id":"sample","app":{"id":"b","platforms":["android"]},
		"entries":["launch.vilox.ts"],"files":[{"kind":"case","path":"launch.vilox.ts","target":"cases/sample/launch.vilox.ts"}]}`
	write("cases/sample/case.json", manifest)
	write(packaged, genericSource)
	checkPrefix(generic, packaged, "", "b", "example.secondary")
	write(packaged, secondarySource)
	checkPrefix(secondary, packaged, "b", "b", "example.secondary")
	write("cases/sample/case.json", strings.Replace(manifest, `"id":"b"`, `"id":"a"`, 1))
	if _, err := recordingPrefixCase(w, packaged, "", secondary); err == nil || err.Error() != "CASE_APPLICATION_CONFLICT" {
		t.Fatalf("expected package and test conflict, got %v", err)
	}
}

// Exercise the public planner with an actual registration and an on-disk
// archive. Only one of the tests inherits the edited project default.
func TestProjectImpactIntegration(t *testing.T) {
	const workspace = "workspace_impact"
	const entry = "sample.vilox.ts"
	const device = "offline"
	ctx := t.Context()
	root := admissionTempDir(t)
	o := newAdmissionOrchestrator(t, root, workspace, &queueCancelProvider{})
	o.Workers.Node = "node"
	o.Workers.Bootstrap = "../../../worker/dist/runner.js"
	defer o.Workers.Close(context.Background())
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(entry, `import {test} from '@vilox/test';
test('inherited', {id:'inherited'}, async () => {});
test('pinned', {id:'pinned',timeoutMs:7000,network:{scope:'sample'}}, async () => {});`)
	const config = `export default {
run:{timeouts:{assertion:'10s'}},
mockScopes:{sample:[{id:'rule',host:'example.invalid',path:'/data',action:'mock',status:200,body:'original'}]},
projects:[
{name:'A',platform:'android',use:{timeoutMs:2000}},
{name:'B',platform:'android',use:{timeoutMs:4000}}
]};`
	write("vilox.config.ts", config)
	def, err := o.Collect(ctx, workspace, []string{entry}, nil, "B")
	if err != nil {
		t.Fatal(err)
	}
	defer o.Workers.ReleaseDefinition(def)
	cases, err := runCasesForManifest(root, def.Manifest, []runCaseSelection{{Path: entry}})
	if err != nil || len(cases) != 2 {
		t.Fatalf("unexpected registration: %v %v", cases, err)
	}
	run, err := rundir.Create(root, rundir.Plan{Cases: cases, Devices: []string{device}, Repeat: 1,
		Snapshot: &contracts.RunSnapshot{Devices: []contracts.RunDeviceSnapshot{{DeviceID: device, Platform: "android", Kind: "simulator"}}}})
	if err != nil {
		t.Fatal(err)
	}
	scene, err := netplane.InspectRunScene(ctx, root, "")
	if err != nil {
		t.Fatal(err)
	}
	inputs, err := collectRunInputs(root, []string{entry}, def)
	if err != nil {
		t.Fatal(err)
	}
	if err := archiveRunInputs(scene, root, run, inputs, def); err != nil {
		t.Fatal(err)
	}
	for _, item := range cases {
		if err := run.Cell(item.CaseID, device).Finish(rundir.StatusPassed, "", 0); err != nil {
			t.Fatal(err)
		}
	}
	if err := run.Finish(rundir.StatusPassed); err != nil {
		t.Fatal(err)
	}
	check := func(change string, want ...string) {
		t.Helper()
		write("vilox.config.ts", change)
		impact, err := o.ImpactFileRun(ctx, workspace, run.ID(), false)
		if err != nil || impact.Project != "B" || !slices.Equal(impact.Cases, want) || len(impact.Cells) != len(want) {
			t.Fatalf("expected %v for %s, got %+v, %v", want, change, impact, err)
		}
	}
	check(config)
	check(strings.Replace(config, "4000", "9000", 1), cases[0].CaseID)
	check(strings.Replace(config, "original", "changed", 1), cases[1].CaseID)
	check(strings.Replace(config, "10s", "10000ms", 1))
	check(strings.Replace(config, "10s", "2s", 1), cases[0].CaseID, cases[1].CaseID)
}
