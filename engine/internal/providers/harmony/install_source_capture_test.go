package harmony

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

type installationCaptureFixture struct {
	p       *Provider
	r       contracts.PreparationRecord
	b       installSourceBinding
	records map[string][]byte
	dir     string
}

func newInstallationCaptureFixture(t *testing.T) *installationCaptureFixture {
	t.Helper()
	dir := t.TempDir()
	artifact := filepath.Join(dir, "test.hap")
	if err := os.WriteFile(artifact, []byte("original frozen HAP"), 0600); err != nil {
		t.Fatal(err)
	}
	r := ownedPreparation()
	r.Kind, r.State, r.WorkspaceID = "native", "preparing", "workspace"
	r.BaseDevice.DeviceID, r.BaseDevice.Epoch, r.BaseDevice.Fenced = r.DeviceID, "1", true
	r.Steps, r.Resources = nil, nil
	providers.AddStep(&r, "install_test_source", "harmony_test_install_source")
	r.Steps[0].State, r.Steps[0].StartedAt = "completed", time.Now().Add(-time.Second).UTC().Format(time.RFC3339Nano)
	providers.AddStep(&r, "install_test", "harmony_test_installation")
	r.Steps[1].State, r.Steps[1].StartedAt = "dispatching", time.Now().UTC().Format(time.RFC3339Nano)
	hash, size, err := frozenInstallationArtifact(artifact)
	if err != nil {
		t.Fatal(err)
	}
	r.Parameters = map[string]any{"testArtifactHash": hash, "testArtifactSize": size}
	r.BindingProof["testArtifactSnapshot"] = artifact
	b, err := preparationInstallationBinding(r, true)
	if err != nil {
		t.Fatal(err)
	}
	b.RootIdentity, b.JobHash = "1:2:2000:2000:700", sourceHash(sourceJob(b))
	records := map[string][]byte{
		"job":      sourceJob(b),
		"prepared": []byte("prepared-v1\n" + sourceNonce(b) + "\n" + b.JobHash + "\n" + b.RootIdentity + "\n"),
		"ready":    []byte("ready-v1\n" + sourceNonce(b) + "\n" + b.JobHash + "\n123\n456\n2000\n" + b.RootIdentity + "\n1:3:2000:2000:700\n"),
	}
	snapshot, err := parseInstallationSnapshot(b, records)
	if err != nil {
		t.Fatal(err)
	}
	b = snapshot.Binding
	r.BindingProof["harmonyTestInstallationSource"] = b
	addSourceDecision(b, records, "dispatch")
	addSourcePhase(b, records, 0, "install", "install bundle successfully.\n")
	delete(records, "phase0.result")
	delete(records, "phase0.stdout")
	delete(records, "phase0.stderr")
	f := &installationCaptureFixture{r: r, b: b, records: records, dir: dir}
	f.tool(t)
	return f
}

func (f *installationCaptureFixture) flag(name string) string { return filepath.Join(f.dir, name) }
func (f *installationCaptureFixture) touch(t *testing.T, name string) {
	t.Helper()
	if err := os.WriteFile(f.flag(name), []byte("owned fixture state"), 0600); err != nil {
		t.Fatal(err)
	}
}

