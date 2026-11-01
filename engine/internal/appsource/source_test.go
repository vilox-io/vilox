package appsource

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

func TestAppSourceProcess(t *testing.T) {
	for n, arg := range os.Args {
		if arg == "--coordinate-app-source" {
			root := os.Args[n+1]
			var spec Spec
			if readJSON(root, "spec.json", &spec) != nil {
				os.Exit(31)
			}
			exe, _ := os.Executable()
			manager := New(filepath.Join(root, "sources"), exe, "-test.run=TestAppSourceProcess", "--")
			binding, err := manager.Prepare(context.Background(), spec)
			if err != nil {
				os.Exit(32)
			}
			if manager.Dispatch(context.Background(), binding) != nil {
				os.Exit(33)
			}
			if writeJSON(root, "binding.json", binding) != nil {
				os.Exit(34)
			}
			select {}
		}
	}
	index := -1
	for n, arg := range os.Args {
		if arg == "--internal-app-source" {
			index = n
			break
		}
	}
	if index < 0 {
		return
	}
	dir := os.Args[index+1]
	err := Run(dir, 3, func(ctx context.Context, s Spec, c providers.AppCommands) (string, error) {
		if strings.HasPrefix(s.Request.Module, "installation-") {
			recorder := c.(providers.AppInstallationRecorder)
			owner := recorder.InstallationOwner()
			checkpoint := providers.AppInstallationCheckpoint{Kind: "harmony-install-source", SourceID: owner.SourceID, OperationID: owner.OperationID, RequestHash: owner.RequestHash, Deadline: owner.Deadline, Binding: []byte(`{"original":"source"}`)}
			if s.Request.Module == "installation-terminal" || s.Request.Module == "installation-not-dispatched" {
				checkpoint.Outcome = "settled_error"
				checkpoint.Proof = "original-bms-refusal"
				checkpoint.ErrorCode = "HARMONY_INSTALL_FAILED"
				checkpoint.ProducerClosed = true
				checkpoint.MaterialClosed = true
				checkpoint.Evidence = map[string][]byte{"job": []byte("job"), "ready": []byte("ready"), "done": []byte("done")}
				checkpoint.TerminalReceipt = checkpoint.Evidence["done"]
				if s.Request.Module == "installation-not-dispatched" {
					checkpoint.Evidence["phase0.not-dispatched"] = []byte("original platform no-dispatch receipt")
				}
			}
			if err := recorder.CheckpointInstallation(checkpoint); err != nil {
				return "", err
			}
			return "", providers.RejectApp(errors.New("PREPARE_EFFECT_ALREADY_EXISTS"))
		}
		if s.Request.Module == "reject" {
			return "", providers.RejectApp(errors.New("EXPLICIT_PREFLIGHT_REJECTION"))
		}
		if s.Request.Module == "late-failure" {
			if _, err := c.Run(ctx, providers.Command{Tool: "/bin/sh", Args: []string{"-c", "printf 'platform terminal refusal\\n'"}}); err != nil {
				return "", err
			}
			return "", errors.New("ORIGINAL_RECEIPT_UNCONFIRMED")
		}
		if strings.HasPrefix(s.Request.Module, "terminal-stream-") {
			script := "printf 'terminal refusal'"
			if s.Request.Module == "terminal-stream-stderr" {
				script += "; printf 'conflicting diagnostic' >&2"
			}
			raw, err := c.Run(ctx, providers.Command{Tool: "/bin/sh", Args: []string{"-c", script}})
			if err != nil {
				return "", err
			}
			if s.Request.Module == "terminal-stream-mismatch" {
				raw = []byte("different result")
			}
			return "", &providers.AppTerminalError{Code: "PLATFORM_REFUSED", Proof: "interpreted-command-output", Stdout: raw}
		}
		kind, transaction := "target", map[string]string{"appId": s.Request.AppID}
		if s.Request.Module == "installer-unknown" {
			kind, transaction = "android-package-installer", map[string]string{"sessionId": "73", "hardware": s.Device.PlatformIdentityRef, "boot": "fixture-boot", "transportId": "42", "userId": "0"}
		}
		if err := c.Transaction(kind, transaction); err != nil {
			return "", err
		}
		script := `printf '%s\n' mutation >> "$1/count"; printf started > "$1/started"; if [ "$2" = block ]; then read value < "$1/release"; fi; if [ "$2" = failure ] || [ "$2" = installer-unknown ]; then printf 'transport lost\n' >&2; exit 7; fi; printf 'complete\n'`
		raw, err := c.Run(ctx, providers.Command{Tool: "/bin/sh", Args: []string{"-c", script, "app-source-fixture", s.Request.URL, s.Request.Module}})
		if err != nil {
			return "", err
		}
		if string(raw) != "complete\n" {
			return "", errors.New("UNCONFIRMED_TOOL_OUTPUT")
		}
		return "original-complete-tool-receipt", nil
	})
	if err != nil {
		os.Exit(19)
	}
	os.Exit(0)
}

