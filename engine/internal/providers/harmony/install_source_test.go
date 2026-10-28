package harmony

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

func sourceFixture(t *testing.T, operation string) (installSourceBinding, map[string][]byte) {
	t.Helper()
	p := installSourcePlan{SourceID: "source", OwnerKind: "native", OwnerID: "owner", RequestHash: strings.Repeat("a", 64), Device: contracts.Device{DeviceID: "device", Platform: "harmony", DebugTarget: "target", PlatformIdentityRef: "harmony:" + strings.Repeat("A", 64)}, Operation: operation, AppID: "example.app", Artifact: "/frozen/package.hap", ArtifactHash: strings.Repeat("b", 64), ArtifactSize: "10", Deadline: "2026-10-23T00:05:00Z"}
	b, err := plannedInstallSource(p)
	if err != nil {
		t.Fatal(err)
	}
	b.JobHash = sourceHash(sourceJob(b))
	b.RootIdentity = "1:2:2000:2000:700"
	records := map[string][]byte{"job": sourceJob(b), "prepared": []byte("prepared-v1\n" + sourceNonce(b) + "\n" + b.JobHash + "\n" + b.RootIdentity + "\n")}
	records["ready"] = []byte(strings.Join([]string{"ready-v1", sourceNonce(b), b.JobHash, "123", "456", "2000", b.RootIdentity, "1:3:2000:2000:700"}, "\n") + "\n")
	s, err := parseInstallationSnapshot(b, records)
	if err != nil {
		t.Fatal(err)
	}
	return s.Binding, records
}
func addSourceDecision(b installSourceBinding, r map[string][]byte, choice string) {
	token := b.ReadyHash
	if choice == "retire" {
		token = b.JobHash
	}
	r["claim/owner"] = []byte(strings.Join([]string{"owner-v1", sourceNonce(b), choice, token, "987", b.JobHash, b.RootIdentity, "1:4:2000:2000:700"}, "\n") + "\n")
	r["claim/decision"] = []byte(strings.Join([]string{"decision-v1", sourceNonce(b), choice, token, sourceHash(r["claim/owner"]), "1:4:2000:2000:700"}, "\n") + "\n")
}
func sourcePhaseFixtureOutput(b installSourceBinding, kind, stdout string) []byte {
	switch {
	case kind == "install" && (stdout == "install bundle successfully.\n" || stdout == installDowngradeRefusal+"\n"):
		message := strings.TrimSuffix(stdout, "\n")
		return []byte("[Info]App install path:" + b.Plan.Artifact + " msg:" + message + " \nAppMod finish\n")
	case kind == "uninstall" && stdout == "uninstall bundle successfully.\n":
		return []byte("[Info]App uninstall path: msg:uninstall bundle successfully. \nAppMod finish\n")
	default:
		return []byte(stdout)
	}
}
func addSourcePhaseRaw(b installSourceBinding, r map[string][]byte, n int, kind string, stdout []byte) {
	prefix := "phase" + strconv.Itoa(n)
	r[prefix+".intent"] = []byte(strings.Join([]string{"intent-v1", sourceNonce(b), b.ReadyHash, sourceHash(r["claim/decision"]), strconv.Itoa(n), kind}, "\n") + "\n")
	r[prefix+".stdout"], r[prefix+".stderr"] = stdout, []byte{}
	r[prefix+".result"] = []byte(strings.Join([]string{"result-v1", sourceNonce(b), sourceHash(r[prefix+".intent"]), "0", sourceHash(r[prefix+".stdout"]), sourceHash(r[prefix+".stderr"]), kind}, "\n") + "\n")
}
func addSourcePhase(b installSourceBinding, r map[string][]byte, n int, kind, stdout string) {
	addSourcePhaseRaw(b, r, n, kind, sourcePhaseFixtureOutput(b, kind, stdout))
}
func addSourceNotDispatched(b installSourceBinding, r map[string][]byte, n int, kind, reason string) {
	prefix := "phase" + strconv.Itoa(n)
	intent := []byte(strings.Join([]string{"intent-v1", sourceNonce(b), b.ReadyHash, sourceHash(r["claim/decision"]), strconv.Itoa(n), kind}, "\n") + "\n")
	r[prefix+".intent"] = intent
	r[prefix+".not-dispatched"] = []byte(strings.Join([]string{
		"not-dispatched-v1", sourceNonce(b), sourceHash(intent), strconv.Itoa(n), kind, reason, "1792713901",
	}, "\n") + "\n")
}
func addSourceDone(b installSourceBinding, r map[string][]byte, choice string, n int) {
	decision := "none"
	if r["claim/decision"] != nil {
		decision = sourceHash(r["claim/decision"])
	}
	r["done"] = []byte(strings.Join([]string{"done-v1", sourceNonce(b), b.ReadyHash, choice, decision, strconv.Itoa(n), "1792713900"}, "\n") + "\n")
}
func TestInstallationSourceExactPhaseJournal(t *testing.T) {
	for _, op := range []string{"install", "reinstall"} {
		t.Run(op, func(t *testing.T) {
			b, r := sourceFixture(t, op)
			addSourceDecision(b, r, "dispatch")
			n := 1
			if op == "reinstall" {
				addSourcePhase(b, r, 0, "uninstall", "uninstall bundle successfully.\n")
				addSourcePhase(b, r, 1, "install", "install bundle successfully.\n")
				n = 2
			} else {
				addSourcePhase(b, r, 0, "install", "install bundle successfully.\n")
			}
			addSourceDone(b, r, "dispatch", n)
			s, err := parseInstallationSnapshot(b, r)
			if err != nil || s.Outcome != "settled_ok" || s.Proof == "" || s.ProducerClosed || s.MaterialClosed {
				t.Fatal(s, err)
			}
			r["phase0.stdout"] = []byte("different")
			if _, err = parseInstallationSnapshot(b, r); err == nil {
				t.Fatal("altered original stream accepted")
			}
		})
	}
}

