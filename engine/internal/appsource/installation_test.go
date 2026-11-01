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

func TestRetiredProducerClosureDoesNotFabricateOriginalCompletion(t *testing.T) {
	cp := providers.AppInstallationCheckpoint{Outcome: "retired_before_effect", Proof: "closed-retirement-gate-and-ended-producer", ProducerClosed: true, MaterialClosed: true,
		Evidence: map[string][]byte{"job": []byte("job"), "ready": []byte("ready"), "producer.closed": []byte("absent\n")}}
	result, ok := installationResult(&cp)
	if !ok || result.Outcome != "rejected_before_effect" || cp.Evidence["done"] != nil {
		t.Fatal("independent source closure required a fabricated original done", result, ok)
	}
	for _, outcome := range []string{"settled_ok", "settled_error", "unknown"} {
		other := cp
		other.Outcome = outcome
		if _, ok := installationResult(&other); ok {
			t.Fatal("producer absence was accepted as an original command result", outcome)
		}
	}
	cp.ProducerClosed = false
	if _, ok := installationResult(&cp); ok {
		t.Fatal("live producer was closed")
	}
}

func TestRetiredPartialInstallationNeedsGateEvidenceWithoutInventingWorkerRecords(t *testing.T) {
	cp := providers.AppInstallationCheckpoint{Outcome: "retired_before_effect", Proof: "exact-partial-retirement-gate", ProducerClosed: true, MaterialClosed: true,
		Evidence: map[string][]byte{"claim/retired": []byte("retired gate"), "producer.closed": []byte("gate closed before prepared")}}
	result, ok := installationResult(&cp)
	if !ok || result.Outcome != "rejected_before_effect" || cp.Evidence["job"] != nil || cp.Evidence["ready"] != nil || cp.Evidence["done"] != nil {
		t.Fatal("partial retirement required fabricated worker records", result, ok)
	}
	for _, name := range []string{"claim/retired", "producer.closed"} {
		raw := cp.Evidence[name]
		delete(cp.Evidence, name)
		if _, ok := installationResult(&cp); ok {
			t.Fatal("incomplete gate evidence accepted", name)
		}
		cp.Evidence[name] = raw
	}
	for _, outcome := range []string{"settled_ok", "settled_error", "unknown"} {
		cp.Outcome = outcome
		if _, ok := installationResult(&cp); ok {
			t.Fatal("partial gate became an installation verdict", outcome)
		}
	}
}

func TestPreparedRetirementNeedsClosedGateWithoutInventingReady(t *testing.T) {
	cp := providers.AppInstallationCheckpoint{Outcome: "retired_before_effect", Proof: "gate-closed-before-ready", ProducerClosed: true,
		Evidence: map[string][]byte{"job": []byte("job"), "prepared": []byte("prepared"), "claim/owner": []byte("owner"), "claim/decision": []byte("retire"), "producer.closed": []byte("worker never appeared")}}
	if _, ok := installationResult(&cp); ok {
		t.Fatal("installation resolved before material cleanup")
	}
	cp.MaterialClosed = true
	result, ok := installationResult(&cp)
	if !ok || result.Outcome != "rejected_before_effect" || cp.Evidence["ready"] != nil || cp.Evidence["done"] != nil {
		t.Fatal(result, ok)
	}
	for name, raw := range cp.Evidence {
		delete(cp.Evidence, name)
		if _, ok := installationResult(&cp); ok {
			t.Fatal("incomplete before-ready closure accepted", name)
		}
		cp.Evidence[name] = raw
	}
	cp.Outcome = "settled_ok"
	if _, ok := installationResult(&cp); ok {
		t.Fatal("retirement became a successful installation")
	}
}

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
	inspection.TerminalReceipt = inspection.Evidence["done"]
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

func TestInstallationHostReceiptResolutionPreservesUnknownJournal(t *testing.T) {
	m, spec, _ := sourceFixture(t, "installation-partial")
	spec.Device.Platform, spec.Request.Action = "harmony", "install"
	ctx := context.Background()
	b, err := m.Prepare(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.Dispatch(ctx, b); err != nil {
		t.Fatal(err)
	}
	s := awaitSource(t, m, b, func(s Snapshot) bool { return s.Closed && s.Journal.Result != nil })
	original := *s.Journal.Installation
	inspection := original
	inspection.Outcome, inspection.Proof = "settled_ok", "bound-host-command-and-retired-original-producer"
	inspection.ProducerClosed, inspection.MaterialClosed = true, true
	inspection.TerminalReceipt = []byte(`{"original":"command frame","exitCode":0}`)
	inspection.Evidence = map[string][]byte{
		"job": []byte("job"), "ready": []byte("ready"), "claim/owner": []byte("original owner"),
		"claim/decision": []byte("original dispatch"), "phase0.intent": []byte("original intent"),
		"host.phase0.command": []byte("bound command hashes"), "host.phase0.stdout": []byte("official completion"),
		"host.phase0.stderr": {}, "host.phase0.reservation": []byte("single dispatch reservation"),
		"producer.closed": []byte("original producer birth retired"),
	}
	dir, _ := m.directory(spec)
	before, err := os.ReadFile(filepath.Join(dir, "journal.json"))
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := m.ResolveInstallation(ctx, b, original, inspection)
	if err != nil || resolved.InstallationResolution == nil || resolved.InstallationResolution.Result.Outcome != "settled_ok" {
		t.Fatal("verified host completion did not resolve its original source", resolved, err)
	}
	restarted := New(m.Root, m.Executable, m.Args...)
	resolved, err = restarted.Inspect(ctx, b)
	if err != nil || resolved.Journal.Result.Outcome != "unknown" || resolved.InstallationResolution == nil || resolved.InstallationResolution.Inspection.Evidence["done"] != nil {
		t.Fatal("restart rewrote the unknown journal or required device publication", resolved, err)
	}
	after, err := os.ReadFile(filepath.Join(dir, "journal.json"))
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("original journal changed", err)
	}
	if err = restarted.Dispatch(ctx, b); err == nil {
		t.Fatal("resolved original installation was replayed")
	}
	inspection.SourceID = "another-source"
	if _, err = restarted.ResolveInstallation(ctx, b, original, inspection); err == nil {
		t.Fatal("host receipt was accepted for another source")
	}
}

func TestInstallationNoDispatchCheckpointPreservesPlatformReceipt(t *testing.T) {
	m, spec, _ := sourceFixture(t, "installation-not-dispatched")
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
	if s.Journal.Result.Outcome != "settled_error" || s.Journal.Installation == nil || string(s.Journal.Installation.Evidence["phase0.not-dispatched"]) != "original platform no-dispatch receipt" {
		t.Fatal("producer no-dispatch evidence was rejected or lost", s)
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
	inspection.TerminalReceipt = inspection.Evidence["done"]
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
