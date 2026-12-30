package orchestrator

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/authority"
	"github.com/vilox-io/vilox/engine/internal/casepkg"
	"github.com/vilox-io/vilox/engine/internal/rundir"
	"github.com/vilox-io/vilox/engine/internal/store"
)

const (
	qualificationTestWorkspaceID = "workspace_qualification"
	qualificationTestDeviceID    = "device_qualification"
	qualificationTestCasePath    = "cases/qualification.vilox.ts"
	qualificationTestID          = "test_qualification"
	qualificationTestCaseID      = qualificationTestCasePath + "#" + qualificationTestID
)

type qualificationTestFixture struct {
	root         string
	workspaceID  string
	orchestrator *Orchestrator
	run          *rundir.Run
	runDir       string
	casePath     string
	caseHash     string
}

func newQualificationTestOrchestrator(t *testing.T, root string) (*Orchestrator, string) {
	t.Helper()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	workspace := contracts.Workspace{
		WorkspaceID: qualificationTestWorkspaceID,
		Name:        "qualification",
		Root:        root,
		Apps:        map[string]string{"android": "dev.example.qualification"},
		Policy:      map[string]any{},
		Evidence:    map[string]any{},
	}
	if err := db.Put(context.Background(), "workspace", qualificationTestWorkspaceID, qualificationTestWorkspaceID, workspace); err != nil {
		t.Fatalf("put workspace: %v", err)
	}
	return New(db, authority.New(nil), nil, nil, nil), qualificationTestWorkspaceID
}

func writeQualificationCase(t *testing.T, root, casePath string) string {
	t.Helper()
	target := filepath.Join(root, filepath.FromSlash(casePath))
	if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
		t.Fatalf("create case directory: %v", err)
	}
	source := []byte("test(\"qualification\", async () => {});\n")
	if err := os.WriteFile(target, source, 0644); err != nil {
		t.Fatalf("write case: %v", err)
	}
	return rundir.HashBytes(source)
}

func archiveQualificationInputs(t *testing.T, run *rundir.Run, root string, paths []string) {
	t.Helper()
	files := make([]rundir.InputsFile, 0, len(paths))
	seen := map[string]bool{}
	for _, casePath := range paths {
		if seen[casePath] {
			continue
		}
		seen[casePath] = true
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(casePath)))
		if err != nil {
			t.Fatalf("read case input %s: %v", casePath, err)
		}
		if err := rundir.WriteInputsFile(run.Dir(), casePath, data); err != nil {
			t.Fatalf("archive case input %s: %v", casePath, err)
		}
		files = append(files, rundir.InputsFile{
			Path: casePath, Source: casePath, Kind: casepkg.KindCase,
			Size: int64(len(data)), SHA256: rundir.HashBytes(data),
		})
	}
	if err := rundir.WriteInputsManifest(run.Dir(), files); err != nil {
		t.Fatalf("archive inputs manifest: %v", err)
	}
}

func addQualificationPassedAttempt(t *testing.T, run *rundir.Run, caseID, deviceID string) {
	t.Helper()
	cell := run.Cell(caseID, deviceID)
	if err := cell.BeginExecution(nil); err != nil {
		t.Fatalf("begin attempt: %v", err)
	}
	if err := cell.Step(rundir.Step{
		Index: 1, Action: "launch", Target: "dev.example.qualification",
		StartedAt: "2026-01-01T00:00:00Z", FinishedAt: "2026-01-01T00:00:01Z",
		DurationMs: 1000, Status: rundir.StatusPassed,
	}); err != nil {
		t.Fatalf("record launch step: %v", err)
	}
	screenshot, err := cell.File("step-002.jpg", []byte("jpeg-bytes"))
	if err != nil {
		t.Fatalf("write screenshot: %v", err)
	}
	tree, err := cell.File("tree-002.json", []byte(`{"tree":[]}`))
	if err != nil {
		t.Fatalf("write tree: %v", err)
	}
	if err := cell.Step(rundir.Step{
		Index: 2, Action: "check.ui", Target: "target", Screenshot: screenshot, Tree: tree,
		StartedAt: "2026-01-01T00:00:01Z", FinishedAt: "2026-01-01T00:00:02Z",
		DurationMs: 5, Status: rundir.StatusPassed,
		Assertion: &rundir.Assertion{
			ID: "obligation", Kind: "ui", Expected: `"ready"`, Actual: "ready", ModelJudged: false,
		},
	}); err != nil {
		t.Fatalf("record assertion step: %v", err)
	}
	if err := cell.Finish(rundir.StatusPassed, "", 0); err != nil {
		t.Fatalf("finish passed attempt: %v", err)
	}
}

