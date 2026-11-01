package ios

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

func runnerDiagnosticFixture(t *testing.T) (*Provider, contracts.PreparationRecord) {
	t.Helper()
	p, r, prep, _ := prepFixture(t)
	var err error
	r, err = p.PlanPreparation(context.Background(), r, prep)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(providers.PreparationDir(p.Registry, r), 0700); err != nil {
		t.Fatal(err)
	}
	return p, r
}
func completedDiagnosticsRecord(t *testing.T, r contracts.PreparationRecord) contracts.PreparationRecord {
	t.Helper()
	for i := range r.Steps {
		var err error
		r, err = lifecycle.Begin(r, i, store.Now())
		if err != nil {
			t.Fatal(err)
		}
		r, err = lifecycle.Receipt(r, i, providers.FinishedResources(r, i, "actual fixture preparation", true), contracts.Device{}, nil, nil, store.Now())
		if err != nil {
			t.Fatal(err)
		}
	}
	return r
}
func retireDiagnosticProducers(r contracts.PreparationRecord) contracts.PreparationRecord {
	for i := range r.Resources {
		if r.Resources[i].Kind != "private_material" {
			r.Resources[i].Status = "closed"
			r.Resources[i].ProofRef = "actual fixture retirement"
		}
	}
	return r
}
func waitRunnerTerminal(t *testing.T, p *Provider, r contracts.PreparationRecord) {
	t.Helper()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	for {
		if _, err := os.Stat(diagnosticPath(p, r, "terminal.json")); err == nil {
			return
		}
		select {
		case <-deadline.C:
			t.Fatal("child never produced terminal receipt")
		case <-time.After(time.Millisecond):
		}
	}
}
func TestRunnerDiagnosticsRealProducerEvidenceAndPrivateRetirement(t *testing.T) {
	p, r := runnerDiagnosticFixture(t)
	tool := filepath.Join(t.TempDir(), "runner")
	script := "#!/bin/sh\nprintf 'original SDK issue request=exact-op\\n'; printf 'original stderr failure\\n' >&2; exit 65\n"
	if err := os.WriteFile(tool, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	p.xcodeTool = tool
	if err := p.startRunner(r, nil); err != nil {
		t.Fatal(err)
	}
	waitRunnerTerminal(t, p, r)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := p.Registry.Processes.StopAndWait(ctx, providers.ProcessKey(r)); err != nil {
		t.Fatal(err)
	}
	var terminal runnerTerminal
	if err := readRunnerReceipt(diagnosticPath(p, r, "terminal.json"), &terminal); err != nil {
		t.Fatal(err)
	}
	if terminal.ExitCode == nil || *terminal.ExitCode != 65 || string(terminal.Stdout.Tail) != "original SDK issue request=exact-op\n" || !terminal.ProducerClosed {
		t.Fatal(terminal)
	}
	r = completedDiagnosticsRecord(t, r)
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	defer ev.Close(context.Background())
	d := r.BaseDevice
	d.PreparationID = r.PreparationID
	unknown := contracts.NativeInput{InputID: "exact-op", DeviceID: r.DeviceID, Settlement: "interrupted", Operation: "act", ErrorCode: "NATIVE_EXECUTION_INTERRUPTED"}
	if err = db.Batch(context.Background(), []store.Doc{{Kind: "workspace", ID: r.WorkspaceID, Workspace: r.WorkspaceID, Value: contracts.Workspace{WorkspaceID: r.WorkspaceID, Evidence: map[string]any{}}}, {Kind: "preparation", ID: r.PreparationID, Workspace: r.WorkspaceID, Value: r}, {Kind: "device", ID: r.DeviceID, Value: d}, {Kind: "input", ID: unknown.InputID, Workspace: r.WorkspaceID, Value: unknown}}, "fixture", r.PreparationID, nil); err != nil {
		t.Fatal(err)
	}
	// These are private material, never diagnostic allowlist members.
	for _, name := range []string{"connection.json", "run.xctestrun", "signing.key"} {
		if err = os.WriteFile(filepath.Join(providers.PreparationDir(p.Registry, r), name), []byte("PRIVATE_BOOTSTRAP_OR_SIGNING_SECRET"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	a := authority.New(db, ev, []providers.Provider{p})
	closed, err := a.ClosePreparationResources(context.Background(), r.WorkspaceID, r.PreparationID)
	if err != nil || closed.State != "resources_closed" {
		t.Fatal(closed.State, err)
	}
	if _, err = os.Stat(providers.PreparationDir(p.Registry, r)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("private material still present", err)
	}
	refsRaw, _ := json.Marshal(closed.Resources[0].Metadata["diagnosticEvidence"])
	var refs []providers.PreparationDiagnosticReference
	if err = json.Unmarshal(refsRaw, &refs); err != nil || len(refs) != 1 {
		t.Fatal(string(refsRaw), err)
	}
	raw, item, release, err := ev.ReadOwned(context.Background(), refs[0].EvidenceID, r.WorkspaceID)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if bytes.Contains(raw, []byte("PRIVATE_BOOTSTRAP_OR_SIGNING_SECRET")) || item.Hash != refs[0].SHA256 {
		t.Fatal("private material exposed or original hash lost")
	}
	var diagnostic runnerDiagnostic
	if err = json.Unmarshal(raw, &diagnostic); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(diagnostic.Terminal, &terminal) || diagnostic.Summary.Reason != "IOS_XCRESULT_MISSING" || diagnostic.Gap != "" {
		t.Fatal(diagnostic)
	}
	var actual contracts.NativeInput
	if _, err = db.Get(context.Background(), "input", unknown.InputID, &actual); err != nil || !reflect.DeepEqual(actual, unknown) {
		t.Fatal("log evidence fabricated action settlement", actual, err)
	}
	// A later owner cannot receive the old source, even with the same device.
	next := r
	next.PreparationID = "next-prepare"
	next.Resources = nil
	providers.AddStep(&next, "material", "private_material")
	inspected, err := p.InspectPreparationDiagnostics(context.Background(), next, next.Resources[0])
	if err != nil {
		t.Fatal(err)
	}
	var nextDiagnostic runnerDiagnostic
	if err = json.Unmarshal(inspected.Items[0].Bytes, &nextDiagnostic); err != nil {
		t.Fatal(err)
	}
	if nextDiagnostic.Owner.PreparationID != next.PreparationID || nextDiagnostic.Terminal != nil || nextDiagnostic.Gap != "IOS_RUNNER_DIAGNOSTIC_SOURCE_MISSING" {
		t.Fatal("old output leaked to new owner", nextDiagnostic)
	}
}
func TestRunnerTailKeepsActualTailAndFullStreamHash(t *testing.T) {
	b := newRunnerTail()
	first := bytes.Repeat([]byte("a"), runnerTailBytes+27)
	last := []byte("actual crash tail\x00\xff")
	_, _ = b.Write(first)
	_, _ = b.Write(last)
	output := b.snapshot()
	all := append(first, last...)
	sum := sha256.Sum256(all)
	if output.TotalBytes != int64(len(all)) || !output.Truncated || output.SHA256 != hex.EncodeToString(sum[:]) || !bytes.Equal(output.Tail, all[len(all)-runnerTailBytes:]) {
		t.Fatal(output.TotalBytes, len(output.Tail), output.SHA256)
	}
}
func TestRunnerDiagnosticsRefuseUnretiredProducerAndIncompleteTerminal(t *testing.T) {
	p, r := runnerDiagnosticFixture(t)
	if _, err := p.InspectPreparationDiagnostics(context.Background(), r, r.Resources[0]); err == nil {
		t.Fatal("active producer accepted")
	}
	r = retireDiagnosticProducers(r)
	dir := filepath.Dir(diagnosticPath(p, r, "intent.json"))
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := writeRunnerReceipt(filepath.Join(dir, "intent.json"), diagnosticOwner(r)); err != nil {
		t.Fatal(err)
	}
	if _, err := p.InspectPreparationDiagnostics(context.Background(), r, r.Resources[0]); err == nil || !strings.Contains(err.Error(), "TERMINAL_UNAVAILABLE") {
		t.Fatal("missing terminal accepted", err)
	}
	if _, err := p.ClosePreparationResource(context.Background(), r, r.Resources[0]); err == nil {
		t.Fatal("private deleted without Evidence checkpoint")
	}
	if _, err := os.Stat(providers.PreparationDir(p.Registry, r)); err != nil {
		t.Fatal(err)
	}
	other := diagnosticOwner(r)
	other.PreparationID = "other-owner"
	if err := writeRunnerReceipt(filepath.Join(dir, "intent.json"), other); err != nil {
		t.Fatal(err)
	}
	if _, err := p.InspectPreparationDiagnostics(context.Background(), r, r.Resources[0]); err == nil || !strings.Contains(err.Error(), "OWNER_MISMATCH") {
		t.Fatal(err)
	}
}
func TestRunnerDiagnosticsSummaryUsesExactBoundedToolOutput(t *testing.T) {
	for _, mode := range []string{"available", "failed", "invalid", "overlimit"} {
		t.Run(mode, func(t *testing.T) {
			p, r := runnerDiagnosticFixture(t)
			r = retireDiagnosticProducers(r)
			result := filepath.Join(providers.PreparationDir(p.Registry, r), "result.xcresult")
			if err := os.Mkdir(result, 0700); err != nil {
				t.Fatal(err)
			}
			tool := filepath.Join(t.TempDir(), "xcresulttool")
			output := []byte("{\"title\":\"actual XCTest failure\"}\n")
			command := "printf '%s\\n' '{\"title\":\"actual XCTest failure\"}'"
			switch mode {
			case "failed":
				command = "printf 'actual xcresult reader error' >&2; exit 64"
			case "invalid":
				command = "printf 'not JSON'"
			case "overlimit":
				command = "head -c 70000 /dev/zero"
			}
			script := "#!/bin/sh\n[ \"$1 $2 $3 $4 $5\" = 'xcresulttool get test-results summary --path' ] && [ \"$6\" = '" + result + "' ] || exit 99\n" + command + "\n"
			if err := os.WriteFile(tool, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			p.Tool = tool
			inspection, err := p.InspectPreparationDiagnostics(context.Background(), r, r.Resources[0])
			if err != nil {
				t.Fatal(err)
			}
			var diagnostic runnerDiagnostic
			if err = json.Unmarshal(inspection.Items[0].Bytes, &diagnostic); err != nil {
				t.Fatal(err)
			}
			summary := diagnostic.Summary
			if mode == "available" {
				if summary.State != "available" || !bytes.Equal(summary.Body, output) || !summary.OutputComplete {
					t.Fatal(summary)
				}
			} else if summary.State != "unavailable" || summary.Reason == "" {
				t.Fatal(summary)
			}
			if mode == "failed" && (string(summary.Stderr) != "actual xcresult reader error" || summary.ExitCode == nil || *summary.ExitCode != 64) {
				t.Fatal(summary)
			}
			if mode == "overlimit" && (len(summary.Stdout) != runnerSummaryLimit || summary.OutputComplete) {
				t.Fatal("summary limit fabricated completeness", len(summary.Stdout), summary.OutputComplete)
			}
		})
	}
}

func TestRunnerDiagnosticsTerminalSyncFailureBlocksLauncherRetirement(t *testing.T) {
	p, r := runnerDiagnosticFixture(t)
	release := filepath.Join(t.TempDir(), "release")
	tool := filepath.Join(t.TempDir(), "runner")
	script := "#!/bin/sh\nwhile [ ! -f '" + release + "' ]; do sleep 0.01; done\nprintf 'actual terminal failure tail' >&2\nexit 65\n"
	if err := os.WriteFile(tool, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	p.xcodeTool = tool
	if err := p.startRunner(r, nil); err != nil {
		t.Fatal(err)
	}
	// A directory at the exact publication path forces Rename to fail, without
	// mutating the original intent or pretending the diagnostic became durable.
	if err := os.Mkdir(diagnosticPath(p, r, "terminal.json"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(release, []byte("finish"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	// StopAndWait includes the source callback and must retain its actual error.
	err := p.Registry.Processes.StopAndWait(ctx, providers.ProcessKey(r))
	if err == nil {
		t.Fatal("failed receipt publication became launcher closure")
	}
	again := p.Registry.Processes.StopAndWait(ctx, providers.ProcessKey(r))
	if again == nil || again.Error() != err.Error() {
		t.Fatal("closed producer lost original sync error", err, again)
	}
	if _, statErr := os.Stat(providers.PreparationDir(p.Registry, r)); statErr != nil {
		t.Fatal("private material deleted", statErr)
	}
}
