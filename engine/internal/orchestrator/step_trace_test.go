package orchestrator

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
)

type recordedStep struct {
	fact stepTerminalFact
	seq  int64
}

func recordedSteps(t *testing.T, o *Orchestrator, attempt string) []recordedStep {
	t.Helper()
	events, err := o.Store.Events(t.Context(), 0, "w", 10000)
	if err != nil {
		t.Fatal(err)
	}
	var steps []recordedStep
	for _, event := range events {
		if event.Kind != stepTerminalEvent || event.SubjectID != attempt {
			continue
		}
		var fact stepTerminalFact
		if err := contracts.DecodeJSON(evidenceJSON(event.Data), &fact); err != nil {
			t.Fatal(err)
		}
		seq, err := strconv.ParseInt(event.Seq, 10, 64)
		if err != nil || fact.AttemptID != attempt || event.WorkspaceID != "w" {
			t.Fatal(event, err)
		}
		steps = append(steps, recordedStep{fact, seq})
	}
	return steps
}

func stepFixture(t *testing.T) (*Orchestrator, contracts.Run, contracts.Attempt) {
	t.Helper()
	o, _, a := scopedAttempt(t, "hierarchical")
	o.Auth = authz.New(o.Store)
	o.Workers = &workersup.Supervisor{Store: o.Store}
	r := contracts.Run{RunID: a.RunID, WorkspaceID: "w", Kind: "exploration", Lifecycle: "running", DefinitionHash: a.DefinitionHash, DeviceIDs: []string{a.DeviceID}}
	if err := o.Store.Put(t.Context(), "run", r.RunID, "w", r); err != nil {
		t.Fatal(err)
	}
	if err := o.registerAttempt(t.Context(), r, a); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := o.Evidence.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	return o, r, a
}

func drainSteps(t *testing.T, o *Orchestrator, attempt string) stepTraceSummary {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	summary, err := o.drainStepTrace(ctx, attempt)
	if err != nil {
		t.Fatal(summary, err)
	}
	return summary
}

func TestStepTraceRejectsForeignPrincipalAndClosedAttemptWithoutFacts(t *testing.T) {
	o, _, a := stepFixture(t)
	valid := visualPrincipal(a)
	foreign := valid
	foreign.AttemptID = "foreign"
	for _, tc := range []struct {
		principal authz.Principal
		workspace string
	}{{foreign, "w"}, {authz.Principal{Kind: "studio", Scopes: []string{"attempt"}, Workspaces: []string{"w"}, AttemptID: a.AttemptID}, "w"}, {valid, "another"}} {
		if _, err := o.Op(t.Context(), tc.principal, tc.workspace, a.AttemptID, "fixture.open", map[string]any{"name": "private-secret"}); err == nil {
			t.Fatal("foreign operation admitted")
		}
	}
	for _, state := range []string{"completed", "sealed"} {
		stored := a
		stored.Lifecycle = state
		if state == "sealed" {
			stored.SealedAt = store.Now()
		}
		if err := o.Store.Put(t.Context(), "attempt", a.AttemptID, "w", stored); err != nil {
			t.Fatal(err)
		}
		if _, err := o.Op(t.Context(), valid, "w", a.AttemptID, "fixture.open", map[string]any{"name": "private-secret"}); err == nil {
			t.Fatal("inactive attempt admitted")
		}
	}
	if _, ok := o.stepTraces.Load(a.AttemptID); ok || len(recordedSteps(t, o, a.AttemptID)) != 0 {
		t.Fatal("foreign/inactive operation leaked terminal facts")
	}
}