func (f *installationCaptureFixture) tool(t *testing.T) {
	t.Helper()
	marker := "\n__VILOX_INSTALL_SOURCE_EXIT__0\n"
	intent := sourceHash(f.records["phase0.intent"])
	reservation := "command-v1\n" + sourceNonce(f.b) + "\n" + intent + "\n"
	owner := "command-owner-v1\n" + sourceNonce(f.b) + "\n" + intent + "\n1:5:2000:2000:700\n"
	body := `[ "$1" = -t ] && [ "$2" = ` + word(f.b.Plan.Device.DebugTarget) + ` ] || exit 90
case "$3" in
install)
  printf 'install\n' >> ` + word(f.flag("install-calls")) + `
  mkdir ` + word(f.flag("installed")) + ` || exit 91
  printf %s ` + word("[Info]App install path:"+f.b.Plan.Artifact+" msg:install bundle successfully. \nAppMod finish\n") + `
  ;;
shell) case "$4" in
  "'bm' 'get' '--udid'")
    if [ -e ` + word(f.flag("wrong-hardware")) + ` ]; then printf '%s\n' ` + word(strings.Repeat("B", 64)) + `
    elif [ -e ` + word(f.flag("installed")) + ` ] && [ ! -e ` + word(f.flag("recover")) + ` ]; then exit 83
    else printf '%s\n' ` + word(testUDID) + `; fi;;
  *command-ready*) printf %s ` + word(reservation+marker) + `;;
  *reserve-command*) mkdir ` + word(f.flag("reserved")) + ` || exit 92; printf %s ` + word(reservation+marker) + `;;
  *"'claim'"*) mkdir ` + word(f.flag("claimed")) + ` || exit 93; printf %s ` + word(marker) + `;;
  *"'inspect'"*) printf 'inspect\n' >> ` + word(f.flag("inspect-calls")) + `; printf %s ` + word(encodedSourceRecords(f.records)+marker) + `;;
  *command-owner-v1*)
    [ -d ` + word(f.flag("reserved")) + ` ] || exit 94
    if [ -e ` + word(f.flag("bad-reservation")) + ` ]; then printf %s ` + word(strings.Replace(owner, "1:5:2000:2000:700", "1:5:999:999:700", 1)+marker) + `
    else printf %s ` + word(owner+marker) + `; fi;;
  *"/proc/123"*)
    if [ -e ` + word(f.flag("identity-changes-after-process")) + ` ]; then touch ` + word(f.flag("wrong-hardware")) + `; fi
    if [ -e ` + word(f.flag("process-unavailable")) + ` ]; then exit 95
    elif [ -e ` + word(f.flag("live")) + ` ]; then printf %s ` + word("123 (worker) S "+strings.Repeat("0 ", 18)+"456\n"+marker) + `
    else printf %s ` + word("absent\n"+marker) + `; fi;;
  *"/bin/toybox rm"*) printf 'close\n' >> ` + word(f.flag("close-calls")) + `; printf %s ` + word(marker) + `;;
  *) exit 96;;
esac;;
*) exit 97;;
esac
`
	f.p = New(fakeTool(t, body), nil)
}

func (f *installationCaptureFixture) capture(t *testing.T, change func(map[string]any)) {
	t.Helper()
	stdout := []byte("[Info]App install path:" + f.b.Plan.Artifact + " msg:install bundle successfully. \nAppMod finish\n")
	metadata := installDiagnostics("phase0", stdout, nil)
	metadata["nonce"], metadata["intentHash"] = sourceNonce(f.b), sourceHash(f.records["phase0.intent"])
	if change != nil {
		change(metadata)
	}
	directory := installationCaptureDirectory(f.b, 0)
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(metadata)
	if err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string][]byte{"stdout": stdout, "stderr": {}, "command.json": raw} {
		if err := writeInstallationCapture(filepath.Join(directory, name), value); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(f.flag("reserved"), 0700); err != nil {
		t.Fatal(err)
	}
}

