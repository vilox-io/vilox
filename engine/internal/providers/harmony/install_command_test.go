package harmony

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"dev.vilox/engine/internal/providers"
)

func TestOfficialInstallCommandPreservesOriginalCaptureAndNeverReplaysReservation(t *testing.T) {
	for _, mode := range []string{"success", "stderr", "interrupted", "identity_lost"} {
		t.Run(mode, func(t *testing.T) {
			b, _ := sourceFixture(t, "install")
			b.Plan.Deadline = time.Now().Add(time.Minute).UTC().Format(time.RFC3339Nano)
			artifact := filepath.Join(t.TempDir(), "mobile.hap")
			if err := os.WriteFile(artifact, []byte("frozen HAP"), 0600); err != nil {
				t.Fatal(err)
			}
			b.Plan.Artifact = artifact
			b.Plan.ArtifactHash = sourceHash([]byte("frozen HAP"))
			b.Plan.ArtifactSize = "10"
			b.Root = sourceRoot(b.Plan)
			intent := strings.Repeat("d", 64)
			reservation := "command-v1\n" + sourceNonce(b) + "\n" + intent + "\n"
			marker := "\n__VILOX_INSTALL_SOURCE_EXIT__0\n"
			tool := fakeTool(t, "case \"$3\" in shell) case \"$4\" in *command-ready*) printf %s "+word(reservation+marker)+";; *\"'bm' 'get' '--udid'\"*) printf '%s\\n' "+word(strings.TrimPrefix(b.Plan.Device.PlatformIdentityRef, "harmony:"))+";; *) exit 81;; esac;; *) exit 82;; esac\n")
			if mode == "identity_lost" {
				counter := filepath.Join(t.TempDir(), "identity-reads")
				tool = fakeTool(t, "case \"$3\" in shell) case \"$4\" in *command-ready*) printf %s "+word(reservation+marker)+";; *\"'bm' 'get' '--udid'\"*) if [ -e "+word(counter)+" ]; then exit 83; fi; touch "+word(counter)+"; printf '%s\\n' "+word(strings.TrimPrefix(b.Plan.Device.PlatformIdentityRef, "harmony:"))+";; *) exit 81;; esac;; *) exit 82;; esac\n")
			}
			p := New(tool, nil)
			stdout := []byte("[Info]App install path:" + artifact + " msg:install bundle successfully. \nAppMod finish\n")
			stderr := []byte{}
			if mode == "stderr" {
				stderr = []byte("original diagnostic\n")
			}
			reserved, installs := false, 0
			transferred := map[string][]byte{}
			run := func(_ context.Context, c providers.Command) ([]byte, error) {
				if len(c.Args) >= 4 && c.Args[2] == "shell" {
					if strings.Contains(c.Args[3], "reserve-command") {
						if reserved {
							return nil, errors.New("already reserved")
						}
						reserved = true
						return []byte(reservation + marker), nil
					}
					if strings.Contains(c.Args[3], "skip-command") {
						return nil, errors.New("already reserved")
					}
					if strings.Contains(c.Args[3], "complete-command") {
						return []byte(marker), nil
					}
				}
				if reflect.DeepEqual(c.Args, []string{"-t", b.Plan.Device.DebugTarget, "install", "-r", artifact}) {
					if !reserved || !c.RequireEmptyStderr {
						t.Fatal("command bypassed durable reservation or lost stderr")
					}
					installs++
					if mode == "interrupted" {
						return nil, &providers.CommandError{ExitCode: -1, ContextErr: context.DeadlineExceeded, Stdout: stdout, OutputComplete: false}
					}
					if len(stderr) > 0 {
						return nil, &providers.CommandError{ExitCode: 0, Stdout: stdout, Stderr: stderr, OutputComplete: true}
					}
					return stdout, nil
				}
				if len(c.Args) == 6 && c.Args[2] == "file" && c.Args[3] == "send" {
					raw, err := os.ReadFile(c.Args[4])
					if err != nil {
						return nil, err
					}
					transferred[filepath.Base(c.Args[5])] = raw
					return nil, nil
				}
				t.Fatal("unexpected command", c.Args)
				return nil, errors.New("unexpected")
			}
			err := p.executeInstallationCommand(context.Background(), b, 0, "install", run)
			if mode == "interrupted" || mode == "identity_lost" {
				if err == nil || len(transferred) != 0 {
					t.Fatal("interrupted command published completion", err, transferred)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if string(transferred["phase0.stdout.tmp"]) != string(stdout) || string(transferred["phase0.stderr.tmp"]) != string(stderr) {
					t.Fatal("original command capture changed", transferred)
				}
				fields, ok := linesRecord(transferred["phase0.capture.tmp"], 6)
				if !ok || fields[2] != intent || fields[3] != strconv.Itoa(0) || fields[4] != sourceHash(stdout) || fields[5] != sourceHash(stderr) {
					t.Fatal("capture not bound to original phase", fields)
				}
				outcome, _ := installationCommandOutcome(b.Plan, "install", 0, stdout, stderr)
				if mode == "success" && outcome != "settled_ok" || mode == "stderr" && outcome != "unknown" {
					t.Fatal("bad result classified", mode, outcome)
				}
			}
			for name, want := range map[string][]byte{"stdout": stdout, "stderr": stderr} {
				got, readErr := os.ReadFile(filepath.Join(installationCaptureDirectory(b, 0), name))
				if readErr != nil || string(got) != string(want) {
					t.Fatal("lost durable original capture", name, readErr)
				}
			}
			if raw, readErr := os.ReadFile(filepath.Join(installationCaptureDirectory(b, 0), "command.json")); readErr != nil || !strings.Contains(string(raw), intent) {
				t.Fatal("lost intent metadata", readErr)
			}
			if err = p.executeInstallationCommand(context.Background(), b, 0, "install", run); err == nil || installs != 1 {
				t.Fatal("reserved installation was replayed", installs, err)
			}
		})
	}
}

func TestOfficialInstallOutcomeRequiresCompleteExactHDCFrame(t *testing.T) {
	plan := installSourcePlan{Artifact: "/frozen/mobile.hap", AppID: "dev.vilox.mobile"}
	frame := "[Info]App install path:" + plan.Artifact + " msg:install bundle successfully. \nAppMod finish\n"
	for _, input := range []struct {
		name, kind, text string
		stderr           []byte
		want             string
	}{
		{"complete", "install", frame, nil, "settled_ok"},
		{"plain_bms", "install", "install bundle successfully.\n", nil, "unknown"},
		{"bare_msg", "install", "msg:install bundle successfully.\nAppMod finish\n", nil, "unknown"},
		{"missing_finish", "install", strings.TrimSuffix(frame, "AppMod finish\n"), nil, "unknown"},
		{"wrong_artifact", "install", strings.ReplaceAll(frame, plan.Artifact, "/another.hap"), nil, "unknown"},
		{"diagnostic", "install", frame, []byte("warning\n"), "unknown"},
		{"plain_uninstall", "uninstall", "uninstall bundle successfully.\n", nil, "unknown"},
		{"uninstall", "uninstall", "[Info]App uninstall path: msg:uninstall bundle successfully. \nAppMod finish\n", nil, "settled_ok"},
	} {
		t.Run(input.name, func(t *testing.T) {
			got, _ := installationCommandOutcome(plan, input.kind, 0, []byte(input.text), input.stderr)
			if got != input.want {
				t.Fatalf("got %s want %s", got, input.want)
			}
		})
	}
}

func TestOfficialInstallRejectsChangedArtifactBeforeReservingCommand(t *testing.T) {
	b, _ := sourceFixture(t, "install")
	b.Plan.Deadline = time.Now().Add(time.Minute).UTC().Format(time.RFC3339Nano)
	b.Plan.Artifact = filepath.Join(t.TempDir(), "changed.hap")
	if err := os.WriteFile(b.Plan.Artifact, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	intent := strings.Repeat("d", 64)
	marker := "\n__VILOX_INSTALL_SOURCE_EXIT__0\n"
	reservation := "command-v1\n" + sourceNonce(b) + "\n" + intent + "\n"
	tool := fakeTool(t, "case \"$4\" in *command-ready*) printf %s "+word(reservation+marker)+";; *\"'bm' 'get' '--udid'\"*) printf '%s\\n' "+word(strings.TrimPrefix(b.Plan.Device.PlatformIdentityRef, "harmony:"))+";; *) exit 81;; esac\n")
	calls := 0
	err := New(tool, nil).executeInstallationCommand(context.Background(), b, 0, "install", func(_ context.Context, c providers.Command) ([]byte, error) {
		calls++
		if len(c.Args) != 4 || !strings.Contains(c.Args[3], "skip-command") || !strings.Contains(c.Args[3], "source_preflight_failed") {
			t.Fatalf("changed artifact reserved or dispatched: %v", c.Args)
		}
		return []byte(marker), nil
	})
	if err == nil || !strings.Contains(err.Error(), "ARTIFACT_CHANGED") || calls != 1 {
		t.Fatal(err, calls)
	}
}

func TestOfficialInstallIdentityMismatchNeverMutatesCarrier(t *testing.T) {
	b, _ := sourceFixture(t, "install")
	b.Plan.Deadline = time.Now().Add(time.Minute).UTC().Format(time.RFC3339Nano)
	marker := "\n__VILOX_INSTALL_SOURCE_EXIT__0\n"
	reservation := "command-v1\n" + sourceNonce(b) + "\n" + strings.Repeat("d", 64) + "\n"
	tool := fakeTool(t, "case \"$4\" in *command-ready*) printf %s "+word(reservation+marker)+";; *\"'bm' 'get' '--udid'\"*) printf '%s\\n' "+word(strings.Repeat("B", 64))+";; *) exit 81;; esac\n")
	err := New(tool, nil).executeInstallationCommand(context.Background(), b, 0, "install", func(_ context.Context, c providers.Command) ([]byte, error) {
		t.Fatalf("changed hardware received mutation: %v", c.Args)
		return nil, errors.New("unexpected mutation")
	})
	if err == nil {
		t.Fatal("hardware mismatch admitted")
	}
}

func TestSignatureRefusalKeepsOriginalFrameAndClosesOnlyThatFailedPhase(t *testing.T) {
	b, records := sourceFixture(t, "install")
	addSourceDecision(b, records, "dispatch")
	addSourcePhase(b, records, 0, "install", "[Info]App install path:"+b.Plan.Artifact+" msg:"+installSignatureRefusal+" \nAppMod finish\n")
	addSourceDone(b, records, "dispatch", 1)
	snapshot, err := parseInstallationSnapshot(b, records)
	if err != nil || snapshot.Outcome != "settled_error" || len(snapshot.Phases) != 1 || snapshot.Phases[0].ExitCode != 0 || !snapshot.Phases[0].OutputComplete {
		t.Fatalf("outcome=%s phases=%d error=%v", snapshot.Outcome, len(snapshot.Phases), err)
	}
	original := records["phase0.stdout"]
	failure := installFailure(original, nil, b.Plan.AppID, b.Plan.Artifact)
	if failure == nil || !strings.Contains(failure.Proof, ":bms:9568332:") || string(failure.Stdout) != string(original) {
		t.Fatal("signature refusal lost original evidence", failure)
	}
	for name, raw := range map[string][]byte{
		"missing_finish": []byte(strings.TrimSuffix(string(original), "AppMod finish\n")),
		"different_path": []byte(strings.Replace(string(original), b.Plan.Artifact, "/another.hap", 1)),
		"timeout":        []byte(strings.Replace(string(original), installSignatureRefusal, "error: failed to install bundle. code:9568332 error: operation timed out.", 1)),
	} {
		t.Run(name, func(t *testing.T) {
			outcome, _ := installationCommandOutcome(b.Plan, "install", 0, raw, nil)
			if outcome != "unknown" {
				t.Fatal("incomplete or different error became terminal", outcome)
			}
		})
	}
}

func TestNoSignatureRefusalIsTerminalWithOriginalFrame(t *testing.T) {
	b, records := sourceFixture(t, "install")
	addSourceDecision(b, records, "dispatch")
	frame := "[Info]App install path:" + b.Plan.Artifact + " msg:" + installNoSignatureRefusal + " \nAppMod finish\n"
	addSourcePhase(b, records, 0, "install", frame)
	addSourceDone(b, records, "dispatch", 1)
	snapshot, err := parseInstallationSnapshot(b, records)
	if err != nil || snapshot.Outcome != "settled_error" || len(snapshot.Phases) != 1 {
		t.Fatalf("outcome=%s phases=%d error=%v", snapshot.Outcome, len(snapshot.Phases), err)
	}
	failure := installFailure([]byte(frame), nil, b.Plan.AppID, b.Plan.Artifact)
	if failure == nil || !strings.Contains(failure.Proof, ":bms:9568320:") || string(failure.Stdout) != frame {
		t.Fatalf("no-signature refusal lost terminal evidence: %v", failure)
	}
}