func TestStepTraceRecordsReturnedErrorAndExactOwnedReferences(t *testing.T) {
	o, _, a := stepFixture(t)
	params := map[string]any{"text": "private-author-body", "name": "trace attachment", "contentType": "text/plain"}
	value, err := o.Op(t.Context(), visualPrincipal(a), "w", a.AttemptID, "artifact.attach", params)
	if err != nil {
		t.Fatal(err)
	}
	ref := getString(value.(map[string]any), "evidenceId")
	if _, err := o.Op(t.Context(), visualPrincipal(a), "w", a.AttemptID, "fixture.open", map[string]any{}); err == nil || err.Error() != "FIXTURE_NAME_REQUIRED" {
		t.Fatal("original operation error changed", err)
	}
	summary := drainSteps(t, o, a.AttemptID)
	steps := recordedSteps(t, o, a.AttemptID)
	if summary.Expected != 2 || summary.Durable != 2 || len(steps) != 2 {
		t.Fatal(summary, steps)
	}
	seenIDs := map[string]bool{}
	for _, step := range steps {
		fact := step.fact
		start, e1 := time.Parse(time.RFC3339Nano, fact.StartedAt)
		finish, e2 := time.Parse(time.RFC3339Nano, fact.FinishedAt)
		if !strings.HasPrefix(fact.StepID, "step_") || seenIDs[fact.StepID] || fact.RunID != a.RunID || fact.DeviceID != a.DeviceID || e1 != nil || e2 != nil || finish.Before(start) {
			t.Fatal("invalid Engine identity or actual interval", fact)
		}
		seenIDs[fact.StepID] = true
		if fact.Operation == "artifact.attach" {
			if fact.Ordinal != 1 || fact.Status != "returned" || fact.ErrorCode != "" || !reflect.DeepEqual(fact.EvidenceRefs, []string{ref}) || len(fact.InputRefs) != 0 {
				t.Fatal(fact)
			}
		} else if fact.Operation != "fixture.open" || fact.Ordinal != 2 || fact.Status != "error" || fact.ErrorCode != "FIXTURE_NAME_REQUIRED" {
			t.Fatal(fact)
		}
		if strings.Contains(string(evidenceJSON(fact)), params["text"].(string)) {
			t.Fatal("terminal trace serialized arbitrary parameters")
		}
	}
}

func TestStepTraceRecursiveVisualInputHasOneAuthorBoundary(t *testing.T) {
	o, p, a, _ := visualFixture(t, func(_ int, _ string) map[string]any { return visualAnswer([]float64{0.4, 0.4, 0.6, 0.6}) })
	target := locateFixtureTarget(t, o, a, "direct")
	value, err := o.Op(t.Context(), visualPrincipal(a), "w", a.AttemptID, "agent.targetInput", map[string]any{"targetId": target.TargetID, "inputId": "trace-input", "operation": "tap"})
	if err != nil || value.(contracts.NativeInput).Settlement != "settled_ok" {
		t.Fatal(value, err)
	}
	drainSteps(t, o, a.AttemptID)
	steps := recordedSteps(t, o, a.AttemptID)
	if len(steps) != 2 || p.inputs.Load() != 1 {
		t.Fatal("recursive private input produced another author step", steps, p.inputs.Load())
	}
	for _, step := range steps {
		if step.fact.Operation == "agent.targetInput" {
			if !reflect.DeepEqual(step.fact.InputRefs, []string{"trace-input"}) || len(step.fact.EvidenceRefs) == 0 {
				t.Fatal("outer author lost actual recursive input/evidence", step)
			}
		} else if step.fact.Operation != "agent.locate" {
			t.Fatal(step)
		}
	}
}

func TestStepTraceUnknownEffectAndUntrustedResultNeverBecomeSuccess(t *testing.T) {
	o, _, a := stepFixture(t)
	ctx := context.WithValue(t.Context(), authoredStepBoundary{}, true)
	ctx, step := o.beginAuthoredStep(ctx, "w", a, "native.action")
	o.finishAuthoredStep(ctx, step, contracts.NativeOperationOutcome{Status: "unknown", InputRefs: []string{"actual-input"}}, nil)
	ctx = context.WithValue(t.Context(), authoredStepBoundary{}, true)
	ctx, step = o.beginAuthoredStep(ctx, "w", a, "backend")
	o.finishAuthoredStep(ctx, step, map[string]any{"inputRefs": []string{"foreign-input"}, "evidenceId": "foreign-evidence", "secret": "private-response"}, errors.New("BACKEND_HTTP_503: private-error-detail"))
	drainSteps(t, o, a.AttemptID)
	for _, recorded := range recordedSteps(t, o, a.AttemptID) {
		fact := recorded.fact
		if fact.Operation == "native.action" {
			if fact.Status != "returned" || !reflect.DeepEqual(fact.InputRefs, []string{"actual-input"}) {
				t.Fatal("unknown effect claimed success", fact)
			}
		} else if fact.Status != "error" || fact.ErrorCode != "BACKEND_HTTP_503" || len(fact.InputRefs) != 0 || len(fact.EvidenceRefs) != 0 {
			t.Fatal("untrusted map/error detail entered trace", fact)
		}
		if bytes.Contains(evidenceJSON(fact), []byte("private-")) {
			t.Fatal("private result or error detail serialized", fact)
		}
	}
	if publicStepOperation("author-secret-operation") != "unknown" || publicStepOperation("native.action") != "native.action" {
		t.Fatal("operation names did not come from authoritative catalog")
	}
}