func TestPreparationOriginalHostCaptureRecoversAfterPostCommandIdentityFailureWithoutReplay(t *testing.T) {
	f := newInstallationCaptureFixture(t)
	ctx := context.Background()
	result, effectErr := f.p.ExecutePreparation(ctx, f.r, 1)
	if effectErr == nil || effectErr.Error() != "HARMONY_DEBUG_CARRIER_IDENTITY_UNCONFIRMED" {
		t.Fatal("fixture did not fail after the actual official install", effectErr)
	}
	failure, ok := result.Binding["harmonyInstallSourceResult:1"].(installSourceSnapshot)
	if !ok || failure.FailureStage != "post_command_identity" || len(failure.FailureCauses) < 2 ||
		len(failure.Evidence["host.phase0.stdout"]) == 0 || failure.Outcome != "unknown" || failure.ProducerClosed || failure.Proof != "" || len(result.Resources) != 0 || result.Device.DeviceID != "" {
		t.Fatal("post-command failure lost the original capture or claimed ready", failure, result)
	}
	if !strings.Contains(strings.Join(failure.FailureCauses, "\n"), "83") {
		t.Fatal("specific failed identity command cause was discarded", failure.FailureCauses)
	}
	receipt, err := lifecycle.Receipt(f.r, 1, result.Resources, result.Device, result.Binding, &lifecycle.StepFailure{Code: "PREPARATION_EFFECT_UNCONFIRMED"}, store.Now())
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = db.Put(ctx, "preparation", receipt.PreparationID, receipt.WorkspaceID, receipt); err != nil {
		t.Fatal(err)
	}
	var original contracts.PreparationRecord
	if _, err = db.Get(ctx, "preparation", receipt.PreparationID, &original); err != nil {
		t.Fatal(err)
	}
	before, _ := json.Marshal(original)
	f.touch(t, "recover")
	f.touch(t, "live")
	resource := original.Resources[0]
	inspected, err := f.p.InspectPreparationInstallation(ctx, original, resource, original.BaseDevice)
	if err != nil {
		t.Fatal(err)
	}
	live := inspected.Binding["harmonyTestInstallationSourceEvidence"].(installSourceSnapshot)
	if live.Outcome != "unknown" || live.Proof != "" || live.ProducerClosed || len(live.Evidence["host.phase0.reservation"]) == 0 {
		t.Fatal("live source became terminal from host success", live)
	}
	if err = os.Remove(f.flag("live")); err != nil {
		t.Fatal(err)
	}
	inspected, err = f.p.InspectPreparationInstallation(ctx, original, resource, original.BaseDevice)
	if err != nil {
		t.Fatal(err)
	}
	settled := inspected.Binding["harmonyTestInstallationSourceEvidence"].(installSourceSnapshot)
	if settled.Outcome != "settled_ok" || settled.Proof == "" || !settled.ProducerClosed || settled.DoneHash != "" || settled.Evidence["done"] != nil || len(settled.Evidence["producer.closed"]) == 0 {
		t.Fatal("original complete capture and producer closure were not reconciled honestly", settled)
	}
	rawReceipt, err := os.ReadFile(filepath.Join(installationCaptureDirectory(f.b, 0), "command.json"))
	if err != nil || !reflect.DeepEqual(settled.TerminalReceipt, rawReceipt) {
		t.Fatal("terminal receipt was invented instead of using the original command frame", err)
	}
	if _, err = f.p.awaitInstallation(ctx, f.b); err != nil {
		t.Fatal("await did not accept the completely reconciled original source", err)
	}
	after, _ := json.Marshal(original)
	if !reflect.DeepEqual(before, after) || original.Steps[1].State != "unknown" || original.State != "needs_attention" {
		t.Fatal("inspection rewrote the old preparation/step outcome")
	}
	if _, err = f.p.closePreparationInstallation(ctx, original, resource); err == nil || err.Error() != "HARMONY_INSTALL_SOURCE_EVIDENCE_NOT_CHECKPOINTED" {
		t.Fatal("source material closed before the original inspection was checkpointed", err)
	}
	original.BindingProof["harmonyTestInstallationSourceEvidence"] = settled
	if proof, err := f.p.closePreparationInstallation(ctx, original, original.Resources[1]); err != nil || proof != settled.Proof {
		t.Fatal("original installation resource could not consume the proved result", proof, err)
	}
	if proof, err := f.p.closePreparationInstallation(ctx, original, resource); err != nil || proof != settled.Proof {
		t.Fatal("original source could not close after checkpointed proof", proof, err)
	}
	if calls, err := os.ReadFile(f.flag("install-calls")); err != nil || string(calls) != "install\n" {
		t.Fatal("recovery replayed an installation", string(calls), err)
	}
}