func TestInstallationSourceNotDispatchedReceiptIsTerminalAndExclusive(t *testing.T) {
	b, records := sourceFixture(t, "install")
	addSourceDecision(b, records, "dispatch")
	addSourceNotDispatched(b, records, 0, "install", "deadline_elapsed_before_dispatch")
	addSourceDone(b, records, "dispatch", 1)
	snapshot, err := parseInstallationSnapshot(b, records)
	if err != nil || snapshot.Outcome != "settled_error" || snapshot.Proof == "" || len(snapshot.Phases) != 1 {
		t.Fatal(snapshot, err)
	}
	phase := snapshot.Phases[0]
	if phase.ExitCode != -1 || phase.OutputComplete || phase.Stdout != nil || phase.Stderr != nil || phase.Outcome != "settled_error" || phase.NotDispatchedReason != "deadline_elapsed_before_dispatch" {
		t.Fatal("not-dispatched receipt fabricated a command result", phase)
	}

	for name, mutate := range map[string]func(map[string][]byte){
		"wrong nonce": func(r map[string][]byte) {
			r["phase0.not-dispatched"] = []byte(strings.Replace(string(r["phase0.not-dispatched"]), sourceNonce(b), strings.Repeat("c", 64), 1))
		},
		"wrong intent": func(r map[string][]byte) {
			r["phase0.not-dispatched"] = []byte(strings.Replace(string(r["phase0.not-dispatched"]), sourceHash(r["phase0.intent"]), strings.Repeat("c", 64), 1))
		},
		"unknown reason": func(r map[string][]byte) {
			r["phase0.not-dispatched"] = []byte(strings.Replace(string(r["phase0.not-dispatched"]), "deadline_elapsed_before_dispatch", "anything_else", 1))
		},
		"not dispatched with result": func(r map[string][]byte) {
			r["phase0.result"] = []byte("unexpected result\n")
		},
		"not dispatched with streams": func(r map[string][]byte) {
			r["phase0.stdout"] = []byte{}
		},
	} {
		t.Run(name, func(t *testing.T) {
			copyRecords := make(map[string][]byte, len(records))
			for key, value := range records {
				copyRecords[key] = append([]byte(nil), value...)
			}
			mutate(copyRecords)
			if _, err := parseInstallationSnapshot(b, copyRecords); err == nil {
				t.Fatal("invalid not-dispatched receipt accepted")
			}
		})
	}

	b, records = sourceFixture(t, "reinstall")
	addSourceDecision(b, records, "dispatch")
	addSourcePhase(b, records, 0, "uninstall", "uninstall bundle successfully.\n")
	addSourceNotDispatched(b, records, 1, "install", "source_preflight_failed")
	addSourceDone(b, records, "dispatch", 2)
	snapshot, err = parseInstallationSnapshot(b, records)
	if err != nil || snapshot.Outcome != "settled_error" || len(snapshot.Phases) != 2 || snapshot.Phases[1].ExitCode != -1 || snapshot.Phases[1].OutputComplete || snapshot.Phases[1].NotDispatchedReason != "source_preflight_failed" {
		t.Fatal(snapshot, err)
	}

	b, records = sourceFixture(t, "reinstall")
	addSourceDecision(b, records, "dispatch")
	addSourcePhase(b, records, 0, "uninstall", "uninstall failed\n")
	addSourceNotDispatched(b, records, 1, "install", "source_preflight_failed")
	addSourceDone(b, records, "dispatch", 2)
	if _, err = parseInstallationSnapshot(b, records); err == nil {
		t.Fatal("phase1 accepted without strict phase0 success")
	}
}
func TestInstallationSourceUnknownIsNotTerminal(t *testing.T) {
	b, r := sourceFixture(t, "install")
	addSourceDone(b, r, "unknown_claim", 0)
	s, err := parseInstallationSnapshot(b, r)
	if err != nil || s.Outcome != "unknown" || s.Proof != "" {
		t.Fatal(s, err)
	}
	b, r = sourceFixture(t, "install")
	addSourceDecision(b, r, "dispatch")
	addSourcePhase(b, r, 0, "install", "error: timeout\n")
	addSourceDone(b, r, "dispatch", 1)
	s, err = parseInstallationSnapshot(b, r)
	if err != nil || s.Outcome != "unknown" || s.Proof != "" {
		t.Fatal(s, err)
	}
	b, r = sourceFixture(t, "reinstall")
	addSourceDecision(b, r, "dispatch")
	addSourcePhase(b, r, 0, "uninstall", "error: failed\n")
	addSourcePhase(b, r, 1, "install", "install bundle successfully.\n")
	addSourceDone(b, r, "dispatch", 2)
	if _, err = parseInstallationSnapshot(b, r); err == nil {
		t.Fatal("installation after unconfirmed uninstall accepted")
	}
}
func TestInstallationSourceRefusalAndRetire(t *testing.T) {
	b, r := sourceFixture(t, "install")
	addSourceDecision(b, r, "dispatch")
	addSourcePhase(b, r, 0, "install", installDowngradeRefusal+"\n")
	addSourceDone(b, r, "dispatch", 1)
	s, err := parseInstallationSnapshot(b, r)
	if err != nil || s.Outcome != "settled_error" {
		t.Fatal(s, err)
	}
	b, r = sourceFixture(t, "install")
	addSourceDecision(b, r, "retire")
	addSourceDone(b, r, "retire", 0)
	s, err = parseInstallationSnapshot(b, r)
	if err != nil || s.Outcome != "retired_before_effect" || s.ProducerClosed {
		t.Fatal(s, err)
	}
}
func TestInstallationSourceHexCaptureIsStrict(t *testing.T) {
	raw := []byte{0, 1, 2, 255}
	capture := fmt.Sprintf("record job 4 %s\n00 01 02 ff\nend\n", sourceHash(raw))
	r, err := parseInstallSourceRecords([]byte(capture))
	if err != nil || !bytes.Equal(r["job"], raw) {
		t.Fatal(r, err)
	}
	for _, invalid := range []string{capture[:len(capture)-1], capture + capture, strings.Replace(capture, "00 01", "00", 1), "missing arbitrary\n"} {
		if _, err := parseInstallSourceRecords([]byte(invalid)); err == nil {
			t.Fatal("invalid capture accepted")
		}
	}
}

