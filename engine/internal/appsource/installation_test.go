package appsource

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/providers"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestInstallationCheckpointPreventsFalseBeforeEffectClosure(t *testing.T) {
	m, spec, _ := sourceFixture(t, "installation-partial")
	spec.Device.Platform = "harmony"
	spec.Request.Action = "install"
	b, err := m.Prepare(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.Dispatch(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	s := awaitSource(t, m, b, func(s Snapshot) bool { return s.Closed && s.Journal.Result != nil })
	if s.Journal.Result.Outcome != "unknown" || s.Journal.Installation == nil || len(s.Journal.Commands) != 0 {
		t.Fatal("remote preparation effect was rejected as no-tool", s)
	}
	if _, err = m.Close(context.Background(), b, nil); err == nil {
		t.Fatal("closed unknown remote installation based on zero local commands")
	}
	original := *s.Journal.Installation
	inspection := original
	inspection.Outcome = "settled_error"
	inspection.Proof = "original-bms-refusal"
	inspection.ErrorCode = "HARMONY_INSTALL_FAILED"
	inspection.ProducerClosed = true
	inspection.MaterialClosed = true
	inspection.Evidence = map[string][]byte{"job": []byte("job"), "ready": []byte("ready"), "done": []byte("done")}
	dir, _ := m.directory(spec)
	before, _ := os.ReadFile(filepath.Join(dir, "journal.json"))
	resolved, err := m.ResolveInstallation(context.Background(), b, original, inspection)
	if err != nil || resolved.InstallationResolution == nil || resolved.InstallationResolution.Result.Outcome != "settled_error" || resolved.Journal.Result.Outcome != "unknown" {
		t.Fatal(resolved, err)
	}
	restarted := New(m.Root, m.Executable, m.Args...)
	if _, err = restarted.ResolveInstallation(context.Background(), b, original, inspection); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(filepath.Join(dir, "journal.json"))
	if !bytes.Equal(before, after) {
		t.Fatal("original unknown rewritten")
	}
	inspection.Proof = "conflicting-proof"
	if _, err = restarted.ResolveInstallation(context.Background(), b, original, inspection); err == nil {
		t.Fatal("conflicting receipt accepted")
	}
	if err = m.Dispatch(context.Background(), b); err == nil {
		t.Fatal("source replayed")
	}
}
func TestInstallationCheckpointOwnTerminalResult(t *testing.T) {
	m, spec, _ := sourceFixture(t, "installation-terminal")
	spec.Device.Platform = "harmony"
	spec.Request.Action = "install"
	b, err := m.Prepare(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.Dispatch(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	s := awaitSource(t, m, b, func(s Snapshot) bool { return s.Closed && s.Journal.Result != nil })
	if s.Journal.Result.Outcome != "settled_error" || s.Journal.Result.Proof != "original-bms-refusal" {
		t.Fatal(s)
	}
	if _, err = m.Close(context.Background(), b, nil); err != nil {
		t.Fatal(err)
	}
}

func TestInstallationWaiterRetirementRequiresCheckpointAndExactSource(t *testing.T) {
	m, spec, _ := sourceFixture(t, "installation-partial")
	spec.Device.Platform = "harmony"
	spec.Request.Action = "install"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	b, err := m.Prepare(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.Dispatch(ctx, b); err != nil {
		t.Fatal(err)
	}
	original := awaitSource(t, m, b, func(s Snapshot) bool { return s.Closed && s.Journal.Result != nil })
	marker := filepath.Join(t.TempDir(), "terminated")
	ready := marker + ".ready"
	child := exec.Command("/bin/sh", "-c", `trap 'printf terminated > "$1"; exit 0' TERM; printf ready > "$2"; while :; do sleep 0.05; done`, "owned-waiter", marker, ready)
	child.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err = child.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- child.Wait() }()
	for {
		if _, readyErr := os.Stat(ready); readyErr == nil {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("waiter not ready")
		case <-time.After(time.Millisecond):
		}
	}
	identity, exists, err := providers.ReadRuntimeProcess(child.Process.Pid)
	if err != nil || !exists {
		t.Fatal(identity, exists, err)
	}
	defer func() {
		if current, alive, readErr := providers.ReadRuntimeProcess(identity.PID); readErr == nil && alive && current == identity {
			_ = syscall.Kill(-identity.PID, syscall.SIGKILL)
		}
	}()

	original.Journal.Commands = []CommandResult{{Number: 1, Tool: "/bin/sh", Args: []string{"original-recorded-waiter"}, IntentAt: now(), FinishedAt: now(), Process: &identity, ExitCode: -1, OutputComplete: false, ChildrenClosed: false}}
	dir, _ := m.directory(spec)
	if err = writeJSON(dir, "journal.json", original.Journal); err != nil {
		t.Fatal(err)
	}
	journalBefore, _ := os.ReadFile(filepath.Join(dir, "journal.json"))
	if _, err = m.RetireInstallationChildren(ctx, b); err == nil {
		t.Fatal("signalled waiter without terminal checkpoint")
	}
	inspection := *original.Journal.Installation
	inspection.Outcome = "unknown"
	inspection.ProducerClosed = true
	inspection.Proof = "not-terminal"
	inspection.Evidence = map[string][]byte{"job": []byte("job"), "ready": []byte("ready"), "done": []byte("done")}
	if _, err = m.CheckpointInstallationTerminal(ctx, b, *original.Journal.Installation, inspection); err == nil {
		t.Fatal("active/unknown effect became terminal")
	}
	if _, err = os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("unqualified path signalled original waiter")
	}
	inspection.Outcome = "settled_error"
	inspection.ErrorCode = "HARMONY_INSTALL_FAILED"
	inspection.Proof = "original-bms-terminal"
	wrong := b
	wrong.Spec.SourceID = "app_source_ffffffffffffffffffffffffffffffff"
	if _, err = m.CheckpointInstallationTerminal(ctx, wrong, *original.Journal.Installation, inspection); err == nil {
		t.Fatal("wrong source accepted")
	}
	if _, err = m.CheckpointInstallationTerminal(ctx, b, *original.Journal.Installation, inspection); err != nil {
		t.Fatal(err)
	}
	closed, err := m.RetireInstallationChildren(ctx, b)
	if err != nil || !closed.InstallationProducersClosed {
		t.Fatal(closed, err)
	}
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("owned process did not actually exit")
	}
	raw, err := os.ReadFile(marker)
	if err != nil || string(raw) != "terminated" {
		t.Fatal("original waiter not retired", string(raw), err)
	}
	journalAfter, _ := os.ReadFile(filepath.Join(dir, "journal.json"))
	if !bytes.Equal(journalBefore, journalAfter) {
		t.Fatal("original unknown command history rewritten")
	}
	inspection.MaterialClosed = true
	resolved, err := m.ResolveInstallation(ctx, b, *original.Journal.Installation, inspection)
	if err != nil || resolved.InstallationResolution == nil {
		t.Fatal(resolved, err)
	}
}
