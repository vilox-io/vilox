package appsource

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"syscall"
	"testing"
)

func unknownFailureSource(t *testing.T) (*Manager, Binding, Snapshot, Result, []byte) {
	t.Helper()
	return unknownFailureSourceAction(t, "install")
}

func unknownFailureSourceAction(t *testing.T, action string) (*Manager, Binding, Snapshot, Result, []byte) {
	t.Helper()
	m, spec, target := sourceFixture(t, "late-failure")
	spec.Request.Action = action
	if action == "install" {
		spec.Request.Artifact = filepath.Join(target, "original.hap")
		if err := os.WriteFile(spec.Request.Artifact, []byte("original package"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	b, err := m.Prepare(context.Background(), spec)
	if err != nil || m.Dispatch(context.Background(), b) != nil {
		t.Fatal(err)
	}
	s := awaitSource(t, m, b, func(s Snapshot) bool { return s.Closed && s.Journal.Result != nil })
	if s.Journal.Result.Outcome != "unknown" || len(s.Journal.Commands) != 1 || s.Journal.Commands[0].ExitCode != 0 {
		t.Fatal("fixture did not retain complete uncertain original", s)
	}
	dir, _ := m.directory(spec)
	raw, err := os.ReadFile(filepath.Join(dir, "journal.json"))
	if err != nil {
		t.Fatal(err)
	}
	result := Result{Outcome: "settled_error", Proof: "platform-terminal-refusal", ErrorCode: "PLATFORM_TERMINAL_REFUSAL", At: s.Journal.Commands[0].FinishedAt}
	return m, b, s, result, raw
}

func TestLaunchFailureResolutionPreservesOriginalSourceWithoutRedispatch(t *testing.T) {
	m, b, original, result, raw := unknownFailureSourceAction(t, "launch")
	ctx := context.Background()
	closed, err := m.ResolveFailure(ctx, b, original.Journal.Commands[0], result)
	if err != nil || !closed.Closed || closed.Gate != "closed" || closed.Resolution == nil || closed.Journal.Result.Outcome != "unknown" {
		t.Fatal(closed, err)
	}
	restarted := New(m.Root, m.Executable, m.Args...)
	again, err := restarted.ResolveFailure(ctx, b, original.Journal.Commands[0], result)
	if err != nil || !reflect.DeepEqual(closed, again) {
		t.Fatal("launch resolution was not idempotent", again, err)
	}
	dir, err := m.directory(b.Spec)
	if err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(filepath.Join(dir, "journal.json"))
	if err != nil || !bytes.Equal(raw, after) {
		t.Fatal("launch resolution changed original journal", err)
	}
	if err = m.Dispatch(ctx, b); err == nil {
		t.Fatal("resolved launch was dispatched again")
	}
}

func TestLiveTerminalResultRequiresItsOriginalCompleteCommandStreams(t *testing.T) {
	for _, mode := range []string{"match", "stderr", "mismatch"} {
		t.Run(mode, func(t *testing.T) {
			m, spec, _ := sourceFixture(t, "terminal-stream-"+mode)
			ctx := context.Background()
			b, err := m.Prepare(ctx, spec)
			if err != nil {
				t.Fatal(err)
			}
			if err = m.Dispatch(ctx, b); err != nil {
				t.Fatal(err)
			}
			s := awaitSource(t, m, b, func(s Snapshot) bool { return s.Closed && s.Journal.Result != nil })
			if mode == "match" {
				if s.Journal.Result.Outcome != "settled_error" || s.Journal.Result.Proof == "" {
					t.Fatal("complete terminal receipt was not accepted", s)
				}
			} else if s.Journal.Result.Outcome != "unknown" || s.Journal.Result.ErrorCode != "APP_TERMINAL_RECEIPT_UNCONFIRMED" || s.Journal.Result.Proof != "" {
				t.Fatal("uninterpreted command bytes became a terminal failure", s)
			}
		})
	}
}

func TestFailureResolutionPreservesOriginalAndIsIdempotentAcrossRestart(t *testing.T) {
	m, b, original, result, raw := unknownFailureSource(t)
	ctx := context.Background()
	closed, err := m.ResolveFailure(ctx, b, original.Journal.Commands[0], result)
	if err != nil || closed.Gate != "closed" || !closed.Closed || closed.Resolution == nil || closed.Journal.Result.Outcome != "unknown" {
		t.Fatal(closed, err)
	}
	dir, _ := m.directory(b.Spec)
	resolution, _ := os.ReadFile(filepath.Join(dir, "resolution.json"))
	for n := 0; n < 2; n++ {
		m = New(m.Root, m.Executable, m.Args...)
		again, err := m.ResolveFailure(ctx, b, original.Journal.Commands[0], result)
		if err != nil || !reflect.DeepEqual(closed, again) {
			t.Fatal("restart changed recorded resolution", again, err)
		}
		if _, err = m.Close(ctx, b, nil); err != nil {
			t.Fatal("resolved source cannot be normally closed", err)
		}
	}
	result.Proof = "different-proof"
	if _, err = m.ResolveFailure(ctx, b, original.Journal.Commands[0], result); err == nil {
		t.Fatal("conflicting terminal result replaced resolution")
	}
	after, _ := os.ReadFile(filepath.Join(dir, "journal.json"))
	afterResolution, _ := os.ReadFile(filepath.Join(dir, "resolution.json"))
	if !bytes.Equal(raw, after) || !bytes.Equal(resolution, afterResolution) {
		t.Fatal("recovery changed original journal or appended resolution")
	}
	if err = m.Dispatch(ctx, b); err == nil {
		t.Fatal("resolved command was permitted to dispatch again")
	}
}

func TestFailureResolutionRecoversAppendBeforeGateClosure(t *testing.T) {
	m, b, s, result, original := unknownFailureSource(t)
	dir, _ := m.directory(b.Spec)
	r := FailureResolution{Binding: s.Journal.Binding, Command: s.Journal.Commands[0], Result: result}
	// This is the actual persisted boundary before ResolveFailure closes gate.
	if err := writeJSON(dir, "resolution.json", r); err != nil {
		t.Fatal(err)
	}
	restarted := New(m.Root, m.Executable, m.Args...)
	pending, err := restarted.Inspect(context.Background(), b)
	if err != nil || pending.Gate != "dispatched" || pending.Resolution == nil {
		t.Fatal(pending, err)
	}
	closed, err := restarted.ResolveFailure(context.Background(), b, r.Command, r.Result)
	if err != nil || closed.Gate != "closed" || !closed.Closed {
		t.Fatal(closed, err)
	}
	after, _ := os.ReadFile(filepath.Join(dir, "journal.json"))
	if !bytes.Equal(original, after) {
		t.Fatal("restart rewrote unknown journal")
	}
}

func TestFailureResolutionRefusesIncompleteOrChangedOriginal(t *testing.T) {
	for name, mutate := range map[string]func(*Journal){
		"truncated stdout":  func(j *Journal) { j.Commands[0].OutputComplete = false },
		"children remain":   func(j *Journal) { j.Commands[0].ChildrenClosed = false },
		"signal":            func(j *Journal) { j.Commands[0].Signal = "killed" },
		"host error":        func(j *Journal) { j.Commands[0].ErrorCode = "PLATFORM_COMMAND_FAILED" },
		"host exit":         func(j *Journal) { j.Commands[0].ExitCode = 1 },
		"missing finish":    func(j *Journal) { j.Commands[0].FinishedAt = "" },
		"changed output":    func(j *Journal) { j.Commands[0].Stdout = []byte("different receipt") },
		"changed args":      func(j *Journal) { j.Commands[0].Args = []string{"different command"} },
		"transaction":       func(j *Journal) { j.Transactions["other"] = map[string]string{"id": "1"} },
		"multiple commands": func(j *Journal) { c := j.Commands[0]; c.Number = 2; j.Commands = append(j.Commands, c) },
	} {
		t.Run(name, func(t *testing.T) {
			m, b, original, result, _ := unknownFailureSource(t)
			raw, _ := json.Marshal(original.Journal)
			var changed Journal
			if err := json.Unmarshal(raw, &changed); err != nil {
				t.Fatal(err)
			}
			mutate(&changed)
			dir, _ := m.directory(b.Spec)
			if err := writeJSON(dir, "journal.json", changed); err != nil {
				t.Fatal(err)
			}
			expected := changed.Commands[0]
			if name == "changed output" || name == "changed args" {
				expected = original.Journal.Commands[0]
			}
			if _, err := m.ResolveFailure(context.Background(), b, expected, result); err == nil {
				t.Fatal("unconfirmed or changed command resolved")
			}
			if _, err := os.Stat(filepath.Join(dir, "resolution.json")); !os.IsNotExist(err) {
				t.Fatal("invalid command appended a resolution", err)
			}
		})
	}
}

func TestFailureResolutionRequiresExactBindingClosedOwnerAndTerminalResult(t *testing.T) {
	m, b, s, result, _ := unknownFailureSource(t)
	ctx := context.Background()
	wrong := b
	wrong.Spec.PrincipalID = "other"
	if _, err := m.ResolveFailure(ctx, wrong, s.Journal.Commands[0], result); err == nil {
		t.Fatal("different owner resolved source")
	}
	dir, _ := m.directory(b.Spec)
	owner, err := os.OpenFile(filepath.Join(dir, "owner.lock"), os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	if err = syscall.Flock(int(owner.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if _, err = m.ResolveFailure(ctx, b, s.Journal.Commands[0], result); err == nil {
		t.Fatal("active owner source resolved")
	}
	_ = syscall.Flock(int(owner.Fd()), syscall.LOCK_UN)
	for _, change := range []func(*Result){
		func(r *Result) { r.Outcome = "settled_ok" },
		func(r *Result) { r.Proof = "" },
		func(r *Result) { r.ErrorCode = "" },
		func(r *Result) { r.At = "" },
	} {
		invalid := result
		change(&invalid)
		if _, err = m.ResolveFailure(ctx, b, s.Journal.Commands[0], invalid); err == nil {
			t.Fatal("invalid terminal result resolved", invalid)
		}
	}
	if _, err = os.Stat(filepath.Join(dir, "resolution.json")); !os.IsNotExist(err) {
		t.Fatal("invalid recovery wrote resolution", err)
	}
}

func TestFailureResolutionInspectRefusesChangedOriginalAfterAppend(t *testing.T) {
	m, b, original, result, _ := unknownFailureSource(t)
	ctx := context.Background()
	if _, err := m.ResolveFailure(ctx, b, original.Journal.Commands[0], result); err != nil {
		t.Fatal(err)
	}
	original.Journal.Commands[0].Stdout = []byte("different platform receipt")
	dir, _ := m.directory(b.Spec)
	if err := writeJSON(dir, "journal.json", original.Journal); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Inspect(ctx, b); err == nil {
		t.Fatal("appended resolution accepted a changed original receipt")
	}
}
