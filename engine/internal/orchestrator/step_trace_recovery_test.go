package orchestrator

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	testdevice "dev.vilox/engine/internal/testsupport/device"
	"dev.vilox/engine/internal/workersup"
)

const stepCrashRootEnv = "VILOX_TEST_STEP_TRACE_CRASH_ROOT"

func TestStepTraceAbruptHostExitHelper(t *testing.T) {
	root := os.Getenv(stepCrashRootEnv)
	if root == "" {
		t.Skip("runs in the isolated crash-recovery subprocess")
	}
	s, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	w := contracts.Workspace{WorkspaceID: "w", Root: root, Apps: map[string]string{"android": "dev.vilox.fixture"}, Policy: map[string]any{}, Evidence: map[string]any{}}
	if err := s.Put(t.Context(), "workspace", "w", "w", w); err != nil {
		t.Fatal(err)
	}
	ev, err := evidence.New(s)
	if err != nil {
		t.Fatal(err)
	}
	p, err := testdevice.New(filepath.Join(root, "device"))
	if err != nil {
		t.Fatal(err)
	}
	authority := authority.New(s, ev, []providers.Provider{p})
	if _, err := authority.List(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if err := authority.ProbeControls(t.Context()); err != nil {
		t.Fatal(err)
	}
	hold, err := authority.Acquire(t.Context(), "w", "fake-device", "r", "run")
	if err != nil {
		t.Fatal(err)
	}
	run := contracts.Run{RunID: "r", WorkspaceID: "w", Kind: "exploration", DefinitionHash: "d", Lifecycle: "running", DeviceIDs: []string{hold.DeviceID}, AttemptIDs: []string{"a", "sealed"}}
	attempt := contracts.Attempt{AttemptID: "a", RunID: "r", TestID: "t", DefinitionHash: "d", DeviceID: hold.DeviceID, HoldID: hold.HoldID, EpochAtStart: hold.Epoch, SessionIDAtStart: hold.SessionID, Lifecycle: "running", EvidenceComplete: true, Checks: []contracts.CheckResult{{ObligationID: "original-failure", Required: true, Status: "fail", Source: "ui", Method: "deterministic"}}}
	sealed := attempt
	sealed.AttemptID, sealed.TestID, sealed.Lifecycle, sealed.SealedAt = "sealed", "s", "completed", store.Now()
	sealed.Verdict = Verdict(sealed)
	run.CoverageTargets = coverageTargetsForTest(map[string]contracts.Device{hold.DeviceID: {Platform: "android", Kind: "unknown"}})
	plan, err := makeRunPlan(run, workersup.Definition{Manifest: []workersup.ManifestTest{{TestID: "t"}, {TestID: "s"}}})
	if err != nil {
		t.Fatal(err)
	}
	scope := emptyNativeScope(run)
	scope.Holds = append(scope.Holds, RunNativeHold{HoldID: hold.HoldID, DeviceID: hold.DeviceID, Epoch: hold.Epoch})
	if err := s.Batch(t.Context(), []store.Doc{
		{Kind: "run", ID: "r", Workspace: "w", Value: run},
		{Kind: "attempt", ID: "a", Workspace: "w", Value: attempt},
		{Kind: "attempt", ID: "sealed", Workspace: "w", Value: sealed},
		{Kind: "exploration_definition", ID: "d", Workspace: "w", Value: ExplorationDefinition{Workspace: w}},
		{Kind: "run_plan", ID: "r", Workspace: "w", Value: plan},
		{Kind: "run_native_scope", ID: "r", Workspace: "w", Value: scope},
	}, "fixture", "r", nil); err != nil {
		t.Fatal(err)
	}
	o := New(s, authority, authz.New(s), ev, nil, nil)
	// Hold the real publisher's commit gate. Op must return after acceptance,
	// without a FULL barrier for this fact; the process exits before releasing it.
	s.EvidenceState().Gate.Lock()
	_, err = o.Op(t.Context(), visualPrincipal(attempt), "w", "a", "fixture.open", nil)
	if err == nil || err.Error() != "FIXTURE_NAME_REQUIRED" {
		t.Fatal(err)
	}
	value, exists := o.stepTraces.Load("a")
	if !exists {
		t.Fatal("actual terminal observation was not accepted")
	}
	trace := value.(*attemptStepTrace)
	trace.mu.Lock()
	if len(trace.pending) != 1 {
		t.Fatal("missing accepted receipt", trace.summaryLocked())
	}
	completed, resultErr := trace.pending[0].Result()
	trace.mu.Unlock()
	if completed || resultErr != nil || len(recordedSteps(t, o, "a")) != 0 {
		t.Fatal("crash fixture already committed its fact")
	}
	fmt.Println("STEP_TERMINAL_ACCEPTED_NOT_DURABLE")
	// Intentionally bypass Store.Close/Evidence.Close, which would correctly
	// drain. Only this isolated test process exits; no Engine process is touched.
	os.Exit(0)
}

func TestStepTraceCrashRecoveryMarksUnknownTraceWithoutChangingSealedHistory(t *testing.T) {
	root := t.TempDir()
	command := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestStepTraceAbruptHostExitHelper$", "-test.count=1")
	command.Env = append(os.Environ(), stepCrashRootEnv+"="+root)
	output, err := command.CombinedOutput()
	if err != nil || !strings.Contains(string(output), "STEP_TERMINAL_ACCEPTED_NOT_DURABLE") {
		t.Fatal("actual SQLite crash fixture did not establish pending acceptance", string(output), err)
	}
	db, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	var originalSealed []byte
	if err := db.DB.QueryRow("SELECT body FROM docs WHERE kind='attempt' AND id='sealed'").Scan(&originalSealed); err != nil {
		t.Fatal(err)
	}
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	p, err := testdevice.New(filepath.Join(root, "device"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close() })
	a := authority.New(db, ev, []providers.Provider{p})
	o := New(db, a, authz.New(db), ev, nil, nil)
	if len(recordedSteps(t, o, "a")) != 0 {
		t.Fatal("undurable step survived the actual process exit")
	}
	if err := a.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := o.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	var recovered contracts.Attempt
	if _, err := db.GetInWorkspace(t.Context(), "attempt", "a", "w", &recovered); err != nil {
		t.Fatal(err)
	}
	if recovered.SealedAt == "" || recovered.Lifecycle != "host_interrupted" || recovered.EvidenceComplete || !contains(recovered.Verdict.Flags, "trace_incomplete") || recovered.Verdict.Headline != "fail" || recovered.Checks[0].ObligationID != "original-failure" {
		t.Fatal("unknown lost observations became a complete trace or overwrote original failure", recovered)
	}
	var finalSealed []byte
	if err := db.DB.QueryRow("SELECT body FROM docs WHERE kind='attempt' AND id='sealed'").Scan(&finalSealed); err != nil {
		t.Fatal(err)
	}
	if string(finalSealed) != string(originalSealed) {
		t.Fatal("recovery rewrote sealed attempt history")
	}
	if len(recordedSteps(t, o, "a")) != 0 {
		t.Fatal("recovery replayed or fabricated lost authored operations")
	}
	events, err := db.Events(t.Context(), 0, "w", 10000)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if event.Kind == "attempt.sealed" && event.SubjectID == "a" && event.Data != nil {
			t.Fatal("recovery fabricated lost step counts", event)
		}
	}
	if err := ev.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}