func createQualificationRun(t *testing.T, root string, cases []rundir.Case, devices []string) *rundir.Run {
	t.Helper()
	run, err := rundir.Create(root, rundir.Plan{Kind: "qualify", Repeat: 2, Cases: cases, Devices: devices})
	if err != nil {
		t.Fatalf("create qualification run: %v", err)
	}
	paths := make([]string, 0, len(cases))
	for _, item := range cases {
		paths = append(paths, item.Path)
	}
	archiveQualificationInputs(t, run, root, paths)
	for attempt := 0; attempt < 2; attempt++ {
		for _, item := range cases {
			for _, deviceID := range devices {
				addQualificationPassedAttempt(t, run, item.CaseID, deviceID)
			}
		}
	}
	if err := run.Finish(rundir.StatusPassed); err != nil {
		t.Fatalf("finish qualification run: %v", err)
	}
	return run
}

func newQualificationTestFixture(t *testing.T) *qualificationTestFixture {
	t.Helper()
	root := t.TempDir()
	caseHash := writeQualificationCase(t, root, qualificationTestCasePath)
	orchestrator, workspaceID := newQualificationTestOrchestrator(t, root)
	run := createQualificationRun(t, root, []rundir.Case{{
		CaseID: qualificationTestCaseID, Path: qualificationTestCasePath, TestID: qualificationTestID,
	}}, []string{qualificationTestDeviceID})
	return &qualificationTestFixture{
		root: root, workspaceID: workspaceID, orchestrator: orchestrator,
		run: run, runDir: run.Dir(), casePath: qualificationTestCasePath, caseHash: caseHash,
	}
}

func (f *qualificationTestFixture) marks(t *testing.T, hashes map[string]string) map[string]map[string]caseMarks {
	t.Helper()
	marks, err := f.orchestrator.qualificationMarks(context.Background(), f.workspaceID, hashes)
	if err != nil {
		t.Fatalf("qualification marks: %v", err)
	}
	return marks
}

func (f *qualificationTestFixture) mark(t *testing.T) (caseMarks, bool) {
	t.Helper()
	mark, exists := f.marks(t, map[string]string{f.casePath: f.caseHash})[f.casePath][""]
	return mark, exists
}

func readJSONMap(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var value map[string]any
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	return value
}

func writeJSONMap(t *testing.T, path string, value map[string]any) {
	t.Helper()
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		t.Fatalf("encode %s: %v", path, err)
	}
	if err := os.WriteFile(path, append(raw, '\n'), 0644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func updateJSONMap(t *testing.T, path string, update func(map[string]any)) {
	t.Helper()
	value := readJSONMap(t, path)
	update(value)
	writeJSONMap(t, path, value)
}

func qualificationResultAttempt(t *testing.T, result map[string]any, attempt int) map[string]any {
	t.Helper()
	cells, ok := result["cells"].([]any)
	if !ok {
		t.Fatalf("result cells missing: %#v", result["cells"])
	}
	for _, raw := range cells {
		cell, ok := raw.(map[string]any)
		if ok && int(cell["attempt"].(float64)) == attempt {
			return cell
		}
	}
	t.Fatalf("result attempt %d not found", attempt)
	return nil
}

func (f *qualificationTestFixture) updateResult(t *testing.T, update func(map[string]any)) {
	t.Helper()
	updateJSONMap(t, filepath.Join(f.runDir, "result.json"), update)
}

func (f *qualificationTestFixture) updateAttemptResult(t *testing.T, attempt int, update func(map[string]any)) {
	t.Helper()
	f.updateResult(t, func(result map[string]any) {
		update(qualificationResultAttempt(t, result, attempt))
	})
}

func (f *qualificationTestFixture) updateRun(t *testing.T, update func(map[string]any)) {
	t.Helper()
	updateJSONMap(t, filepath.Join(f.runDir, "run.json"), update)
}

func (f *qualificationTestFixture) stepsPath(attempt int) string {
	return filepath.Join(f.runDir, rundir.AttemptPath(qualificationTestCaseID, qualificationTestDeviceID, attempt), "steps.jsonl")
}

func (f *qualificationTestFixture) updateStep(t *testing.T, attempt, index int, update func(map[string]any)) {
	t.Helper()
	path := f.stepsPath(attempt)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read steps: %v", err)
	}
	lines := bytes.Split(bytes.TrimSpace(raw), []byte("\n"))
	found := false
	for i, line := range lines {
		var step map[string]any
		if err := json.Unmarshal(line, &step); err != nil {
			t.Fatalf("decode step: %v", err)
		}
		if int(step["index"].(float64)) != index {
			continue
		}
		update(step)
		updated, err := json.Marshal(step)
		if err != nil {
			t.Fatalf("encode step: %v", err)
		}
		lines[i] = updated
		found = true
	}
	if !found {
		t.Fatalf("step %d not found in %s", index, path)
	}
	if err := os.WriteFile(path, append(bytes.Join(lines, []byte("\n")), '\n'), 0644); err != nil {
		t.Fatalf("write steps: %v", err)
	}
}