// Exercise the exact shell control flow locally with a tool shim and fake bm.
// This is not a commercial Harmony BMS/device acceptance test.
func TestInstallationShellSingleWriterProtocol(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	shim := `#!/usr/bin/env python3
import sys,os,hashlib,stat,time,shutil
c,*a=sys.argv[1:]
if c=='id': print(os.getuid())
elif c=='sha256sum':
 b=open(a[0],'rb').read() if a else sys.stdin.buffer.read(); print(hashlib.sha256(b).hexdigest()+'  '+(a[0] if a else '-'))
elif c=='stat':
 s=os.stat(a[-1]); f=a[1]; print(f.replace('%d',str(s.st_dev)).replace('%i',str(s.st_ino)).replace('%u',str(s.st_uid)).replace('%g',str(s.st_gid)).replace('%a',oct(stat.S_IMODE(s.st_mode))[2:]))
elif c=='fsync':
 for p in a:
  f=os.open(p,os.O_RDONLY);os.fsync(f);os.close(f)
elif c=='mkdir': os.mkdir(a[-1],0o700)
elif c=='mv':
 if not os.path.lexists(a[-1]): os.rename(a[-2],a[-1])
elif c=='cat':
 if a[0].startswith('/proc/'):
  pid=a[0].split('/')[2];sys.stdout.write(pid+' (sh) S '+' '.join(['1']*18+['12345','0'])+'\n')
 else:sys.stdout.buffer.write(open(a[0],'rb').read())
elif c=='wc':print(len(sys.stdin.buffer.read()))
elif c=='date':print(open(os.path.join(os.path.dirname(__file__),'clock')).read().strip())
elif c=='sleep':time.sleep(0.03)
elif c=='od':print(' '.join('%02x'%v for v in open(a[-1],'rb').read()))
else:sys.exit('unsupported '+c)
`
	for _, scenario := range []string{"dispatch", "retire_late_dispatch", "claim_only", "bootstrap_retire", "race", "skip_before_reservation", "deadline_no_reservation", "skip_reserve_race"} {
		t.Run(scenario, func(t *testing.T) {
			dir := t.TempDir()
			// Shell protocol deadlines use a controlled device clock. Host load
			// and Python shim startup must not decide which phase gate wins.
			const deviceNow int64 = 1800000000
			clockPath := filepath.Join(dir, "clock")
			setClock := func(now int64) {
				t.Helper()
				if err := os.WriteFile(clockPath+".next", []byte(strconv.FormatInt(now, 10)), 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(clockPath+".next", clockPath); err != nil {
					t.Fatal(err)
				}
			}
			setClock(deviceNow)
			tool := filepath.Join(dir, "toybox")
			shim = strings.Replace(shim, "#!/usr/bin/env python3", "#!"+python, 1)
			if err := os.WriteFile(tool, []byte(shim), 0700); err != nil {
				t.Fatal(err)
			}
			nonce := strings.Repeat("a", 64)
			root := filepath.Join(dir, "vilox-install-source-"+nonce)
			if err := os.Mkdir(root, 0700); err != nil {
				t.Fatal(err)
			}
			// Harmony's mksh defines hash as an alias to `alias -t`. Keep that
			// alias active while exercising the entire source protocol.
			script := strings.Replace(installationScript, "#!/bin/sh\n", "#!/bin/sh\nalias hash='alias -t'\n", 1)
			script = strings.ReplaceAll(script, "/bin/toybox", tool)
			script = strings.ReplaceAll(script, "/data/local/tmp/vilox-install-source-", dir+"/vilox-install-source-")
			scriptPath := filepath.Join(root, "source.sh")
			os.WriteFile(scriptPath, []byte(script), 0600)
			artifact := []byte("frozen artifact")
			os.WriteFile(filepath.Join(root, "artifact.hap"), artifact, 0600)
			deadline := deviceNow + 7
			job := fmt.Sprintf("vilox-install-v1\n%s\n%s\n%s\n%d\ninstall\nexample.app\n%d\n%s\n", nonce, strings.Repeat("b", 64), sourceHash(artifact), len(artifact), deadline, sourceHash([]byte(script)))
			os.WriteFile(filepath.Join(root, "job"), []byte(job), 0600)
			os.WriteFile(filepath.Join(dir, "bm"), []byte("#!/bin/sh\nprintf 'effect\\n' >> \"$EFFECT_LOG\"\nprintf 'install bundle successfully.\\n'\n"), 0700)
			command := func(mode string, args ...string) *exec.Cmd {
				argv := []string{scriptPath, mode, root, nonce, sourceHash([]byte(script)), sourceHash([]byte(job))}
				argv = append(argv, args...)
				cmd := exec.Command("/bin/sh", argv...)
				cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "EFFECT_LOG="+filepath.Join(dir, "effect"))
				return cmd
			}
			if out, err := command("prepare").CombinedOutput(); err != nil {
				t.Fatalf("prepare: %v %s", err, out)
			}
			worker := command("worker")
			var workerLog bytes.Buffer
			worker.Stdout = &workerLog
			worker.Stderr = &workerLog
			if err := worker.Start(); err != nil {
				t.Fatal(err)
			}
			workerStopped := make(chan struct{})
			var workerError error
			go func() { workerError = worker.Wait(); close(workerStopped) }()
			defer func() { _ = worker.Process.Kill(); <-workerStopped }()
			readyPath := filepath.Join(root, "ready")
			limit := time.Now().Add(3 * time.Second)
			var ready []byte
			for time.Now().Before(limit) {
				ready, _ = os.ReadFile(readyPath)
				if len(ready) > 0 {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			if len(ready) == 0 {
				t.Fatalf("no ready: %s", workerLog.String())
			}
			claim := func(choice string) error {
				out, err := command("claim", choice, sourceHash(ready)).CombinedOutput()
				if err != nil {
					t.Logf("claim %s: %v %s", choice, err, out)
				}
				return err
			}
			captureDone := make(chan error, 1)
			publishCapture := func(intent []byte) error {
				original := exec.Command(filepath.Join(dir, "bm"))
				original.Env = append(os.Environ(), "EFFECT_LOG="+filepath.Join(dir, "effect"))
				stdout, err := original.Output()
				if err != nil {
					return err
				}
				stderr := []byte{}
				for name, raw := range map[string][]byte{"phase0.stdout.tmp": stdout, "phase0.stderr.tmp": stderr, "phase0.capture.tmp": []byte(fmt.Sprintf("capture-v1\n%s\n%s\n0\n%s\n%s\n", nonce, sourceHash(intent), sourceHash(stdout), sourceHash(stderr)))} {
					if err := os.WriteFile(filepath.Join(root, name), raw, 0600); err != nil {
						return err
					}
				}
				out, err := command("complete-command", "0").CombinedOutput()
				if err != nil {
					return fmt.Errorf("complete: %w %s", err, out)
				}
				return nil
			}
			go func() {
				for {
					intent, e := os.ReadFile(filepath.Join(root, "phase0.intent"))
					if e == nil {
						switch scenario {
						case "skip_before_reservation":
							out, err := command("skip-command", "0", "source_preflight_failed").CombinedOutput()
							if err != nil {
								captureDone <- fmt.Errorf("skip: %w %s", err, out)
								return
							}
							if out, err = command("reserve-command", "0").CombinedOutput(); err == nil {
								captureDone <- fmt.Errorf("reserve after skip accepted: %s", out)
								return
							}
							captureDone <- nil
							return
						case "deadline_no_reservation":
							// The intent is durable before the clock crosses the deadline.
							if err := os.WriteFile(clockPath+".next", []byte(strconv.FormatInt(deadline+1, 10)), 0600); err != nil {
								captureDone <- err
								return
							}
							if err := os.Rename(clockPath+".next", clockPath); err != nil {
								captureDone <- err
								return
							}
							for {
								if _, e := os.Stat(filepath.Join(root, "phase0.not-dispatched")); e == nil {
									captureDone <- nil
									return
								}
								if _, e := os.Stat(filepath.Join(root, "done")); e == nil {
									captureDone <- errors.New("deadline ended without not-dispatched receipt")
									return
								}
								time.Sleep(10 * time.Millisecond)
							}
						case "skip_reserve_race":
							type gateResult struct {
								mode string
								out  []byte
								err  error
							}
							results := make(chan gateResult, 2)
							go func() {
								out, err := command("skip-command", "0", "source_preflight_failed").CombinedOutput()
								results <- gateResult{mode: "skip", out: out, err: err}
							}()
							go func() {
								out, err := command("reserve-command", "0").CombinedOutput()
								results <- gateResult{mode: "reserve", out: out, err: err}
							}()
							first, second := <-results, <-results
							if (first.err == nil) == (second.err == nil) {
								captureDone <- fmt.Errorf("not exactly one phase gate winner: %#v %#v", first, second)
								return
							}
							winner, loser := first, second
							if winner.err != nil {
								winner, loser = second, first
							}
							if loser.mode == "skip" {
								out, err := command("skip-command", "0", "source_preflight_failed").CombinedOutput()
								if err == nil {
									captureDone <- fmt.Errorf("duplicate skip accepted: %s", out)
									return
								}
							} else {
								out, err := command("reserve-command", "0").CombinedOutput()
								if err == nil {
									captureDone <- fmt.Errorf("duplicate reserve accepted: %s", out)
									return
								}
							}
							if winner.mode == "reserve" {
								if err := publishCapture(intent); err != nil {
									captureDone <- err
									return
								}
							}
							captureDone <- nil
							return
						}
						if out, err := command("reserve-command", "0").CombinedOutput(); err != nil {
							captureDone <- fmt.Errorf("reserve: %w %s", err, out)
							return
						}
						if out, err := command("reserve-command", "0").CombinedOutput(); err == nil {
							captureDone <- fmt.Errorf("duplicate reservation accepted: %s", out)
							return
						}
						if err := publishCapture(intent); err != nil {
							captureDone <- err
							return
						}
						captureDone <- nil
						return
					}
					if _, e := os.Stat(filepath.Join(root, "done")); e == nil {
						captureDone <- nil
						return
					}
					time.Sleep(10 * time.Millisecond)
				}
			}()
			switch scenario {
			case "bootstrap_retire":
				claimDir := filepath.Join(root, "claim")
				if err := os.Mkdir(claimDir, 0700); err != nil {
					t.Fatal(err)
				}
				identityRaw, err := exec.Command(tool, "stat", "-c", "%d:%i:%u:%g:%a", claimDir).Output()
				if err != nil {
					t.Fatal(err)
				}
				fields, ok := linesRecord(ready, 8)
				if !ok {
					t.Fatal("invalid ready")
				}
				retired := []byte(strings.Join([]string{"retired-v1", nonce, strings.Repeat("b", 64), fields[6], strings.TrimSpace(string(identityRaw))}, "\n") + "\n")
				temporary := filepath.Join(claimDir, "retired.tmp")
				if err := os.WriteFile(temporary, retired, 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(temporary, filepath.Join(claimDir, "retired")); err != nil {
					t.Fatal(err)
				}
				if claim("dispatch") == nil {
					t.Fatal("late dispatch acquired bootstrap retirement")
				}
			case "dispatch":
				if err := claim("dispatch"); err != nil {
					t.Fatal(err)
				}
			case "skip_before_reservation", "deadline_no_reservation", "skip_reserve_race":
				if err := claim("dispatch"); err != nil {
					t.Fatal(err)
				}
			case "retire_late_dispatch":
				if err := claim("retire"); err != nil {
					t.Fatal(err)
				}
				if claim("dispatch") == nil {
					t.Fatal("late dispatch acquired retired decision")
				}
			case "claim_only":
				os.Mkdir(filepath.Join(root, "claim"), 0700)
				if claim("dispatch") == nil {
					t.Fatal("claim takeover accepted")
				}
				setClock(deadline + 1)
			case "race":
				results := make(chan error, 2)
				go func() { results <- claim("dispatch") }()
				go func() { results <- claim("retire") }()
				first, second := <-results, <-results
				if (first == nil) == (second == nil) {
					t.Fatal("not exactly one winning claim", first, second)
				}
			}
			select {
			case <-workerStopped:
				if workerError != nil {
					t.Fatalf("worker: %v %s", workerError, workerLog.String())
				}
			case <-time.After(12 * time.Second):
				t.Fatal("worker did not exit")
			}
			if err := <-captureDone; err != nil {
				t.Fatal(err)
			}
			raw, err := command("inspect").CombinedOutput()
			if err != nil {
				t.Fatalf("inspect: %v %s", err, raw)
			}
			records, err := parseInstallSourceRecords(raw)
			if err != nil {
				t.Fatal(err)
			}
			finished, ok := linesRecord(records["done"], 7)
			if !ok {
				t.Fatal("done missing")
			}
			effect, _ := os.ReadFile(filepath.Join(dir, "effect"))
			if finished[3] == "dispatch" && records["phase0.result"] != nil {
				if string(effect) != "effect\n" || records["phase0.not-dispatched"] != nil {
					t.Fatal("reserved command did not record exactly one effect")
				}
			} else if finished[3] == "dispatch" && records["phase0.not-dispatched"] != nil {
				if len(effect) != 0 || records["phase0.result"] != nil || records["phase0.stdout"] != nil || records["phase0.stderr"] != nil {
					t.Fatal("not-dispatched phase fabricated an effect receipt")
				}
			} else if finished[3] == "dispatch" {
				t.Fatal("dispatched phase has neither result nor not-dispatched receipt")
			} else if len(effect) != 0 {
				t.Fatal("effect without dispatch")
			}
			if scenario == "deadline_no_reservation" {
				receipt, ok := linesRecord(records["phase0.not-dispatched"], 7)
				if !ok || receipt[5] != "deadline_elapsed_before_dispatch" {
					t.Fatal("worker deadline did not publish its terminal not-dispatched receipt", records["phase0.not-dispatched"])
				}
			}
			if scenario == "skip_before_reservation" && records["phase0.not-dispatched"] == nil {
				t.Fatal("skip-command did not publish source not-dispatched receipt")
			}
			if scenario == "claim_only" && finished[3] != "unknown_claim" {
				t.Fatal("claim-only uncertainty was erased")
			}
		})
	}
}

func TestLifecycleAdapterConsumesDistinctNativeOwnerAndInput(t *testing.T) {
	artifact := preparationHAP(t, "entry", "entry", 23)
	spec := providers.LifecycleSourceSpec{SourceID: "native_source_exact", WorkspaceID: "workspace", OwnerID: "manual-owner", RequestHash: "payload", AttemptID: "attempt", HoldID: "hold-distinct", Deadline: time.Now().Add(2 * time.Minute).UTC().Format(time.RFC3339Nano), Device: ownedPreparation().BaseDevice, Command: contracts.NativeCommand{RequestID: "input-unique", Operation: "install", SessionID: "session", Params: map[string]any{"app": "dev.vilox.mobile", "artifact": artifact}}}
	spec.Device.DeviceID = "device-native"
	plan, err := lifecycleInstallationPlan(spec)
	if err != nil {
		t.Fatal("distinct owner/input rejected", err)
	}
	plan.ArtifactHash, plan.ArtifactSize, err = frozenInstallationArtifact(artifact)
	if err != nil {
		t.Fatal(err)
	}
	b, err := plannedInstallSource(plan)
	if err != nil {
		t.Fatal(err)
	}
	b.RootIdentity = "1:2:2000:2000:700"
	b.JobHash = sourceHash(sourceJob(b))
	records := map[string][]byte{"job": sourceJob(b), "prepared": []byte(strings.Join([]string{"prepared-v1", sourceNonce(b), b.JobHash, b.RootIdentity}, "\n") + "\n"), "ready": []byte(strings.Join([]string{"ready-v1", sourceNonce(b), b.JobHash, "123", "456", "2000", b.RootIdentity, "1:3:2000:2000:700"}, "\n") + "\n")}
	var capture strings.Builder
	for _, name := range []string{"job", "prepared", "ready"} {
		raw := records[name]
		fmt.Fprintf(&capture, "record %s %d %s\n", name, len(raw), sourceHash(raw))
		for _, v := range raw {
			fmt.Fprintf(&capture, "%02x ", v)
		}
		capture.WriteString("\nend\n")
	}
	marker := "\n__VILOX_INSTALL_SOURCE_EXIT__0\n"
	script := "case \"$3\" in\nfile) exit 0;;\nshell) case \"$4\" in\n\"'bm' 'get' '--udid'\") printf '%s\\n' " + word(testUDID) + ";;\n\"'param' 'get' 'const.ohos.apiversion'\") printf '26\\n';;\n*\"source.sh'\\\\'' 'inspect'\"*) printf %s " + word(capture.String()+marker) + ";;\n*\"printf %s\"*) printf %s " + word(marker) + ";;\n*\"mkdir -m 700\"*) printf %s " + word(b.RootIdentity+"\n"+marker) + ";;\n*) printf %s " + word(marker) + ";;\nesac;;\n*) exit 90;;\nesac\n"
	// Avoid depending on shell's nested display quoting: inspect's marker is a
	// distinct literal command argument within the wrapper generated by Go.
	script = strings.Replace(script, "*\"source.sh'\\\\'' 'inspect'\"*", "*\"inspect\"*", 1)
	p := New(fakeTool(t, script), nil)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	prepared, err := p.PrepareLifecycle(ctx, spec)
	if err != nil || !prepared.Ready || !reflect.DeepEqual(prepared.Spec, spec) {
		t.Fatalf("real adapter failed distinct source owners: %#v %v", prepared, err)
	}
	if prepared.State["artifactPath"] != artifact || prepared.State["artifactHash"] != plan.ArtifactHash {
		t.Fatal("frozen material binding lost")
	}
	wrong := prepared
	wrong.Spec.OwnerID = "different-owner"
	if err = p.DispatchLifecycle(context.Background(), wrong); err == nil {
		t.Fatal("wrong original owner reused correct input binding")
	}
	correct, err := unwrapLifecycleInstallation(prepared)
	if err != nil || correct.Plan.OwnerID != "input-unique" {
		t.Fatal(correct, err)
	}
}

func TestInstallationShellChecksActualRemoteExit(t *testing.T) {
	p := New(fakeTool(t, "exec /bin/sh -c \"$4\"\n"), nil)
	d := contracts.Device{Platform: "harmony", DebugTarget: "local-tool-fixture"}
	raw, err := p.installationShell(context.Background(), d, "printf 'exact output\\n'")
	if err != nil || string(raw) != "exact output\n" {
		t.Fatalf("wrapper lost stdout/remote status: %q %v", raw, err)
	}
	if _, err = p.installationShell(context.Background(), d, "exit 13"); err == nil || err.Error() != "HARMONY_INSTALL_SOURCE_REMOTE_EXIT_13" {
		t.Fatal("host success masked remote failure", err)
	}
}

type installationRecordingCommands struct {
	owner              providers.AppInstallationOwner
	checkpoints        []providers.AppInstallationCheckpoint
	commands           []providers.Command
	failCleanup        bool
	cleanupHadEvidence bool
}

func (r *installationRecordingCommands) InstallationOwner() providers.AppInstallationOwner {
	return r.owner
}
func (r *installationRecordingCommands) CheckpointInstallation(c providers.AppInstallationCheckpoint) error {
	raw, _ := json.Marshal(c)
	var copy providers.AppInstallationCheckpoint
	json.Unmarshal(raw, &copy)
	r.checkpoints = append(r.checkpoints, copy)
	return nil
}
func (r *installationRecordingCommands) Run(ctx context.Context, c providers.Command) ([]byte, error) {
	r.commands = append(r.commands, c)
	if len(c.Args) > 0 && strings.Contains(c.Args[len(c.Args)-1], "/bin/toybox rm") {
		if len(r.checkpoints) > 0 {
			last := r.checkpoints[len(r.checkpoints)-1]
			r.cleanupHadEvidence = last.Outcome == "settled_ok" && len(last.Evidence["phase0.stdout"]) > 0 && !last.MaterialClosed
		}
		if r.failCleanup {
			return nil, errors.New("FIXTURE_MATERIAL_CLOSE_FAILED")
		}
	}
	return providers.Run(ctx, c)
}
func (r *installationRecordingCommands) RunFile(context.Context, providers.Command, string) ([]byte, error) {
	return nil, errors.New("UNEXPECTED_FILE_STDIN")
}
func (r *installationRecordingCommands) Transaction(string, map[string]string) error {
	return errors.New("UNEXPECTED_ANDROID_TRANSACTION")
}
func encodedSourceRecords(records map[string][]byte) string {
	var out strings.Builder
	names := make([]string, 0, len(records))
	for name := range records {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		raw := records[name]
		fmt.Fprintf(&out, "record %s %d %s\n", name, len(raw), sourceHash(raw))
		for _, v := range raw {
			fmt.Fprintf(&out, "%02x ", v)
		}
		out.WriteString("\nend\n")
	}
	return out.String()
}
func TestAppInstallationUsesRecorderAndCheckpointsOriginalBeforeCleanup(t *testing.T) {
	for _, failCleanup := range []bool{false, true} {
		t.Run(strconv.FormatBool(failCleanup), func(t *testing.T) {
			artifact := preparationHAP(t, "entry", "entry", 23)
			d := ownedPreparation().BaseDevice
			d.DeviceID = "device-app"
			// Exercise the management API's actual installation lifetime.
			owner := providers.AppInstallationOwner{SourceID: "app_source_original", OperationID: "management-owner", RequestHash: strings.Repeat("a", 64), Deadline: time.Now().Add(15 * time.Minute).UTC().Format(time.RFC3339Nano)}
			hash, size, err := frozenInstallationArtifact(artifact)
			if err != nil {
				t.Fatal(err)
			}
			plan := installSourcePlan{SourceID: owner.SourceID, OwnerKind: "management", OwnerID: owner.OperationID, RequestHash: owner.RequestHash, Deadline: owner.Deadline, Device: d, Operation: "install", AppID: "dev.vilox.mobile", Artifact: artifact, ArtifactHash: hash, ArtifactSize: size}
			b, err := plannedInstallSource(plan)
			if err != nil {
				t.Fatal(err)
			}
			b.RootIdentity = "1:2:2000:2000:700"
			b.JobHash = sourceHash(sourceJob(b))
			records := map[string][]byte{"job": sourceJob(b), "prepared": []byte(strings.Join([]string{"prepared-v1", sourceNonce(b), b.JobHash, b.RootIdentity}, "\n") + "\n"), "ready": []byte(strings.Join([]string{"ready-v1", sourceNonce(b), b.JobHash, "123", "456", "2000", b.RootIdentity, "1:3:2000:2000:700"}, "\n") + "\n")}
			readyCapture := encodedSourceRecords(records)
			snap, err := parseInstallationSnapshot(b, records)
			if err != nil {
				t.Fatal(err)
			}
			b = snap.Binding
			addSourceDecision(b, records, "dispatch")
			addSourcePhase(b, records, 0, "install", "install bundle successfully.\n")
			addSourceDone(b, records, "dispatch", 1)
			terminalCapture := encodedSourceRecords(records)
			effect := filepath.Join(t.TempDir(), "dispatched")
			marker := "\n__VILOX_INSTALL_SOURCE_EXIT__0\n"
			script := "case \"$3\" in\nfile) exit 0;;\nshell) case \"$4\" in\n\"'bm' 'get' '--udid'\") printf '%s\\n' " + word(testUDID) + ";;\n\"'param' 'get' 'const.ohos.apiversion'\") printf '26\\n';;\n*\"printf %s\"*) printf %s " + word(marker) + ";;\n*inspect*) if [ -f " + word(effect) + " ]; then printf %s " + word(terminalCapture+marker) + "; else printf %s " + word(readyCapture+marker) + "; fi;;\n*\"mkdir -m 700\"*) printf %s " + word(b.RootIdentity+"\n"+marker) + ";;\n*dispatch*) touch " + word(effect) + "; printf %s " + word(marker) + ";;\n*\"/proc/123\"*) printf %s " + word("absent\n"+marker) + ";;\n*) printf %s " + word(marker) + ";;\nesac;;\n*) exit 90;;\nesac\n"
			intentRecord := records["phase0.intent"]
			reservation := "command-v1\n" + sourceNonce(b) + "\n" + sourceHash(intentRecord) + "\n" + marker
			commandReceipt := "[Info]App install path:" + artifact + " msg:install bundle successfully. \nAppMod finish\n"
			script = strings.Replace(script, "case \"$3\" in\nfile)", "case \"$3\" in\ninstall) printf %s "+word(commandReceipt)+"; exit;;\nfile)", 1)
			script = strings.Replace(script, "*dispatch*)", "*command-ready*|*reserve-command*) printf %s "+word(reservation)+";;\n*dispatch*)", 1)
			p := New(fakeTool(t, script), nil)
			recorder := &installationRecordingCommands{owner: owner, failCleanup: failCleanup}
			proof, err := p.ExecuteApp(context.Background(), d, providers.AppRequest{Action: "install", AppID: "dev.vilox.mobile", Artifact: artifact}, recorder)
			if failCleanup {
				if err == nil || proof != "" {
					t.Fatal("cleanup failure erased")
				}
			} else if err != nil || proof == "" {
				t.Fatal(proof, err)
			}
			if !recorder.cleanupHadEvidence {
				t.Fatal("mutation bypassed original recorder or cleanup preceded durable evidence", len(recorder.commands), recorder.cleanupHadEvidence)
			}
			installs := 0
			for _, c := range recorder.commands {
				if reflect.DeepEqual(c.Args, []string{"-t", d.DebugTarget, "install", "-r", artifact}) {
					installs++
				}
			}
			if installs != 1 {
				t.Fatal("official install missing or replayed", installs)
			}
			last := recorder.checkpoints[len(recorder.checkpoints)-1]
			expectedOutput := "[Info]App install path:" + artifact + " msg:install bundle successfully. \nAppMod finish\n"
			if last.Outcome != "settled_ok" || string(last.Evidence["phase0.stdout"]) != expectedOutput || last.MaterialClosed == failCleanup {
				t.Fatal(last)
			}
		})
	}
}

func TestLifecycleMaterialRemovalLostAcknowledgementUsesOriginalJournal(t *testing.T) {
	artifact := preparationHAP(t, "entry", "entry", 23)
	d := ownedPreparation().BaseDevice
	d.DeviceID = "device-native"
	spec := providers.LifecycleSourceSpec{SourceID: "native_source_cleanup", OwnerID: "manual-owner", RequestHash: "payload", AttemptID: "attempt", HoldID: "hold", Deadline: time.Now().Add(time.Minute).UTC().Format(time.RFC3339Nano), Device: d, Command: contracts.NativeCommand{RequestID: "input-cleanup", Operation: "install", Params: map[string]any{"app": "dev.vilox.mobile", "artifact": artifact}}}
	plan, err := lifecycleInstallationPlan(spec)
	if err != nil {
		t.Fatal(err)
	}
	plan.ArtifactHash, plan.ArtifactSize, err = frozenInstallationArtifact(artifact)
	if err != nil {
		t.Fatal(err)
	}
	b, err := plannedInstallSource(plan)
	if err != nil {
		t.Fatal(err)
	}
	b.RootIdentity = "1:2:2000:2000:700"
	b.JobHash = sourceHash(sourceJob(b))
	records := map[string][]byte{"job": sourceJob(b), "prepared": []byte(strings.Join([]string{"prepared-v1", sourceNonce(b), b.JobHash, b.RootIdentity}, "\n") + "\n"), "ready": []byte(strings.Join([]string{"ready-v1", sourceNonce(b), b.JobHash, "123", "456", "2000", b.RootIdentity, "1:3:2000:2000:700"}, "\n") + "\n")}
	snapshot, err := parseInstallationSnapshot(b, records)
	if err != nil {
		t.Fatal(err)
	}
	b = snapshot.Binding
	addSourceDecision(b, records, "dispatch")
	addSourcePhase(b, records, 0, "install", "install bundle successfully.\n")
	addSourceDone(b, records, "dispatch", 1)
	root := t.TempDir()
	material := filepath.Join(root, "owned.hap")
	os.WriteFile(material, []byte("owned"), 0600)
	lost := filepath.Join(root, "ack-lost")
	gone := filepath.Join(root, "root-gone")
	calls := filepath.Join(root, "cleanup-calls")
	marker := "\n__VILOX_INSTALL_SOURCE_EXIT__0\n"
	script := "case \"$3\" in shell) case \"$4\" in\n\"'bm' 'get' '--udid'\") printf '%s\\n' " + word(testUDID) + ";;\n*inspect*) if [ -f " + word(gone) + " ]; then exit 13; fi; printf %s " + word(encodedSourceRecords(records)+marker) + ";;\n*\"/proc/123\"*) printf %s " + word("absent\n"+marker) + ";;\n*\"/bin/toybox rm\"*) printf cleanup\\n >> " + word(calls) + "; rm -f " + word(material) + "; if [ ! -f " + word(lost) + " ]; then touch " + word(lost) + "; exit 9; fi; printf %s " + word(marker) + ";;\n*) exit 91;;\nesac;;\n*) exit 92;;\nesac\n"
	p := New(fakeTool(t, script), nil)
	binding := lifecycleInstallationBinding(spec, b)
	before, err := p.InspectLifecycle(context.Background(), binding)
	if err != nil || before.Receipt == nil || len(before.Evidence["phase0.stdout"]) == 0 {
		t.Fatal(before, err)
	}
	first, err := p.RetireLifecycle(context.Background(), binding)
	if err == nil || first.MaterialClosed || first.Receipt == nil {
		t.Fatal(first, err)
	}
	if _, err = os.Stat(material); !os.IsNotExist(err) {
		t.Fatal("fixture did not remove material before lost acknowledgement")
	}
	second, err := p.RetireLifecycle(context.Background(), binding)
	if err != nil || !second.MaterialClosed || !second.ProducerClosed || !reflect.DeepEqual(before.Receipt, second.Receipt) || !reflect.DeepEqual(before.Evidence, second.Evidence) {
		t.Fatal(second, err)
	}
	raw, _ := os.ReadFile(calls)
	if strings.Count(string(raw), "cleanup") != 2 {
		t.Fatal("unexpected cleanup invocation", string(raw))
	}
	os.WriteFile(gone, []byte("external root deletion"), 0600)
	missing, err := p.RetireLifecycle(context.Background(), binding)
	if err == nil || missing.Receipt != nil || missing.MaterialClosed || missing.ProducerClosed {
		t.Fatal("missing whole root became a terminal receipt", missing, err)
	}
}

func TestPartialSourceInspectionSealsOnlyExactIncompleteRoot(t *testing.T) {
	for _, changed := range []bool{false, true} {
		t.Run(strconv.FormatBool(changed), func(t *testing.T) {
			b, _ := sourceFixture(t, "install")
			b.Stage = "directory_created"
			b.Plan.Device.PlatformIdentityRef = "harmony:" + testUDID
			identity := b.RootIdentity
			if changed {
				identity = "1:999:2000:2000:700"
			}
			marker := "\n__VILOX_INSTALL_SOURCE_EXIT__0\n"
			tool := fakeTool(t, "case \"$4\" in\n\"'bm' 'get' '--udid'\") printf '%s\\n' "+word(testUDID)+";;\n*) printf %s "+word("directory "+identity+"\nmissing-job\n"+marker)+";;\nesac\n")
			p := New(tool, nil)
			mutations := 0
			run := func(_ context.Context, c providers.Command) ([]byte, error) {
				mutations++
				if !strings.Contains(c.Args[len(c.Args)-1], "claim/retired") || !strings.Contains(c.Args[len(c.Args)-1], "mkdir -m 700") {
					t.Fatal("partial seal did not own same decision directory")
				}
				return []byte(marker), nil
			}
			s, err := p.retireInstallation(context.Background(), b, run)
			if err == nil || s.Proof != "" || s.MaterialClosed || s.ProducerClosed {
				t.Fatal("partial stage became terminal", s, err)
			}
			if changed && mutations != 0 || !changed && mutations != 1 {
				t.Fatal("identity mismatch sealed or exact partial was not sealed", mutations, err)
			}
		})
	}
}

func TestReinstallPhaseAggregationDoesNotRequireEffectAfterVerifiedRefusal(t *testing.T) {
	// These are aggregate-state fixtures, not a newly accepted platform output.
	for _, test := range []struct {
		name   string
		phases []installSourcePhase
		want   string
	}{
		{"verified first failure", []installSourcePhase{{Kind: "uninstall", Outcome: "settled_error"}}, "settled_error"},
		{"unknown first failure", []installSourcePhase{{Kind: "uninstall", Outcome: "unknown"}}, "unknown"},
		{"missing second success", []installSourcePhase{{Kind: "uninstall", Outcome: "settled_ok"}}, "unknown"},
		{"second known failure", []installSourcePhase{{Kind: "uninstall", Outcome: "settled_ok"}, {Kind: "install", Outcome: "settled_error"}}, "settled_error"},
		{"effect after refusal", []installSourcePhase{{Kind: "uninstall", Outcome: "settled_error"}, {Kind: "install", Outcome: "settled_ok"}}, "unknown"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := installationPhasesOutcome("reinstall", test.phases); got != test.want {
				t.Fatal(got, test.want)
			}
		})
	}
}
func TestReinstallActualUnrecognizedUninstallReceiptStaysUnknown(t *testing.T) {
	for _, raw := range []string{"error: uninstall failed\n", "error: timeout\n", "uninstall bundle successfully.\n"} {
		b, records := sourceFixture(t, "reinstall")
		addSourceDecision(b, records, "dispatch")
		addSourcePhaseRaw(b, records, 0, "uninstall", []byte(raw))
		addSourceDone(b, records, "dispatch", 1)
		snapshot, err := parseInstallationSnapshot(b, records)
		if err != nil || snapshot.Outcome != "unknown" || snapshot.Proof != "" {
			t.Fatal(snapshot, err)
		}
		// The real Native inspection mapper must not synthesize an effect receipt.
		mapped := lifecycleInspection(providers.LifecycleSourceBinding{}, snapshot)
		if mapped.Receipt != nil || mapped.RetirementProof != "" {
			t.Fatal("unknown or absent phase became terminal", mapped)
		}
	}
}
