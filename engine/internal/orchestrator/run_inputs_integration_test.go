package orchestrator

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
	if err := archiveRunInputs(ctx, root, run, []string{entry}, def); err != nil {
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
}