func TestStepTraceCancelledWaitKeepsReceiptAndSealWaitsForItsCommit(t *testing.T) {
	o, run, a := stepFixture(t)
	gate := &o.Store.EvidenceState().Gate
	gate.Lock()
	var once sync.Once
	unblock := func() { once.Do(gate.Unlock) }
	defer unblock()
	// This invalid author operation has no synchronous document write. Only its
	// terminal metadata is accepted while the evidence writer is blocked.
	_, err := o.Op(t.Context(), visualPrincipal(a), "w", a.AttemptID, "fixture.open", nil)
	if err == nil || err.Error() != "FIXTURE_NAME_REQUIRED" {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	summary, err := o.drainStepTrace(ctx, a.AttemptID)
	if err == nil || summary.Pending != 1 || len(recordedSteps(t, o, a.AttemptID)) != 0 {
		t.Fatal("cancelled wait erased or pretended to commit accepted metadata", summary, err)
	}
	a.Lifecycle = "author_error"
	finished := make(chan contracts.Attempt, 1)
	go func() {
		finished <- o.finishAttempt(run, workersup.Definition{}, workersup.ManifestTest{}, contracts.Device{}, contracts.Hold{}, a, false)
	}()
	select {
	case result := <-finished:
		t.Fatal("sealed before accepted terminal fact was durable", result)
	case <-time.After(20 * time.Millisecond):
	}
	unblock()
	select {
	case result := <-finished:
		if result.SealedAt == "" || result.Lifecycle != "author_error" || !result.EvidenceComplete {
			t.Fatal(result)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("seal did not finish after commit")
	}
	steps := recordedSteps(t, o, a.AttemptID)
	if len(steps) != 1 {
		t.Fatal("wait/finish replayed terminal fact", steps)
	}
	events, err := o.Store.Events(t.Context(), 0, "w", 10000)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if event.Kind == "attempt.sealed" && event.SubjectID == a.AttemptID {
			seq, _ := strconv.ParseInt(event.Seq, 10, 64)
			if seq <= steps[0].seq {
				t.Fatal("seal preceded terminal durable event")
			}
		}
	}
	if _, ok := o.stepTraces.Load(a.AttemptID); ok {
		t.Fatal("sealed attempt retained completed receipts")
	}
}

func TestStepTracePublicationFailurePreservesOperationAndRecordedFailureAtSeal(t *testing.T) {
	o, run, a := stepFixture(t)
	item, release, err := o.Evidence.PutPinned(t.Context(), "w", "trace-fixture", []byte("original"))
	if err != nil {
		t.Fatal(err)
	}
	release()
	if err := o.Evidence.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	_, err = o.Op(t.Context(), visualPrincipal(a), "w", a.AttemptID, "fixture.open", nil)
	if err == nil || err.Error() != "FIXTURE_NAME_REQUIRED" {
		t.Fatal("trace publication changed the author error", err)
	}
	// These facts arrive after the caller's attempt snapshot. The final CAS must
	// retain them while merging the trace-incomplete result into the same revision.
	stored := a
	stored.Checks = append([]contracts.CheckResult(nil), a.Checks...)
	stored.Checks[0].Status = "fail"
	stored.Checks[0].EvidenceRefs = []string{item.EvidenceID}
	stored.EvidenceRefs = []string{item.EvidenceID}
	stored.Attachments = []contracts.AttemptAttachment{{Name: "retained", ContentType: "text/plain", EvidenceID: item.EvidenceID}}
	if err := o.Store.Put(t.Context(), "attempt", a.AttemptID, "w", stored); err != nil {
		t.Fatal(err)
	}
	a.Lifecycle = "author_error"
	result := o.finishAttempt(run, workersup.Definition{}, workersup.ManifestTest{}, contracts.Device{}, contracts.Hold{}, a, false)
	if result.SealedAt == "" || result.Lifecycle != "author_error" || result.Verdict.Headline != "fail" || result.EvidenceComplete || !contains(result.Verdict.Flags, "trace_incomplete") || !reflect.DeepEqual(result.Checks, stored.Checks) || !reflect.DeepEqual(result.Attachments, stored.Attachments) || !reflect.DeepEqual(result.EvidenceRefs, stored.EvidenceRefs) {
		t.Fatal("trace failure changed/lost original execution verdict or concurrent facts", result)
	}
	var persisted contracts.Attempt
	if _, err := o.Store.GetInWorkspace(t.Context(), "attempt", a.AttemptID, "w", &persisted); err != nil || persisted.EvidenceComplete || !contains(persisted.Verdict.Flags, "trace_incomplete") {
		t.Fatal("incomplete trace was not in final durable CAS", persisted, err)
	}
	if len(recordedSteps(t, o, a.AttemptID)) != 0 {
		t.Fatal("failed publication pretended durable")
	}
	events, err := o.Store.Events(t.Context(), 0, "w", 10000)
	if err != nil {
		t.Fatal(err)
	}
	var saved *stepTraceSummary
	for _, event := range events {
		if event.Kind == "attempt.sealed" && event.SubjectID == a.AttemptID {
			var data struct {
				StepTrace *stepTraceSummary `json:"stepTrace"`
			}
			if err := contracts.DecodeJSON(evidenceJSON(event.Data), &data); err != nil {
				t.Fatal(err)
			}
			saved = data.StepTrace
		}
	}
	if saved == nil || saved.Expected != 1 || saved.Durable != 0 || saved.Failed != 1 || saved.Pending != 0 {
		t.Fatal("final seal lost actual trace accounting", saved)
	}
	for _, closure := range persisted.Cleanup {
		if closure.Kind == "step_trace" {
			t.Fatal("publication failure was confused with a live resource", closure)
		}
	}
}

func TestStepTraceAcceptedCommitConflictIsIncompleteAtFinalAttemptCAS(t *testing.T) {
	o, run, a := stepFixture(t)
	gate := &o.Store.EvidenceState().Gate
	gate.Lock()
	var once sync.Once
	unblock := func() { once.Do(gate.Unlock) }
	defer unblock()
	_, err := o.Op(t.Context(), visualPrincipal(a), "w", a.AttemptID, "fixture.open", nil)
	if err == nil || err.Error() != "FIXTURE_NAME_REQUIRED" {
		t.Fatal(err)
	}
	var workspace contracts.Workspace
	if _, err := o.Store.GetInWorkspace(t.Context(), "workspace", "w", "w", &workspace); err != nil {
		t.Fatal(err)
	}
	// A real workspace revision change invalidates the publisher's frozen scope
	// guard. Acceptance must not be reported as durable despite this failed CAS.
	workspace.Name = "changed while terminal commit pending"
	if err := o.Store.Put(t.Context(), "workspace", "w", "w", workspace); err != nil {
		t.Fatal(err)
	}
	unblock()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	summary, err := o.drainStepTrace(ctx, a.AttemptID)
	if err == nil || summary.Expected != 1 || summary.Durable != 0 || summary.Failed != 1 || o.Store.DispatchError() != nil {
		t.Fatal("failed accepted receipt claimed durability or fenced unrelated writes", summary, err, o.Store.DispatchError())
	}
	a.Lifecycle = "author_error"
	result := o.finishAttempt(run, workersup.Definition{}, workersup.ManifestTest{}, contracts.Device{}, contracts.Hold{}, a, false)
	if result.SealedAt == "" || result.EvidenceComplete || !contains(result.Verdict.Flags, "trace_incomplete") || result.Lifecycle != "author_error" || len(recordedSteps(t, o, a.AttemptID)) != 0 {
		t.Fatal("accepted publication failure disappeared at seal", result)
	}
}

// The same physical WAL measurement as the publisher acceptance test, applied
// here to the actual Op hook. No step adds its own synchronous Store.Batch.
func stepWALCommits(t *testing.T, root string) int {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, "state.sqlite-wal"))
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) == 0 {
		return 0
	}
	if len(raw) < 32 {
		t.Fatal("incomplete WAL")
	}
	page := int(binary.BigEndian.Uint32(raw[8:12]))
	if page < 512 || page > 65536 || (len(raw)-32)%(24+page) != 0 {
		t.Fatal("incomplete WAL frames")
	}
	count := 0
	for offset := 32; offset < len(raw); offset += 24 + page {
		if !bytes.Equal(raw[offset+8:offset+16], raw[16:24]) {
			t.Fatal("unexpected stale WAL after isolated TRUNCATE")
		}
		if binary.BigEndian.Uint32(raw[offset+4:offset+8]) != 0 {
			count++
		}
	}
	return count
}