func TestInstallationHostCaptureNeedsEveryOriginalFact(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func(*testing.T, *installationCaptureFixture)
		error  bool
	}{
		{"complete", nil, false},
		{"different nonce", func(t *testing.T, f *installationCaptureFixture) {
			f.changeMetadata(t, "nonce", strings.Repeat("f", 64))
		}, true},
		{"different intent", func(t *testing.T, f *installationCaptureFixture) {
			f.changeMetadata(t, "intentHash", strings.Repeat("e", 64))
		}, true},
		{"different hardware", func(t *testing.T, f *installationCaptureFixture) { f.touch(t, "wrong-hardware") }, true},
		{"hardware changed after process read", func(t *testing.T, f *installationCaptureFixture) { f.touch(t, "identity-changes-after-process") }, true},
		{"different carrier", func(t *testing.T, f *installationCaptureFixture) { f.b.Plan.Device.DebugTarget = "other-carrier" }, true},
		{"missing original intent", func(t *testing.T, f *installationCaptureFixture) { delete(f.records, "phase0.intent"); f.tool(t) }, true},
		{"conflicting not dispatched", func(t *testing.T, f *installationCaptureFixture) {
			addSourceNotDispatched(f.b, f.records, 0, "install", "source_preflight_failed")
			f.tool(t)
		}, true},
		{"missing reservation", func(t *testing.T, f *installationCaptureFixture) {
			if err := os.Remove(f.flag("reserved")); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"different reservation owner", func(t *testing.T, f *installationCaptureFixture) { f.touch(t, "bad-reservation") }, true},
		{"process unavailable", func(t *testing.T, f *installationCaptureFixture) { f.touch(t, "process-unavailable") }, true},
		{"live original producer", func(t *testing.T, f *installationCaptureFixture) { f.touch(t, "live") }, false},
		{"incomplete command", func(t *testing.T, f *installationCaptureFixture) { f.changeDiagnostic(t, "outputComplete", false) }, false},
		{"interrupted command", func(t *testing.T, f *installationCaptureFixture) {
			f.changeDiagnostic(t, "contextError", "context deadline exceeded")
		}, false},
		{"missing original capture", func(t *testing.T, f *installationCaptureFixture) {
			if err := os.Remove(filepath.Join(installationCaptureDirectory(f.b, 0), "command.json")); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"truncated official frame", func(t *testing.T, f *installationCaptureFixture) {
			f.replaceStdout(t, []byte("[Info]App install path:"+f.b.Plan.Artifact+" msg:install bundle successfully. \n"))
		}, false},
		{"unknown BMS result", func(t *testing.T, f *installationCaptureFixture) {
			f.replaceStdout(t, []byte("[Info]App install path:"+f.b.Plan.Artifact+" msg:unknown result. \nAppMod finish\n"))
		}, false},
		{"missing completion field", func(t *testing.T, f *installationCaptureFixture) { f.changeDiagnostic(t, "outputComplete", nil) }, true},
		{"bytes changed", func(t *testing.T, f *installationCaptureFixture) {
			if err := os.WriteFile(filepath.Join(installationCaptureDirectory(f.b, 0), "stdout"), []byte("changed"), 0600); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"artifact changed", func(t *testing.T, f *installationCaptureFixture) {
			if err := os.WriteFile(f.b.Plan.Artifact, []byte("another HAP"), 0600); err != nil {
				t.Fatal(err)
			}
		}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newInstallationCaptureFixture(t)
			f.capture(t, nil)
			if test.mutate != nil {
				test.mutate(t, f)
			}
			s, err := f.p.inspectInstallation(context.Background(), f.b)
			if (err != nil) != test.error {
				t.Fatal("unexpected inspection error", err)
			}
			if test.name == "complete" {
				if s.Outcome != "settled_ok" || !s.ProducerClosed || s.Proof == "" {
					t.Fatal(s)
				}
			} else if s.Outcome != "unknown" || s.Proof != "" || len(s.TerminalReceipt) != 0 || s.MaterialClosed {
				t.Fatal("missing or mismatched fact was accepted", s)
			}
			if _, err := os.Stat(f.flag("install-calls")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("inspection dispatched install", err)
			}
		})
	}
}

func (f *installationCaptureFixture) replaceStdout(t *testing.T, raw []byte) {
	t.Helper()
	f.changeDiagnostic(t, "stdout", base64.StdEncoding.EncodeToString(raw))
	if err := os.WriteFile(filepath.Join(installationCaptureDirectory(f.b, 0), "stdout"), raw, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestHostCaptureAppInspectionUsesOriginalTerminalReceiptAndClosure(t *testing.T) {
	f := newInstallationCaptureFixture(t)
	plan := f.b.Plan
	plan.OwnerKind, plan.OwnerID, plan.SourceID = "management", "management-owner", "original-app-source"
	b, err := plannedInstallSource(plan)
	if err != nil {
		t.Fatal(err)
	}
	b.RootIdentity, b.JobHash = "1:2:2000:2000:700", sourceHash(sourceJob(b))
	f.records = map[string][]byte{
		"job":      sourceJob(b),
		"prepared": []byte("prepared-v1\n" + sourceNonce(b) + "\n" + b.JobHash + "\n" + b.RootIdentity + "\n"),
		"ready":    []byte("ready-v1\n" + sourceNonce(b) + "\n" + b.JobHash + "\n123\n456\n2000\n" + b.RootIdentity + "\n1:3:2000:2000:700\n"),
	}
	s, err := parseInstallationSnapshot(b, f.records)
	if err != nil {
		t.Fatal(err)
	}
	f.b = s.Binding
	addSourceDecision(f.b, f.records, "dispatch")
	addSourcePhase(f.b, f.records, 0, "install", "install bundle successfully.\n")
	delete(f.records, "phase0.result")
	delete(f.records, "phase0.stdout")
	delete(f.records, "phase0.stderr")
	f.tool(t)
	f.capture(t, nil)
	owner := providers.AppInstallationOwner{SourceID: plan.SourceID, OperationID: plan.OwnerID, WorkspaceID: plan.WorkspaceID, RequestHash: plan.RequestHash, Deadline: plan.Deadline}
	original := checkpointForInstallation(owner, f.b)
	request := providers.AppRequest{Action: "install", AppID: plan.AppID, Artifact: plan.Artifact}
	ctx := context.Background()
	inspected, err := f.p.InspectAppInstallation(ctx, plan.Device, request, original)
	if err != nil || !inspected.HasTerminalEvidence() || inspected.MaterialClosed || len(inspected.Evidence["done"]) != 0 {
		t.Fatal("platform-verified original host receipt was not projected to the shared checkpoint", inspected, err)
	}
	raw, err := os.ReadFile(filepath.Join(installationCaptureDirectory(f.b, 0), "command.json"))
	if err != nil || !reflect.DeepEqual(inspected.TerminalReceipt, raw) {
		t.Fatal("not the actual original terminal bytes", err)
	}
	commands := &installationRecordingCommands{owner: owner}
	closed, err := f.p.RetireAppInstallation(ctx, plan.Device, request, original, commands)
	if err != nil || !closed.HasTerminalEvidence() || !closed.MaterialClosed {
		t.Fatal(closed, err)
	}
	if !reflect.DeepEqual(closed.Binding, original.Binding) || len(original.TerminalReceipt) != 0 || original.Outcome != "" {
		t.Fatal("inspection replaced the original source or old outcome")
	}
	if _, err := os.Stat(f.flag("install-calls")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("App recovery dispatched an install", err)
	}
}

func TestInstallationSourceDoneProjectsOnlyActualTerminalBytes(t *testing.T) {
	b, records := sourceFixture(t, "install")
	addSourceDecision(b, records, "dispatch")
	addSourcePhase(b, records, 0, "install", "install bundle successfully.\n")
	addSourceDone(b, records, "dispatch", 1)
	s, err := parseInstallationSnapshot(b, records)
	if err != nil || !reflect.DeepEqual(s.TerminalReceipt, records["done"]) {
		t.Fatal("lost actual source done frame", s, err)
	}
	unknown := map[string][]byte{}
	for k, v := range records {
		unknown[k] = v
	}
	delete(unknown, "done")
	s, err = parseInstallationSnapshot(b, unknown)
	if err != nil || len(s.TerminalReceipt) != 0 || s.Outcome != "unknown" {
		t.Fatal("missing source done acquired default terminal bytes", s, err)
	}
}

// Execute the production read-only shell against real private directories and
// hashes. The fake carrier only maps the fixed device root/tool to this fixture;
// it does not fabricate the command-owner verification result.
func TestInstallationReservationExecutesExactOriginalOwnerChecks(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	for _, mode := range []string{"complete", "missing owner", "owner symlink", "claim symlink", "changed job", "changed intent", "changed claim", "not dispatched", "wrong uid", "wrong root"} {
		t.Run(mode, func(t *testing.T) {
			f := newInstallationCaptureFixture(t)
			root := filepath.Join(t.TempDir(), "original root with spaces")
			claim := filepath.Join(root, "claim")
			owner := filepath.Join(root, "phase0.command-owner")
			worker := filepath.Join(root, "worker")
			for _, directory := range []string{root, claim, owner, worker} {
				if err := os.Mkdir(directory, 0700); err != nil {
					t.Fatal(err)
				}
			}
			identity := func(path string) string {
				info, err := os.Stat(path)
				if err != nil {
					t.Fatal(err)
				}
				s := info.Sys().(*syscall.Stat_t)
				return fmt.Sprintf("%d:%d:%d:%d:%o", s.Dev, s.Ino, s.Uid, s.Gid, info.Mode().Perm())
			}
			b := f.b
			b.RootIdentity = identity(root)
			b.ReadyHash, b.PID, b.Birth, b.UID, b.WorkerIdentity = "", "", "", "", ""
			uid := fmt.Sprint(os.Getuid())
			r := map[string][]byte{
				"job":      sourceJob(b),
				"prepared": []byte("prepared-v1\n" + sourceNonce(b) + "\n" + b.JobHash + "\n" + b.RootIdentity + "\n"),
				"ready":    []byte("ready-v1\n" + sourceNonce(b) + "\n" + b.JobHash + "\n123\n456\n" + uid + "\n" + b.RootIdentity + "\n" + identity(worker) + "\n"),
			}
			s, err := parseInstallationSnapshot(b, r)
			if err != nil {
				t.Fatal(err)
			}
			b = s.Binding
			r["claim/owner"] = []byte("owner-v1\n" + sourceNonce(b) + "\ndispatch\n" + b.ReadyHash + "\n987\n" + b.JobHash + "\n" + b.RootIdentity + "\n" + identity(claim) + "\n")
			r["claim/decision"] = []byte("decision-v1\n" + sourceNonce(b) + "\ndispatch\n" + b.ReadyHash + "\n" + sourceHash(r["claim/owner"]) + "\n" + identity(claim) + "\n")
			r["phase0.intent"] = []byte("intent-v1\n" + sourceNonce(b) + "\n" + b.ReadyHash + "\n" + sourceHash(r["claim/decision"]) + "\n0\ninstall\n")
			s, err = parseInstallationSnapshot(b, r)
			if err != nil {
				t.Fatal(err)
			}
			for name, raw := range r {
				if err := os.WriteFile(filepath.Join(root, name), raw, 0600); err != nil {
					t.Fatal(err)
				}
			}
			switch mode {
			case "missing owner":
				err = os.Remove(owner)
			case "owner symlink":
				err = os.Remove(owner)
				if err == nil {
					err = os.Symlink(worker, owner)
				}
			case "claim symlink":
				err = os.Rename(claim, claim+"-moved")
				if err == nil {
					err = os.Symlink(claim+"-moved", claim)
				}
			case "changed job":
				err = os.WriteFile(filepath.Join(root, "job"), []byte("different job"), 0600)
			case "changed intent":
				err = os.WriteFile(filepath.Join(root, "phase0.intent"), []byte("different intent"), 0600)
			case "changed claim":
				err = os.WriteFile(filepath.Join(root, "claim/owner"), []byte("different claim"), 0600)
			case "not dispatched":
				err = os.WriteFile(filepath.Join(root, "phase0.not-dispatched"), []byte("existing decision"), 0600)
			case "wrong uid":
				s.Binding.UID = "99999"
			case "wrong root":
				s.Binding.RootIdentity = "1:999:2000:2000:700"
			}
			if err != nil {
				t.Fatal(err)
			}
			toybox := filepath.Join(t.TempDir(), "toybox")
			shim := "#!" + python + "\n" + `import sys,os,stat,hashlib
c,*a=sys.argv[1:]
if c=='stat':
 s=os.stat(a[-1]); print(a[1].replace('%d',str(s.st_dev)).replace('%i',str(s.st_ino)).replace('%u',str(s.st_uid)).replace('%g',str(s.st_gid)).replace('%a',oct(stat.S_IMODE(s.st_mode))[2:]))
elif c=='sha256sum': print(hashlib.sha256(open(a[0],'rb').read()).hexdigest()+'  '+a[0])
elif c=='cut': os.execv('/usr/bin/cut',['cut']+a)
else: sys.exit('unexpected fixture tool '+c)
`
			if err := os.WriteFile(toybox, []byte(shim), 0700); err != nil {
				t.Fatal(err)
			}
			carrier := filepath.Join(t.TempDir(), "hdc")
			deviceRoot, _ := json.Marshal(b.Root)
			localRoot, _ := json.Marshal(root)
			localTool, _ := json.Marshal(toybox)
			adapter := "#!" + python + "\nimport sys,os,shlex\na=shlex.split(sys.argv[4]);a[2]=a[2].replace(" + string(deviceRoot) + "," + string(localRoot) + ").replace('/bin/toybox'," + string(localTool) + ")\nos.execv(a[0],a)\n"
			if err := os.WriteFile(carrier, []byte(adapter), 0700); err != nil {
				t.Fatal(err)
			}
			p := New(carrier, nil)
			raw, err := p.inspectInstallationReservation(context.Background(), s, r, 0, sourceHash(r["phase0.intent"]))
			if mode == "complete" {
				if err != nil || !sourceLinesMatch(raw, "command-owner-v1", sourceNonce(b), sourceHash(r["phase0.intent"]), identity(owner)) {
					t.Fatal("original owner verification failed", string(raw), err)
				}
			} else if err == nil || len(raw) != 0 {
				t.Fatal("changed owner was accepted", mode, string(raw), err)
			}
		})
	}
}

func (f *installationCaptureFixture) changeMetadata(t *testing.T, key string, value any) {
	t.Helper()
	path := filepath.Join(installationCaptureDirectory(f.b, 0), "command.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var metadata map[string]any
	if err = json.Unmarshal(raw, &metadata); err != nil {
		t.Fatal(err)
	}
	metadata[key] = value
	raw, err = json.Marshal(metadata)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
}

func (f *installationCaptureFixture) changeDiagnostic(t *testing.T, key string, value any) {
	t.Helper()
	path := filepath.Join(installationCaptureDirectory(f.b, 0), "command.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var metadata map[string]any
	if err = json.Unmarshal(raw, &metadata); err != nil {
		t.Fatal(err)
	}
	d := metadata["harmonyInstallDiagnostics"].(map[string]any)
	if value == nil {
		delete(d, key)
	} else {
		d[key] = value
	}
	f.changeMetadata(t, "harmonyInstallDiagnostics", d)
}