func (f *qualificationTestFixture) evidencePath(attempt int, name string) string {
	return filepath.Join(f.runDir, rundir.AttemptPath(qualificationTestCaseID, qualificationTestDeviceID, attempt), name)
}

func (f *qualificationTestFixture) assertUnverified(t *testing.T) {
	t.Helper()
	mark, exists := f.mark(t)
	if !exists {
		t.Fatal("expected a qualification mark for the matching source")
	}
	if mark.verified {
		t.Fatalf("qualification unexpectedly verified: %#v", mark)
	}
	if mark.lastRunID != f.run.ID() {
		t.Fatalf("lastRunID = %q, want %q", mark.lastRunID, f.run.ID())
	}
}

func TestQualificationMarksRequireDeterministicEvidence(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*testing.T, *qualificationTestFixture)
	}{
		{
			name: "rejects agent check step",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				f.updateStep(t, 2, 1, func(step map[string]any) { step["action"] = "agent.check" })
			},
		},
		{
			name: "rejects model judged true",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				f.updateStep(t, 2, 2, func(step map[string]any) {
					step["assertion"].(map[string]any)["modelJudged"] = true
				})
			},
		},
		{
			name: "rejects missing model judged",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				f.updateStep(t, 1, 2, func(step map[string]any) {
					delete(step["assertion"].(map[string]any), "modelJudged")
				})
			},
		},
		{
			name: "rejects missing assertion on passed check",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				f.updateStep(t, 1, 2, func(step map[string]any) {
					delete(step, "assertion")
				})
			},
		},
		{
			name: "rejects missing assertion expected",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				f.updateStep(t, 1, 2, func(step map[string]any) {
					delete(step["assertion"].(map[string]any), "expected")
				})
			},
		},
		{
			name: "rejects empty assertion expected",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				f.updateStep(t, 2, 2, func(step map[string]any) {
					step["assertion"].(map[string]any)["expected"] = ""
				})
			},
		},
		{
			name: "rejects missing assertion actual",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				f.updateStep(t, 2, 2, func(step map[string]any) {
					delete(step["assertion"].(map[string]any), "actual")
				})
			},
		},
		{
			name: "rejects empty assertion actual",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				f.updateStep(t, 1, 2, func(step map[string]any) {
					step["assertion"].(map[string]any)["actual"] = ""
				})
			},
		},
		{
			name: "rejects missing ai timing",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				f.updateAttemptResult(t, 1, func(cell map[string]any) { delete(cell, "aiTiming") })
			},
		},
		{
			name: "rejects missing ai timing requests",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				f.updateAttemptResult(t, 1, func(cell map[string]any) {
					delete(cell["aiTiming"].(map[string]any), "requests")
				})
			},
		},
		{
			name: "rejects missing ai timing failures",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				f.updateAttemptResult(t, 2, func(cell map[string]any) {
					delete(cell["aiTiming"].(map[string]any), "failures")
				})
			},
		},
		{
			name: "rejects missing ai timing duration",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				f.updateAttemptResult(t, 1, func(cell map[string]any) {
					delete(cell["aiTiming"].(map[string]any), "durationMs")
				})
			},
		},
		{
			name: "rejects nonzero ai timing requests",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				f.updateAttemptResult(t, 2, func(cell map[string]any) {
					cell["aiTiming"].(map[string]any)["requests"] = 1
				})
			},
		},
		{
			name: "rejects nonzero ai timing failures",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				f.updateAttemptResult(t, 1, func(cell map[string]any) {
					cell["aiTiming"].(map[string]any)["failures"] = 1
				})
			},
		},
		{
			name: "rejects nonzero ai timing duration",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				f.updateAttemptResult(t, 2, func(cell map[string]any) {
					cell["aiTiming"].(map[string]any)["durationMs"] = 1
				})
			},
		},
		{
			name: "rejects missing screenshot reference",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				f.updateStep(t, 1, 2, func(step map[string]any) { delete(step, "screenshot") })
			},
		},
		{
			name: "rejects missing tree reference",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				f.updateStep(t, 1, 2, func(step map[string]any) { delete(step, "tree") })
			},
		},
		{
			name: "rejects missing screenshot file",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				if err := os.Remove(f.evidencePath(1, "step-002.jpg")); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "rejects empty screenshot file",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				if err := os.WriteFile(f.evidencePath(2, "step-002.jpg"), nil, 0644); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "rejects missing tree file",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				if err := os.Remove(f.evidencePath(2, "tree-002.json")); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "rejects empty tree file",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				if err := os.WriteFile(f.evidencePath(1, "tree-002.json"), nil, 0644); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "rejects non-file screenshot evidence",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				screenshot := f.evidencePath(1, "step-002.jpg")
				if err := os.Remove(screenshot); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(screenshot, 0755); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "rejects evidence from another attempt",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				otherAttempt := filepath.ToSlash(filepath.Join(
					rundir.AttemptPath(qualificationTestCaseID, qualificationTestDeviceID, 2),
					"step-002.jpg",
				))
				f.updateStep(t, 1, 2, func(step map[string]any) { step["screenshot"] = otherAttempt })
			},
		},
		{
			name: "rejects step evidence error",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				f.updateStep(t, 1, 2, func(step map[string]any) { step["evidenceError"] = "screenshot missing" })
			},
		},
		{
			name: "rejects step attempt mismatch",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				f.updateStep(t, 1, 1, func(step map[string]any) { step["attempt"] = 2 })
			},
		},
		{
			name: "rejects missing step attempt",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				f.updateStep(t, 1, 1, func(step map[string]any) { delete(step, "attempt") })
			},
		},
		{
			name: "rejects missing step action",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				f.updateStep(t, 1, 1, func(step map[string]any) { delete(step, "action") })
			},
		},
		{
			name: "rejects missing step status",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				f.updateStep(t, 1, 1, func(step map[string]any) { delete(step, "status") })
			},
		},
		{
			name: "rejects malformed steps trace",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				file, err := os.OpenFile(f.stepsPath(1), os.O_APPEND|os.O_WRONLY, 0644)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := file.WriteString("{not-json\n"); err != nil {
					_ = file.Close()
					t.Fatal(err)
				}
				if err := file.Close(); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "rejects run evidence incomplete",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				f.updateRun(t, func(run map[string]any) { run["evidenceIncomplete"] = true })
			},
		},
		{
			name: "rejects result evidence incomplete",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				f.updateResult(t, func(result map[string]any) { result["evidenceIncomplete"] = true })
			},
		},
		{
			name: "rejects attempt evidence incomplete",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				f.updateAttemptResult(t, 1, func(cell map[string]any) { cell["evidenceIncomplete"] = true })
			},
		},
		{
			name: "rejects run cleanup errors",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				f.updateRun(t, func(run map[string]any) { run["cleanupErrors"] = qualificationCleanupErrors() })
			},
		},
		{
			name: "rejects result cleanup errors",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				f.updateResult(t, func(result map[string]any) { result["cleanupErrors"] = qualificationCleanupErrors() })
			},
		},
		{
			name: "rejects failed step without evidence",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				f.updateStep(t, 1, 1, func(step map[string]any) { step["status"] = rundir.StatusFailed })
			},
		},
		{
			name: "rejects unverified step without evidence",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				f.updateStep(t, 1, 1, func(step map[string]any) { step["status"] = rundir.StatusUnverified })
			},
		},
		{
			name: "rejects result run id mismatch",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				f.updateResult(t, func(result map[string]any) { result["runId"] = "20260101-000000-deadbeef" })
			},
		},
		{
			name: "rejects missing result run id",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				f.updateResult(t, func(result map[string]any) { delete(result, "runId") })
			},
		},
		{
			name: "rejects failed result status",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				f.updateResult(t, func(result map[string]any) { result["status"] = rundir.StatusFailed })
			},
		},
		{
			name: "rejects running attempt rows",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				f.updateResult(t, func(result map[string]any) {
					result["running"] = []any{map[string]any{
						"caseId": qualificationTestCaseID, "deviceId": qualificationTestDeviceID,
						"attempt": 1, "status": rundir.StatusRunning,
					}}
				})
			},
		},
		{
			name: "rejects missing attempt row",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				f.updateResult(t, func(result map[string]any) {
					cells := result["cells"].([]any)
					result["cells"] = cells[:1]
				})
			},
		},
		{
			name: "rejects duplicate attempt number",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				f.updateAttemptResult(t, 2, func(cell map[string]any) { cell["attempt"] = 1 })
			},
		},
		{
			name: "rejects missing attempt number",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				f.updateAttemptResult(t, 2, func(cell map[string]any) { delete(cell, "attempt") })
			},
		},
		{
			name: "rejects non-consecutive attempt numbers",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				f.updateAttemptResult(t, 2, func(cell map[string]any) { cell["attempt"] = 3 })
			},
		},
		{
			name: "rejects extra skipped attempt",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				f.updateResult(t, func(result map[string]any) {
					cell := qualificationResultAttempt(t, result, 2)
					raw, _ := json.Marshal(cell)
					var extra map[string]any
					_ = json.Unmarshal(raw, &extra)
					extra["attempt"] = 3
					extra["status"] = rundir.StatusSkipped
					result["cells"] = append(result["cells"].([]any), extra)
				})
			},
		},
		{
			name: "rejects second attempt failed",
			mutate: func(t *testing.T, f *qualificationTestFixture) {
				f.updateAttemptResult(t, 2, func(cell map[string]any) { cell["status"] = rundir.StatusFailed })
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := newQualificationTestFixture(t)
			test.mutate(t, f)
			f.assertUnverified(t)
		})
	}
}

