package harmony

import (
	"context"
	"strings"
	"testing"
)

func TestInstallationInspectionUsesFrozenSourceJob(t *testing.T) {
	b, records := sourceFixture(t, "install")
	b.ScriptHash = strings.Repeat("d", 64)
	oldJob := b.JobHash
	records["job"] = sourceJob(b)
	b.JobHash = sourceHash(records["job"])
	for _, name := range []string{"prepared", "ready"} {
		records[name] = []byte(strings.ReplaceAll(string(records[name]), oldJob, b.JobHash))
	}
	b.ReadyHash = sourceHash(records["ready"])
	oldScript := b.ScriptHash
	b.ScriptHash = "" // A checkpoint before launcher metadata was read back.
	marker := "\n__VILOX_INSTALL_SOURCE_EXIT__0\n"
	identity := strings.TrimPrefix(b.Plan.Device.PlatformIdentityRef, "harmony:")
	script := "case \"$3\" in shell) case \"$4\" in\n" +
		"\"'bm' 'get' '--udid'\") printf '%s\\n' " + word(identity) + ";;\n" +
		"*\"root=\"*) printf %s " + word("directory "+b.RootIdentity+"\n"+string(records["job"])+marker) + ";;\n" +
		"*inspect*) case \"$4\" in *" + oldScript + "*) printf %s " + word(encodedSourceRecords(records)+marker) + ";; *) exit 93;; esac;;\n" +
		"*) exit 91;;\nesac;;\n*) exit 92;;\nesac\n"
	p := New(fakeTool(t, script), nil)
	s, err := p.inspectInstallation(context.Background(), b)
	if err != nil || s.Binding.ScriptHash != oldScript || s.Binding.JobHash != b.JobHash || s.Outcome != "unknown" || s.ProducerClosed {
		t.Fatal("inspection replaced the original source with the new embedded script", s, err)
	}
	changed := b
	changed.ScriptHash = sourceHash([]byte(installationScript))
	if _, err = parseInstallationSnapshot(changed, records); err == nil {
		t.Fatal("a different script was accepted against the frozen binding")
	}
	changed = b
	changed.JobHash = strings.Repeat("e", 64)
	if _, err = parseInstallationSnapshot(changed, records); err == nil {
		t.Fatal("changed immutable job accepted")
	}
}

func TestPreparedInstallationRetirementRequiresUnstartedWorker(t *testing.T) {
	for _, workerStarted := range []bool{false, true} {
		t.Run(map[bool]string{false: "never started", true: "worker appeared"}[workerStarted], func(t *testing.T) {
			b, records := sourceFixture(t, "install")
			delete(records, "ready")
			b.Stage, b.ReadyHash, b.WorkerIdentity, b.PID, b.Birth, b.UID = "start_submitted", "", "", "", "", ""
			addSourceDecision(b, records, "retire")
			marker := "\n__VILOX_INSTALL_SOURCE_EXIT__0\n"
			identity := strings.TrimPrefix(b.Plan.Device.PlatformIdentityRef, "harmony:")
			closure := "gate-closed-before-ready\n" + b.RootIdentity + "\n1:4:2000:2000:700\n" + marker
			if workerStarted {
				closure = "\n__VILOX_INSTALL_SOURCE_EXIT__1\n"
			}
			script := "case \"$3\" in shell) case \"$4\" in\n" +
				"\"'bm' 'get' '--udid'\") printf '%s\\n' " + word(identity) + ";;\n" +
				"*inspect*) printf %s " + word(encodedSourceRecords(records)+marker) + ";;\n" +
				"*gate-closed-before-ready*) printf %s " + word(closure) + ";;\n" +
				"*) exit 91;;\nesac;;\n*) exit 92;;\nesac\n"
			p := New(fakeTool(t, script), nil)
			s, err := p.inspectInstallation(context.Background(), b)
			if workerStarted {
				if err == nil || s.ProducerClosed || s.Proof != "" {
					t.Fatal("started worker treated as absent", s, err)
				}
				return
			}
			if err != nil || !s.ProducerClosed || s.Outcome != "retired_before_effect" || !strings.HasSuffix(s.Proof, ":before-ready") {
				t.Fatal(s, err)
			}
			if s.Evidence["ready"] != nil || s.Evidence["done"] != nil || len(s.Phases) != 0 {
				t.Fatal("retirement fabricated worker or installation result", s)
			}
			b.ReadyHash, b.PID, b.Birth, b.UID, b.WorkerIdentity = "", "", "", "", ""
			delete(records, "claim/owner")
			delete(records, "claim/decision")
			if _, err = parseInstallationSnapshot(b, records); !incompleteInstallation(err) {
				t.Fatal("unclaimed source without a worker became terminal", err)
			}
		})
	}
}