func TestCloseRespectsCanceledContextAndContendedGate(t *testing.T) {
	m, s, _ := sourceFixture(t, "")
	b, err := m.Prepare(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	dir, _ := m.directory(s)
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = m.Close(canceled, b, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	gate, err := os.OpenFile(filepath.Join(dir, "gate.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer gate.Close()
	if err = syscall.Flock(int(gate.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer stop()
	if _, err = m.Close(ctx, b, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("closure ignored its one fixed deadline", err)
	}
	_ = syscall.Flock(int(gate.Fd()), syscall.LOCK_UN)
	current, err := m.Inspect(context.Background(), b)
	if err != nil || current.Gate != "prepared" {
		t.Fatal("failed closure changed dispatch gate", current, err)
	}
	if _, err = m.Close(context.Background(), b, nil); err != nil {
		t.Fatal(err)
	}
}

func TestOriginalAbsoluteDeadlineDoesNotRenewOnInspectOrRedispatch(t *testing.T) {
	m, s, target := sourceFixture(t, "block")
	s.Deadline = time.Now().Add(700 * time.Millisecond).UTC().Format(time.RFC3339Nano)
	b, err := m.Prepare(context.Background(), s)
	if err != nil || m.Dispatch(context.Background(), b) != nil {
		t.Fatal(err)
	}
	final := awaitSource(t, m, b, func(s Snapshot) bool { return s.Closed && s.Journal.Result != nil })
	if final.Journal.Binding.Spec.Deadline != s.Deadline || final.Journal.Result.Outcome != "unknown" || final.Journal.Result.Proof != "" {
		t.Fatal("deadline became terminal success or renewed", final)
	}
	// A repeat dispatch may only inspect the already-consumed gate. It cannot
	// create a new source or a new command budget for this source identity.
	_ = m.Dispatch(context.Background(), b)
	again, err := m.Inspect(context.Background(), b)
	if err != nil || again.Journal.Binding.Spec.Deadline != s.Deadline || len(again.Journal.Commands) != 1 {
		t.Fatal(again, err)
	}
	raw, _ := os.ReadFile(filepath.Join(target, "count"))
	if string(raw) != "mutation\n" {
		t.Fatal("expired source replayed input", string(raw))
	}
}

func TestRetirementBindsExactTransactionAndNeverChangesUnknownResult(t *testing.T) {
	m, s, target := sourceFixture(t, "installer-unknown")
	b, err := m.Prepare(context.Background(), s)
	if err != nil || m.Dispatch(context.Background(), b) != nil {
		t.Fatal(err)
	}
	snapshot := awaitSource(t, m, b, func(s Snapshot) bool { return s.Closed && s.Journal.Result != nil })
	transaction := snapshot.Journal.Transactions["android-package-installer"]
	for _, bad := range []Retirement{
		{SourceID: "other", Kind: "android-package-installer", Transaction: transaction, Proof: "package-installer-final:73:-115"},
		{SourceID: s.SourceID, Kind: "android-package-installer", Transaction: map[string]string{"sessionId": "74"}, Proof: "package-installer-final:74:-115"},
		{SourceID: s.SourceID, Kind: "android-package-installer", Transaction: transaction, Proof: "Success"},
		{SourceID: s.SourceID, Kind: "android-package-installer", Transaction: transaction, Proof: "package-installer-final:73:0"},
	} {
		if _, err = m.Close(context.Background(), b, &bad); err == nil {
			t.Fatal("unbound or nonfinal retirement accepted", bad)
		}
	}
	retirement := Retirement{SourceID: s.SourceID, Kind: "android-package-installer", Transaction: transaction, Proof: "package-installer-final:73:-115"}
	closed, err := m.Close(context.Background(), b, &retirement)
	if err != nil || closed.Retirement == nil || closed.Journal.Result.Outcome != "unknown" || closed.Journal.Result.Proof != "" {
		t.Fatal("retirement rewrote uncertain action", closed, err)
	}
	raw, _ := os.ReadFile(filepath.Join(target, "count"))
	if string(raw) != "mutation\n" {
		t.Fatal("retirement replayed mutation", string(raw))
	}
	dir, _ := m.directory(s)
	retirement.At, retirement.Proof = now(), "Success"
	if err = writeJSON(dir, "retirement.json", retirement); err != nil {
		t.Fatal(err)
	}
	if _, err = m.Inspect(context.Background(), b); err == nil {
		t.Fatal("corrupt retirement proof accepted")
	}
}

func TestEngineProcessCrashKeepsOriginalSourceAndReceipt(t *testing.T) {
	m, s, target := sourceFixture(t, "block")
	root := t.TempDir()
	if err := writeJSON(root, "spec.json", s); err != nil {
		t.Fatal(err)
	}
	exe, _ := os.Executable()
	engine := exec.Command(exe, "-test.run=TestAppSourceProcess", "--", "--coordinate-app-source", root)
	if err := engine.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Process.Kill(); _ = engine.Wait() })
	var b Binding
	deadline := time.Now().Add(5 * time.Second)
	for readJSON(root, "binding.json", &b) != nil {
		if time.Now().After(deadline) {
			t.Fatal("coordinator did not dispatch")
		}
		time.Sleep(10 * time.Millisecond)
	}
	m.Root = filepath.Join(root, "sources")
	awaitSource(t, m, b, func(s Snapshot) bool { return len(s.Journal.Commands) == 1 && s.Journal.Commands[0].Process != nil })
	if err := engine.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = engine.Wait()
	current, err := m.Inspect(context.Background(), b)
	if err != nil || !current.Alive {
		t.Fatal("Engine crash killed source", current, err)
	}
	releaseSource(t, target)
	final := awaitSource(t, m, b, func(s Snapshot) bool { return s.Closed && s.Journal.Result != nil })
	if final.Journal.Result.Outcome != "settled_ok" {
		t.Fatal(final)
	}
	raw, _ := os.ReadFile(filepath.Join(target, "count"))
	if string(raw) != "mutation\n" {
		t.Fatal("Engine restart re-executed action", string(raw))
	}
	if _, err = m.Prepare(context.Background(), s); err == nil {
		t.Fatal("new Engine recreated original source")
	}
}

func sourceFixture(t *testing.T, mode string) (*Manager, Spec, string) {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("production kernel process identity is macOS libproc")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	target := t.TempDir()
	if err = syscall.Mkfifo(filepath.Join(target, "release"), 0600); err != nil {
		t.Fatal(err)
	}
	s := Spec{SourceID: "app_source_0123456789abcdef0123456789abcdef", OperationID: "operation", PrincipalID: "principal", HoldID: "hold", RequestHash: "request", Deadline: time.Now().Add(15 * time.Second).UTC().Format(time.RFC3339Nano), Device: contracts.Device{DeviceID: "device", Platform: "android", PlatformIdentityRef: "android:fixture", Epoch: "epoch", Kind: "physical"}, Request: providers.AppRequest{Action: "launch", AppID: "example.app", URL: target, Module: mode}}
	return New(root, exe, "-test.run=TestAppSourceProcess", "--"), s, target
}

func awaitSource(t *testing.T, m *Manager, b Binding, predicate func(Snapshot) bool) Snapshot {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		s, err := m.Inspect(ctx, b)
		if err != nil {
			t.Fatal(err)
		}
		if predicate(s) {
			return s
		}
		select {
		case <-ctx.Done():
			t.Fatal("source state did not reach boundary", s)
		case <-time.After(10 * time.Millisecond):
		}
	}
}
func releaseSource(t *testing.T, target string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(target, "release"), []byte("continue\n"), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestPreparedSourceCannotDispatchAfterClosedGate(t *testing.T) {
	m, s, target := sourceFixture(t, "")
	b, err := m.Prepare(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	closed, err := m.Close(context.Background(), b, nil)
	if err != nil || !closed.Closed || closed.Gate != "closed" {
		t.Fatal(closed, err)
	}
	if err = m.Dispatch(context.Background(), b); err == nil {
		t.Fatal("closed permit executed")
	}
	if _, err = os.Stat(filepath.Join(target, "count")); !os.IsNotExist(err) {
		t.Fatal("ready source mutated")
	}
	if _, err = m.Prepare(context.Background(), s); err == nil {
		t.Fatal("source restarted")
	}
}

func TestOriginalSourceOutlivesCanceledCallerAndRunsOnce(t *testing.T) {
	m, s, target := sourceFixture(t, "block")
	b, err := m.Prepare(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	if err = m.Dispatch(ctx, b); err != nil {
		t.Fatal(err)
	}
	awaitSource(t, m, b, func(s Snapshot) bool { return len(s.Journal.Commands) == 1 && s.Journal.Commands[0].Process != nil })
	cancel()
	if err = m.Dispatch(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	current, err := m.Inspect(context.Background(), b)
	if err != nil || !current.Alive {
		t.Fatal("caller canceled original source", current, err)
	}
	releaseSource(t, target)
	final := awaitSource(t, m, b, func(s Snapshot) bool { return s.Closed && s.Journal.Result != nil })
	if final.Journal.Result.Outcome != "settled_ok" || !commandsClosed(final.Journal.Commands) {
		t.Fatal(final)
	}
	raw, _ := os.ReadFile(filepath.Join(target, "count"))
	if string(raw) != "mutation\n" {
		t.Fatal("mutation replayed", string(raw))
	}
	if _, err = m.Close(context.Background(), b, nil); err != nil {
		t.Fatal(err)
	}
}

func TestSourceCrashAfterDispatchDoesNotManufactureTerminalResult(t *testing.T) {
	m, s, target := sourceFixture(t, "block")
	b, err := m.Prepare(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.Dispatch(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	active := awaitSource(t, m, b, func(s Snapshot) bool { return len(s.Journal.Commands) == 1 && s.Journal.Commands[0].Process != nil })
	if err = syscall.Kill(b.Identity.Process.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	dead := awaitSource(t, m, b, func(s Snapshot) bool { return s.Closed })
	if dead.Journal.Result != nil {
		t.Fatal("source crash invented result", dead)
	}
	if _, err = m.Close(context.Background(), b, nil); err == nil {
		t.Fatal("host disappearance released unconfirmed tool")
	}
	releaseSource(t, target)
	// The helper's exact child group is test-owned. It was not replayed or
	// adopted as an App result; cleanup only avoids leaving fixture processes.
	child := active.Journal.Commands[0].Process
	if actual, exists, _ := providers.ReadRuntimeProcess(child.PID); exists && actual == *child {
		_ = syscall.Kill(-child.PID, syscall.SIGTERM)
	}
	raw, _ := os.ReadFile(filepath.Join(target, "count"))
	if string(raw) != "mutation\n" {
		t.Fatal(string(raw))
	}
}

func TestSourceRejectsWrongBindingAndCorruptOrIncompleteRecords(t *testing.T) {
	m, s, _ := sourceFixture(t, "reject")
	b, err := m.Prepare(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	wrong := b
	wrong.Spec.Request.AppID = "other.app"
	if _, err = m.Inspect(context.Background(), wrong); err == nil {
		t.Fatal("different target adopted")
	}
	wrong = b
	wrong.Identity.Process.Seconds++
	if _, err = m.Inspect(context.Background(), wrong); err == nil {
		t.Fatal("PID birth mismatch adopted")
	}
	if err = m.Dispatch(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	final := awaitSource(t, m, b, func(s Snapshot) bool { return s.Closed && s.Journal.Result != nil })
	if final.Journal.Result.Outcome != "rejected_before_effect" || len(final.Journal.Commands) != 0 {
		t.Fatal(final)
	}
	dir, _ := m.directory(s)
	for _, raw := range []string{"{", `{}`, strings.Replace(func() string { x, _ := json.Marshal(final.Journal); return string(x) }(), `"commands":[]`, `"commands":null`, 1)} {
		if err = os.WriteFile(filepath.Join(dir, "journal.json"), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err = m.Inspect(context.Background(), b); err == nil {
			t.Fatal("incomplete journal accepted", raw)
		}
	}
}

func TestNonzeroHostExitIsUnknownAndRetainsOriginalOutputs(t *testing.T) {
	m, s, _ := sourceFixture(t, "failure")
	b, err := m.Prepare(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.Dispatch(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	final := awaitSource(t, m, b, func(s Snapshot) bool { return s.Closed && s.Journal.Result != nil })
	if final.Journal.Result.Outcome != "unknown" || len(final.Journal.Commands) != 1 || string(final.Journal.Commands[0].Stderr) != "transport lost\n" || final.Journal.Commands[0].ExitCode != 7 {
		t.Fatal(final)
	}
	if _, err = m.Close(context.Background(), b, nil); err == nil {
		t.Fatal("unknown remote operation retired from host exit")
	}
}
