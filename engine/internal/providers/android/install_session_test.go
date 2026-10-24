package android

import (
	"context"
	"dev.vilox/engine/internal/providers"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSessionClosureRequiresExactFinalHistory(t *testing.T) {
	good := "Active install sessions:\n  \nHistorical install sessions:\n  Session 123:\n    mDestroyed=true mFinalStatus=1 mFinalMessage=null\n  Session 124:\n    mDestroyed=false mFinalStatus=0 mFinalMessage=null\n"
	if p, e := finalizedInstallSession(good, "123"); e != nil || p != "package-installer-final:123:1" {
		t.Fatal(p, e)
	}
	for _, id := range []string{"12", "124", "999"} {
		if _, e := finalizedInstallSession(good, id); e == nil {
			t.Fatal("absence or pending result treated as completion", id)
		}
	}
	activeOnly := "Active install sessions:\n  Session 123:\n    mDestroyed=true mFinalStatus=1 mFinalMessage=null\nHistorical install sessions:\n"
	if _, e := finalizedInstallSession(activeOnly, "123"); e == nil {
		t.Fatal("active session used as final history")
	}
	wrapped := "Historical install sessions:\n  Session 123:\n    mDestro\n  yed=true mFinalSta\n  tus=-115 mFinalMessage=abandoned\n"
	if _, e := finalizedInstallSession(wrapped, "123"); e != nil {
		t.Fatal(e)
	}
	for _, duplicate := range []string{
		"  Session 123:\n    mDestroyed=false mFinalStatus=0 mFinalMessage=null\n",
		"  Session 123:\n    mDestroyed=true mFinalStatus=1 mFinalMessage=null\n",
	} {
		if proof, err := finalizedInstallSession(good+duplicate, "123"); err == nil || proof != "" {
			t.Fatal("duplicate session history selected its first match", proof, err)
		}
	}
}

func TestAbandonAcknowledgementRequiresActualSessionRetirement(t *testing.T) {
	final := "Historical install sessions:\n  Session 73:\n    mDestroyed=true mFinalStatus=-115 mFinalMessage=abandoned\n"
	pending := "Active install sessions:\n  Session 73:\n    mDestroyed=false mFinalStatus=0 mFinalMessage=null\nHistorical install sessions:\n"
	for _, sample := range []struct {
		name, before, after string
		closed, abandon     bool
	}{
		{name: "already final", before: final, closed: true},
		{name: "accepted but still active", before: pending, after: pending, abandon: true},
		{name: "accepted and finalized", before: pending, after: final, closed: true, abandon: true},
		{name: "missing is not final", before: pending, after: "Historical install sessions:\n", abandon: true},
		{name: "other session finalized", before: pending, after: strings.ReplaceAll(final, "Session 73:", "Session 74:"), abandon: true},
		{name: "destroyed with pending status", before: pending, after: strings.ReplaceAll(final, "mFinalStatus=-115", "mFinalStatus=0"), abandon: true},
		{name: "nonterminal with status", before: pending, after: strings.ReplaceAll(final, "mDestroyed=true", "mDestroyed=false"), abandon: true},
	} {
		t.Run(sample.name, func(t *testing.T) {
			f := newPreparationFixture(t)
			for i, step := range f.record.Steps {
				if step.Kind == "configure" || step.Kind == "install_create" {
					f.execute(t, i)
				}
			}
			f.record.BindingProof["installSessionId"] = "73"
			for name, value := range map[string]string{"session-history": sample.before, "abandoned-history": sample.after} {
				if err := os.WriteFile(filepath.Join(f.root, name), []byte(value), 0600); err != nil {
					t.Fatal(err)
				}
			}
			proof, err := f.provider.closeInstallSession(context.Background(), f.record)
			if sample.closed {
				if err != nil || proof != "package-installer-final:73:-115" {
					t.Fatal("actual finalized session was not recognized", proof, err)
				}
			} else if err == nil || proof != "" {
				t.Fatal("abandon acceptance became a retirement receipt", proof, err)
			}
			mutations := strings.Count(f.read(t, "effects"), "abandon\n")
			if mutations != 0 && !sample.abandon || mutations != 1 && sample.abandon {
				t.Fatal("missing or replayed abandon request", mutations)
			}
			commands := f.read(t, "commands")
			for _, line := range strings.Split(strings.TrimSpace(commands), "\n") {
				if strings.Contains(line, "install-abandon") && !strings.HasSuffix(line, "'73'") {
					t.Fatal("closure selected an unowned session", line)
				}
			}
		})
	}
}

func TestInstallCommitPreservesExplicitPackageManagerRefusal(t *testing.T) {
	refusal := "Failure [INSTALL_FAILED_VERSION_DOWNGRADE: Downgrade detected]\n"
	for _, sample := range []struct {
		name  string
		out   []byte
		err   error
		known bool
	}{
		{name: "success-exit refusal", out: []byte(refusal), known: true},
		{name: "nonzero-exit stdout", err: &providers.CommandError{ExitCode: 1, Stdout: []byte(refusal), OutputComplete: true}, known: true},
		{name: "nonzero-exit stderr", err: &providers.CommandError{ExitCode: 1, Stderr: []byte(refusal), OutputComplete: true}, known: true},
		{name: "truncated", err: &providers.CommandError{ExitCode: 1, Stdout: []byte(refusal)}},
		{name: "interrupted", err: &providers.CommandError{ExitCode: 1, Stdout: []byte(refusal), OutputComplete: true, ContextErr: context.Canceled}},
		{name: "conflicting-output", out: []byte(refusal + "Success\n")},
		{name: "unrecognized", out: []byte("failure maybe still running")},
	} {
		t.Run(sample.name, func(t *testing.T) {
			result, err := installCommitFailure(sample.out, sample.err)
			var failure *providers.PrepareError
			if !errors.As(err, &failure) || failure.BeforeEffect || failure.Cause != sample.err {
				t.Fatal("dispatch failure lost its cause or was marked before effect", err)
			}
			if sample.known {
				if failure.Code != "ANDROID_INSTALL_FAILED_VERSION_DOWNGRADE" || result.Binding["installCommitFailure"] != "INSTALL_FAILED_VERSION_DOWNGRADE" {
					t.Fatal(result, err)
				}
			} else if failure.Code != "ANDROID_INSTALL_SESSION_COMMIT_UNCONFIRMED" || len(result.Binding) != 0 {
				t.Fatal("unconfirmed output became a system refusal", result, err)
			}
		})
	}
}

func TestFinalInstallHistoryAfterUSBReenumerationDoesNotAdoptMutationAuthority(t *testing.T) {
	for _, state := range []string{"final", "pending", "other session", "other hardware", "other boot", "other user", "boot changes during read", "user changes during read"} {
		t.Run(state, func(t *testing.T) {
			r, _, _ := processPreparation()
			delete(r.BindingProof, "installCommitReceipt")
			root := t.TempDir()
			log, read := filepath.Join(root, "commands"), filepath.Join(root, "read")
			serial, boot, user, session, status := testSerial, testBoot, "0", "42", "1"
			switch state {
			case "pending":
				status = "0"
			case "other session":
				session = "43"
			case "other hardware":
				serial = "OTHER_DEVICE"
			case "other boot":
				boot = nextBoot
			case "other user":
				user = "10"
			}
			changeBoot, changeUser := "", ""
			if state == "boot changes during read" {
				changeBoot = "if [ -f " + shellWord(read) + " ]; then printf '" + nextBoot + "\\n'; exit; fi; "
			}
			if state == "user changes during read" {
				changeUser = "if [ -f " + shellWord(read) + " ]; then printf '10\\n'; exit; fi; "
			}
			body := "printf '%s\\n' \"$*\" >> " + shellWord(log) + "\n" +
				"if [ \"$1\" = devices ]; then printf 'List of devices attached\\n192.0.2.22:5555 device transport_id:99\\n'; exit; fi\n" +
				"[ \"$1\" = -t ] && [ \"$2\" = 99 ] || exit 12\n" +
				"case \"$4\" in\n" +
				" *\"'getprop' 'ro.kernel.qemu'\"*) printf '0\\n';;\n" +
				" *\"'getprop' 'ro.serialno'\"*) printf '" + serial + "\\n';;\n" +
				" *\"'/proc/sys/kernel/random/boot_id'\"*) " + changeBoot + "printf '" + boot + "\\n';;\n" +
				" *\"'get-current-user'\"*) " + changeUser + "printf '" + user + "\\n';;\n" +
				" *\"'dumpsys' 'package' 'installs'\"*) touch " + shellWord(read) + "; printf 'Historical install sessions:\\n  Session " + session + ":\\n    mDestroyed=true mFinalStatus=" + status + " mFinalMessage=Session installed\\n';;\n" +
				" *) exit 13;;\nesac\n"
			proof, err := New(androidFakeTool(t, body), nil).closeInstallSession(context.Background(), r)
			if state == "final" {
				if err != nil || proof != "package-installer-final:42:1" {
					t.Fatal("finalized original session was not observed", proof, err)
				}
			} else if err == nil || proof != "" {
				t.Fatal("unconfirmed original installation was closed", proof, err)
			}
			commands, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			for _, mutation := range []string{"install-abandon", "install-create", "install-commit", "force-stop", "instrument", "content", "forward"} {
				if strings.Contains(string(commands), mutation) {
					t.Fatal("new carrier inherited mutation authority", mutation, string(commands))
				}
			}
			if providers.BindingString(r, "androidTransportId") != "42" {
				t.Fatal("historical transport binding was rewritten")
			}
		})
	}
}
