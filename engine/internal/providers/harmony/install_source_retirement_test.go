package harmony

import (
	"context"
	"dev.vilox/engine/internal/providers"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
)

func TestRetiredInstallationWithoutDoneRequiresActualProducerClosure(t *testing.T) {
	closureProof := ""
	for _, test := range []struct {
		name, decision, process string
		closed                  bool
	}{
		{"retired dead producer", "retire", "absent\n", true},
		{"retired live producer", "retire", "123 (worker) S " + strings.Repeat("0 ", 18) + "456\n", false},
		{"dispatched dead producer", "dispatch", "absent\n", false},
		{"retired reused PID", "retire", "123 (another-process) S " + strings.Repeat("1 ", 18) + "789\n", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			binding, records := sourceFixture(t, "install")
			addSourceDecision(binding, records, test.decision)
			marker := "\n__VILOX_INSTALL_SOURCE_EXIT__0\n"
			identity := strings.TrimPrefix(binding.Plan.Device.PlatformIdentityRef, "harmony:")
			script := "case \"$3\" in shell) case \"$4\" in\n" +
				"\"'bm' 'get' '--udid'\") printf '%s\\n' " + word(identity) + ";;\n" +
				"*inspect*) printf %s " + word(encodedSourceRecords(records)+marker) + ";;\n" +
				"*\"/proc/123\"*) printf %s " + word(test.process+marker) + ";;\n" +
				"*) exit 91;;\nesac;;\n*) exit 92;;\nesac\n"
			provider := New(fakeTool(t, script), nil)
			snapshot, err := provider.inspectInstallation(context.Background(), binding)
			if err != nil {
				t.Fatal(err)
			}
			if snapshot.ProducerClosed != test.closed {
				t.Fatalf("producer closure = %v, want %v", snapshot.ProducerClosed, test.closed)
			}
			if test.closed {
				if snapshot.Outcome != "retired_before_effect" || snapshot.Proof == "" || len(snapshot.Evidence["producer.closed"]) == 0 {
					t.Fatal("closed retirement gate and ended producer did not terminate the source", snapshot)
				}
				if snapshot.DoneHash != "" || snapshot.Evidence["done"] != nil || len(snapshot.Phases) != 0 {
					t.Fatal("retirement fabricated an original completion or platform command", snapshot)
				}
				if closureProof != "" && snapshot.Proof != closureProof {
					t.Fatal("original producer closure changed with an unrelated reused PID", snapshot.Proof, closureProof)
				}
				closureProof = snapshot.Proof
			} else if snapshot.Outcome != "unknown" || snapshot.Proof != "" {
				t.Fatal("a live or dispatched source was released without a result", snapshot)
			}
		})
	}
}

func TestPartialInstallationRetirementClosesBeforeAnyPackageCommand(t *testing.T) {
	for _, lostAcknowledgement := range []bool{false, true} {
		t.Run(map[bool]string{false: "complete acknowledgement", true: "lost seal acknowledgement"}[lostAcknowledgement], func(t *testing.T) {
			b, _ := sourceFixture(t, "install")
			b.Plan.OwnerKind = "management"
			b.Plan.OwnerID = "operation"
			b.Plan.Device.PlatformIdentityRef = "harmony:" + testUDID
			b, err := plannedInstallSource(b.Plan)
			if err != nil {
				t.Fatal(err)
			}
			rootIdentity, claimIdentity := "1:2:2000:2000:700", "1:3:2000:2000:700"
			retired := "retired-v1\n" + sourceNonce(b) + "\n" + sourceBaseHash(b.Plan) + "\n" + rootIdentity + "\n" + claimIdentity + "\n"
			sealed := filepath.Join(t.TempDir(), "sealed")
			marker := "\n__VILOX_INSTALL_SOURCE_EXIT__0\n"
			sealExit := "printf %s " + word(marker)
			if lostAcknowledgement {
				sealExit = "exit 9"
			}
			tool := fakeTool(t, "case \"$3\" in shell) case \"$4\" in\n"+
				"\"'bm' 'get' '--udid'\") printf '%s\\n' "+word(testUDID)+";;\n"+
				"*\"set -euC\"*) [ ! -e "+word(sealed)+" ] || exit 91; touch "+word(sealed)+"; "+sealExit+";;\n"+
				"*\"/bin/toybox rm\"*) printf %s "+word(marker)+";;\n"+
				"*\"root=\"*) if [ -e "+word(sealed)+" ]; then printf %s "+word("directory "+rootIdentity+"\nretired "+claimIdentity+"\n"+retired+marker)+"; else printf %s "+word("root-not-created\n"+marker)+"; fi;;\n"+
				"*) exit 92;;\nesac;;\n*) exit 93;;\nesac\n")
			p := New(tool, nil)
			owner := providers.AppInstallationOwner{SourceID: b.Plan.SourceID, OperationID: b.Plan.OwnerID, RequestHash: b.Plan.RequestHash, Deadline: b.Plan.Deadline}
			original := checkpointForInstallation(owner, b)
			commands := &installationRecordingCommands{owner: owner}
			request := providers.AppRequest{Action: "install", AppID: b.Plan.AppID, Artifact: b.Plan.Artifact}
			if lostAcknowledgement {
				if cp, err := p.RetireAppInstallation(context.Background(), b.Plan.Device, request, original, commands); err == nil || cp.HasTerminalEvidence() {
					t.Fatal("lost acknowledgement became terminal", cp, err)
				}
			}
			cp, err := p.RetireAppInstallation(context.Background(), b.Plan.Device, request, original, commands)
			if err != nil || !cp.HasTerminalEvidence() || cp.Outcome != "retired_before_effect" || !cp.MaterialClosed || !reflect.DeepEqual(cp.Binding, original.Binding) {
				t.Fatal(cp, err)
			}
			if cp.Evidence["job"] != nil || cp.Evidence["ready"] != nil || cp.Evidence["done"] != nil || len(commands.commands) != 2 {
				t.Fatal("fabricated source records or repeated seal/install command", cp, commands.commands)
			}
			for _, command := range commands.commands {
				if command.Args[2] != "shell" {
					t.Fatal("retirement executed a package command", command)
				}
			}
			if _, err := os.Stat(sealed); err != nil {
				t.Fatal("fixture did not close the remote gate", err)
			}
		})
	}
}