func qualificationCleanupErrors() []any {
	return []any{map[string]any{
		"deviceId": qualificationTestDeviceID,
		"resource": "session",
		"code":     "CLEANUP_FAILED",
	}}
}

func TestQualificationMarksPreserveExistingGates(t *testing.T) {
	t.Run("valid qualification", func(t *testing.T) {
		f := newQualificationTestFixture(t)
		mark, exists := f.mark(t)
		if !exists || !mark.verified {
			t.Fatalf("valid qualification not verified: %#v (exists=%v)", mark, exists)
		}
		if mark.lastRunID != f.run.ID() {
			t.Fatalf("lastRunID = %q, want %q", mark.lastRunID, f.run.ID())
		}
	})

	t.Run("archived source hash must match", func(t *testing.T) {
		f := newQualificationTestFixture(t)
		marks := f.marks(t, map[string]string{f.casePath: "different-hash"})
		if mark, exists := marks[f.casePath][""]; exists && mark.verified {
			t.Fatalf("hash mismatch verified: %#v", mark)
		}
	})

	t.Run("repeat must be two", func(t *testing.T) {
		f := newQualificationTestFixture(t)
		f.updateRun(t, func(run map[string]any) { run["repeat"] = 1 })
		if mark, exists := f.mark(t); exists && mark.verified {
			t.Fatalf("repeat one verified: %#v", mark)
		}
	})

	t.Run("targeted cells cannot qualify file", func(t *testing.T) {
		f := newQualificationTestFixture(t)
		f.updateRun(t, func(run map[string]any) {
			run["cells"] = []any{map[string]any{
				"caseId": qualificationTestCaseID, "deviceId": qualificationTestDeviceID,
			}}
		})
		if mark, exists := f.mark(t); exists && mark.verified {
			t.Fatalf("targeted qualification verified: %#v", mark)
		}
	})

	t.Run("newer failed qualification invalidates older pass", func(t *testing.T) {
		f := newQualificationTestFixture(t)
		f.updateRun(t, func(run map[string]any) { run["createdAt"] = "2026-01-01T00:00:00Z" })
		newer := createQualificationRun(t, f.root, []rundir.Case{{
			CaseID: qualificationTestCaseID, Path: qualificationTestCasePath, TestID: qualificationTestID,
		}}, []string{qualificationTestDeviceID})
		newerDir := newer.Dir()
		updateJSONMap(t, filepath.Join(newerDir, "run.json"), func(run map[string]any) {
			run["createdAt"] = "2026-01-02T00:00:00Z"
		})
		updateJSONMap(t, filepath.Join(newerDir, "result.json"), func(result map[string]any) {
			cell := qualificationResultAttempt(t, result, 1)
			cell["aiTiming"].(map[string]any)["requests"] = 1
		})
		mark, exists := f.mark(t)
		if !exists || mark.verified || mark.lastRunID != newer.ID() {
			t.Fatalf("newer failed qualification did not override older pass: %#v (exists=%v, newer=%s)", mark, exists, newer.ID())
		}
	})

	t.Run("every test in file must pass twice", func(t *testing.T) {
		root := t.TempDir()
		caseHash := writeQualificationCase(t, root, qualificationTestCasePath)
		secondCaseID := qualificationTestCasePath + "#test_second"
		orchestrator, workspaceID := newQualificationTestOrchestrator(t, root)
		run := createQualificationRun(t, root, []rundir.Case{
			{CaseID: qualificationTestCaseID, Path: qualificationTestCasePath, TestID: qualificationTestID},
			{CaseID: secondCaseID, Path: qualificationTestCasePath, TestID: "test_second"},
		}, []string{qualificationTestDeviceID})
		f := &qualificationTestFixture{
			root: root, workspaceID: workspaceID, orchestrator: orchestrator,
			run: run, runDir: run.Dir(), casePath: qualificationTestCasePath, caseHash: caseHash,
		}
		mark, exists := f.mark(t)
		if !exists || !mark.verified {
			t.Fatalf("multi-test qualification not verified: %#v (exists=%v)", mark, exists)
		}
		updateJSONMap(t, filepath.Join(f.runDir, "result.json"), func(result map[string]any) {
			for _, raw := range result["cells"].([]any) {
				cell := raw.(map[string]any)
				if cell["caseId"] == secondCaseID && int(cell["attempt"].(float64)) == 2 {
					cell["status"] = rundir.StatusFailed
				}
			}
		})
		f.assertUnverified(t)
	})
}