func TestStepTraceActualOpAdmissionUsesBoundedMergedFULLCommits(t *testing.T) {
	o, _, a := stepFixture(t)
	// Warm only the authoritative operation-name catalog, not a fake trace path.
	_ = publicStepOperation("fixture.open")
	if _, err := o.Store.DB.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatal(err)
	}
	gate := &o.Store.EvidenceState().Gate
	gate.Lock()
	var once sync.Once
	unblock := func() { once.Do(gate.Unlock) }
	defer unblock()
	start := time.Now()
	count := contracts.MaxEvidencePublishJobs
	for i := 0; i < count; i++ {
		_, err := o.Op(t.Context(), visualPrincipal(a), "w", a.AttemptID, "fixture.open", nil)
		if err == nil || err.Error() != "FIXTURE_NAME_REQUIRED" {
			t.Fatal(err)
		}
	}
	elapsed := time.Since(start)
	if commits := stepWALCommits(t, o.Store.Root); commits != 0 {
		t.Fatal("per-step synchronous transaction added", commits)
	}
	// One more admitted operation is rejected only by the bounded trace queue;
	// its original author error remains authoritative and no retry is attempted.
	_, err := o.Op(t.Context(), visualPrincipal(a), "w", a.AttemptID, "fixture.open", nil)
	if err == nil || err.Error() != "FIXTURE_NAME_REQUIRED" {
		t.Fatal(err)
	}
	unblock()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	summary, err := o.drainStepTrace(ctx, a.AttemptID)
	if err == nil || summary.Expected != int64(count+1) || summary.Durable != int64(count) || summary.Failed != 1 || summary.Pending != 0 {
		t.Fatal("capacity refusal was erased", summary, err)
	}
	commits := stepWALCommits(t, o.Store.Root)
	if commits < 1 || commits > (count+contracts.MaxEvidenceCommitBatch-1)/contracts.MaxEvidenceCommitBatch+1 || len(recordedSteps(t, o, a.AttemptID)) != count {
		t.Fatal("Op facts did not use merged FULL transactions", commits, summary)
	}
	t.Logf("%d real admitted Op calls: %s (%s/op), zero admission commits, %d actual FULL commits; one overflow retained as failed", count, elapsed, elapsed/time.Duration(count), commits)
}

func TestStepTraceCancelledTerminalIsDurableAfterCallerCancellation(t *testing.T) {
	o, _, a := stepFixture(t)
	ctx := context.WithValue(t.Context(), authoredStepBoundary{}, true)
	ctx, cancel := context.WithCancel(ctx)
	ctx, step := o.beginAuthoredStep(ctx, "w", a, "net.request")
	cancel()
	o.finishAuthoredStep(ctx, step, nil, fmt.Errorf("ATTEMPT_CANCELLED: %w", context.Canceled))
	drainSteps(t, o, a.AttemptID)
	steps := recordedSteps(t, o, a.AttemptID)
	if len(steps) != 1 || steps[0].fact.Status != "cancelled" || steps[0].fact.ErrorCode != "ATTEMPT_CANCELLED" {
		t.Fatal(steps)
	}
	// A debug gate is an internal RPC, never a second authored operation.
	ctx = context.WithValue(t.Context(), authoredStepBoundary{}, true)
	if _, step := o.beginAuthoredStep(ctx, "w", a, "debug.checkpoint"); step != nil {
		t.Fatal("internal checkpoint counted as an author step")
	}
}