func TestPartialInstallationRetirementRejectsChangedOwnerOrStartedWorker(t *testing.T) {
	b, _ := sourceFixture(t, "install")
	b.Stage, b.PID, b.ReadyHash = "planned", "", ""
	claim := "1:3:2000:2000:700"
	retired := []byte("retired-v1\n" + sourceNonce(b) + "\n" + sourceBaseHash(b.Plan) + "\n" + b.RootIdentity + "\n" + claim + "\n")
	for _, stage := range []string{"planned", "directory_created", "material_uploaded", "prepared", "start_submitted", "ready"} {
		b.Stage = stage
		s, err := partialInstallationSnapshot(b, claim, retired)
		partial := stage == "planned" || stage == "directory_created" || stage == "material_uploaded"
		if partial != (err == nil && s.ProducerClosed && s.Proof != "") {
			t.Fatal(stage, s, err)
		}
	}
	b.Stage = "planned"
	for _, changed := range [][]byte{
		[]byte(strings.Replace(string(retired), sourceNonce(b), strings.Repeat("f", 64), 1)),
		[]byte(strings.Replace(string(retired), sourceBaseHash(b.Plan), strings.Repeat("e", 64), 1)),
		[]byte(strings.Replace(string(retired), b.RootIdentity, "1:999:2000:2000:700", 1)),
		[]byte(strings.Replace(string(retired), claim, "1:888:2000:2000:700", 1)),
		retired[:len(retired)-1],
	} {
		if s, err := partialInstallationSnapshot(b, claim, changed); err == nil || s.ProducerClosed || s.Proof != "" {
			t.Fatal("changed retirement record accepted", s, err)
		}
	}
}

func TestPartialInstallationShellRejectsExistingDispatchOrWorkerRecords(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	for _, blocker := range []string{"", "claim/owner", "claim/decision", "prepared", "ready", "worker", "phase0.intent", "phase1.intent", "done"} {
		t.Run(blocker, func(t *testing.T) {
			b, _ := sourceFixture(t, "install")
			b.Plan.Device.PlatformIdentityRef = "harmony:" + testUDID
			b, err := plannedInstallSource(b.Plan)
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			root := filepath.Join(dir, "source")
			claim := filepath.Join(root, "claim")
			if err = os.MkdirAll(claim, 0700); err != nil {
				t.Fatal(err)
			}
			identity := func(path string) string {
				info, statErr := os.Stat(path)
				if statErr != nil {
					t.Fatal(statErr)
				}
				stat := info.Sys().(*syscall.Stat_t)
				return fmt.Sprintf("%d:%d:%d:%d:%o", stat.Dev, stat.Ino, stat.Uid, stat.Gid, info.Mode().Perm())
			}
			retired := "retired-v1\n" + sourceNonce(b) + "\n" + sourceBaseHash(b.Plan) + "\n" + identity(root) + "\n" + identity(claim) + "\n"
			if err = os.WriteFile(filepath.Join(claim, "retired"), []byte(retired), 0600); err != nil {
				t.Fatal(err)
			}
			if blocker != "" {
				if err = os.WriteFile(filepath.Join(root, blocker), []byte("existing original source record\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			toybox := filepath.Join(dir, "toybox")
			shim := "#!" + python + `
import os,stat,sys
cmd,*args=sys.argv[1:]
if cmd=='id': print(os.getuid())
elif cmd=='stat':
 s=os.stat(args[-1]);print(args[1].replace('%d',str(s.st_dev)).replace('%i',str(s.st_ino)).replace('%u',str(s.st_uid)).replace('%g',str(s.st_gid)).replace('%a',oct(stat.S_IMODE(s.st_mode))[2:]))
else: os.execvp(cmd,[cmd]+args)
`
			if err = os.WriteFile(toybox, []byte(shim), 0700); err != nil {
				t.Fatal(err)
			}
			// Execute the exact shell body against a local filesystem. The shim
			// supplies toybox stat syntax; it does not decide which records pass.
			forward := "import shlex,subprocess,sys\ns=sys.argv[1].replace(" + fmt.Sprintf("%q,%q", b.Root, root) + ").replace(" + fmt.Sprintf("%q,%q", "/bin/toybox", toybox) + ")\nsys.exit(subprocess.run(shlex.split(s)).returncode)"
			tool := fakeTool(t, "case \"$4\" in\n\"'bm' 'get' '--udid'\") printf '%s\\n' "+word(testUDID)+";;\n*) exec "+word(python)+" -c "+word(forward)+" \"$4\";;\nesac\n")
			s, err := New(tool, nil).inspectInstallation(context.Background(), b)
			if blocker == "" {
				if err != nil || !s.ProducerClosed || s.Outcome != "retired_before_effect" {
					t.Fatal(s, err)
				}
			} else if err == nil || s.ProducerClosed || s.Proof != "" {
				t.Fatal("existing source record admitted partial closure", blocker, s, err)
			}
		})
	}
}