func TestQualificationMarksRequireExplicitRejectionForFailedStep(t *testing.T) {
	f := newQualificationTestFixture(t)
	attemptDir := filepath.Join(f.runDir, rundir.AttemptPath(qualificationTestCaseID, qualificationTestDeviceID, 1))
	screenshot := filepath.Join(attemptDir, "step-001.jpg")
	tree := filepath.Join(attemptDir, "tree-001.json")
	if err := os.WriteFile(screenshot, []byte("jpeg"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tree, []byte(`{"tree":[]}`), 0644); err != nil {
		t.Fatal(err)
	}
	screenshotRef := filepath.ToSlash(filepath.Join(rundir.AttemptPath(qualificationTestCaseID, qualificationTestDeviceID, 1), "step-001.jpg"))
	treeRef := filepath.ToSlash(filepath.Join(rundir.AttemptPath(qualificationTestCaseID, qualificationTestDeviceID, 1), "tree-001.json"))
	f.updateStep(t, 1, 1, func(step map[string]any) {
		step["status"] = rundir.StatusFailed
		step["screenshot"] = screenshotRef
		step["tree"] = treeRef
	})
	f.assertUnverified(t)
	f.updateStep(t, 1, 2, func(step map[string]any) {
		step["action"] = "check.value"
		assertion := step["assertion"].(map[string]any)
		assertion["kind"] = "rejection"
		assertion["rejectedStep"] = 1
		assertion["expected"] = `"TIMEOUT"`
		assertion["actual"] = `"TIMEOUT"`
	})
	mark, exists := f.mark(t)
	if !exists || !mark.verified {
		t.Fatalf("explicit rejection with evidence did not qualify: %#v (exists=%v)", mark, exists)
	}
}

func TestQualifyCaseRequiresDevices(t *testing.T) {
	orchestrator := &Orchestrator{}
	_, err := orchestrator.QualifyCase(context.Background(), qualificationTestWorkspaceID, contracts.CaseQualification{Path: qualificationTestCasePath})
	if err == nil || err.Error() != "CASE_QUALIFY_DEVICES_REQUIRED" {
		t.Fatalf("QualifyCase error = %v, want CASE_QUALIFY_DEVICES_REQUIRED", err)
	}
}
