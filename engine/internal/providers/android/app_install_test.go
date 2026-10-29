package android

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"dev.vilox/engine/internal/providers"
)

type appInstallRecorder struct {
	appCommandsTest
	root        string
	transaction map[string]string
	err         error
}

func (r *appInstallRecorder) Transaction(kind string, transaction map[string]string) error {
	if kind == "android-device-context" {
		if transaction["hardware"] != "android:"+testSerial || transaction["userId"] != "0" || transaction["boot"] != testBoot {
			return errors.New("APP_CONTEXT_UNCONFIRMED")
		}
		return nil
	}
	if r.err != nil {
		return r.err
	}
	if kind != "android-package-installer" || r.transaction != nil {
		return errors.New("UNEXPECTED_TRANSACTION")
	}
	r.transaction = transaction
	return os.WriteFile(filepath.Join(r.root, "recorded"), []byte(transaction["sessionId"]), 0600)
}

// These are real child processes exercising the official-tool text/stream
// boundary, not a device acceptance or a replacement for appsource journaling.
func appInstallFixture(t *testing.T, mode string) (*Provider, string, *appInstallRecorder) {
	t.Helper()
	artifact := lifecycleAPK(t, "dev.vilox.fixture")
	aapt := filepath.Join(os.Getenv("ANDROID_HOME"), "build-tools", "35.0.0", "aapt2")
	if err := os.WriteFile(aapt, []byte("#!/bin/sh\nprintf '%s\\n' \"package: name='dev.vilox.fixture'\" \"minSdkVersion:'30'\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	body := "root=" + shellWord(root) + "\nmode=" + shellWord(mode) + `
printf '%s\n' "$*" >> "$root/calls"
if [ "$1" = devices ]; then printf 'List of devices attached\n192.0.2.44:5555 device transport_id:42\n'; exit; fi
if [ "$1" = -t ]; then [ "$2" = 42 ] || exit 21; elif [ "$1" = -s ]; then [ "$2" = 192.0.2.44:5555 ] || exit 22; else exit 23; fi
[ "$3" = shell ] || exit 24
case "$4" in
 *"'ro.kernel.qemu'"*) printf '0\n';;
 *"'ro.serialno'"*) if [ -f "$root/serial" ]; then cat "$root/serial"; else printf '` + testSerial + `\n'; fi;;
 *"'ro.build.version.sdk'"*) printf '35\n';;
 *"'/proc/sys/kernel/random/boot_id'"*) if [ -f "$root/boot" ]; then cat "$root/boot"; else printf '` + testBoot + `\n'; fi;;
 *"'am' 'get-current-user'"*) if [ -f "$root/user" ]; then cat "$root/user"; else printf '0\n'; fi;;
 *"'pm' 'install-create'"*) printf 'create\n' >> "$root/effects"; printf 'Success: created install session [73]\n'; if [ "$mode" = duplicate ]; then printf 'Success: created install session [74]\n'; fi;;
 *"'pm' 'install-write'"*) [ "$(cat "$root/recorded")" = 73 ] || exit 25; cat > "$root/stream"; printf 'write\n' >> "$root/effects"; printf 'Success: streamed\n';;
 *"'pm' 'install-commit'"*) printf 'commit\n' >> "$root/effects"; case "$mode" in refused*) printf 'Failure [INSTALL_FAILED_TEST_ONLY: exact callback]\n';; *) printf 'Success\n';; esac;;
 *"'pm' 'install-abandon'"*) printf 'abandon\n' >> "$root/effects"; touch "$root/abandoned"; printf 'Success\n';;
 *"'dumpsys' 'package' 'installs'"*)
   if [ -f "$root/history" ]; then
     cat "$root/history"
     for field in serial boot user; do
       if [ -f "$root/after-read-$field" ]; then cp "$root/after-read-$field" "$root/$field"; fi
     done
     exit
   fi
   printf 'Historical install sessions:\n  Session 73:\n'
   case "$mode" in final|refused-final) printf '    mDestroyed=true mFinalStatus=-115\n';; after-abandon) if [ -f "$root/abandoned" ]; then printf '    mDestroyed=true mFinalStatus=-115\n'; else printf '    mDestroyed=false mFinalStatus=0\n'; fi;; *) printf '    mDestroyed=false mFinalStatus=0\n';; esac;;
 *) exit 26;;
esac
`
	return New(androidFakeTool(t, body), nil), artifact, &appInstallRecorder{root: root}
}

func TestGenericAppInstallRecordsExactSessionBeforeStreamingAndCommitsOnce(t *testing.T) {
	p, artifact, recorder := appInstallFixture(t, "success")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	proof, err := p.ExecuteApp(ctx, lifecycleDevice(), providers.AppRequest{Action: "install", AppID: "dev.vilox.fixture", Artifact: artifact}, recorder)
	if err != nil || !strings.HasPrefix(proof, "package-session-commit:73:") {
		t.Fatal(proof, err)
	}
	want := map[string]string{"sessionId": "73", "userId": "0", "transportId": "42", "hardware": "android:" + testSerial, "boot": testBoot}
	if !reflect.DeepEqual(recorder.transaction, want) {
		t.Fatal(recorder.transaction)
	}
	stream, _ := os.ReadFile(filepath.Join(recorder.root, "stream"))
	effects, _ := os.ReadFile(filepath.Join(recorder.root, "effects"))
	if string(stream) != "isolated frozen APK" || string(effects) != "create\nwrite\ncommit\n" {
		t.Fatal(string(stream), string(effects))
	}
}

func TestGenericAppInstallNeverWritesAfterAmbiguousSessionOrFailedJournal(t *testing.T) {
	for _, mode := range []string{"duplicate", "journal-failure"} {
		t.Run(mode, func(t *testing.T) {
			p, artifact, recorder := appInstallFixture(t, mode)
			if mode == "journal-failure" {
				recorder.err = errors.New("JOURNAL_WRITE_FAILED")
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			defer cancel()
			proof, err := p.ExecuteApp(ctx, lifecycleDevice(), providers.AppRequest{Action: "install", AppID: "dev.vilox.fixture", Artifact: artifact}, recorder)
			if err == nil || proof != "" {
				t.Fatal(proof, err)
			}
			effects, _ := os.ReadFile(filepath.Join(recorder.root, "effects"))
			if string(effects) != "create\n" {
				t.Fatal("unrecorded session consumed APK", string(effects))
			}
		})
	}
}

func appTransactionFixture() map[string]string {
	return map[string]string{"sessionId": "73", "userId": "0", "transportId": "42", "hardware": "android:" + testSerial, "boot": testBoot}
}

func TestGenericAppRetirementNeedsExactFinalHistoryAfterAcknowledgement(t *testing.T) {
	for _, mode := range []string{"pending", "final", "after-abandon"} {
		t.Run(mode, func(t *testing.T) {
			p, _, recorder := appInstallFixture(t, mode)
			proof, err := p.RetireAppTransaction(context.Background(), lifecycleDevice(), providers.AppRequest{Action: "install", AppID: "dev.vilox.fixture"}, appTransactionFixture(), recorder)
			if mode == "pending" {
				if err == nil || proof != "" {
					t.Fatal("abandon acknowledgement counted as finality", proof, err)
				}
			} else if err != nil || proof != "package-installer-final:73:-115" {
				t.Fatal(proof, err)
			}
			effects, _ := os.ReadFile(filepath.Join(recorder.root, "effects"))
			want := "abandon\n"
			if mode == "final" {
				want = ""
			}
			if string(effects) != want {
				t.Fatal("retirement dispatched wrong/repeated mutation", string(effects))
			}
		})
	}
}

func TestGenericAppRetirementRefusesChangedBindingBeforeMutation(t *testing.T) {
	for key, value := range map[string]string{"hardware": "android:OTHER", "boot": nextBoot, "transportId": "0", "userId": "10", "sessionId": "0"} {
		t.Run(key, func(t *testing.T) {
			p, _, recorder := appInstallFixture(t, "final")
			transaction := appTransactionFixture()
			transaction[key] = value
			if proof, err := p.RetireAppTransaction(context.Background(), lifecycleDevice(), providers.AppRequest{Action: "install", AppID: "dev.vilox.fixture"}, transaction, recorder); err == nil || proof != "" {
				t.Fatal(proof, err)
			}
			if raw, _ := os.ReadFile(filepath.Join(recorder.root, "effects")); len(raw) != 0 {
				t.Fatal("changed identity mutated", string(raw))
			}
		})
	}
}

func TestGenericAppRetirementPinsReconnectedCarrierWithoutRebindingOriginal(t *testing.T) {
	p, _, recorder := appInstallFixture(t, "after-abandon")
	transaction := appTransactionFixture()
	transaction["transportId"] = "41"
	original := appTransactionFixture()
	original["transportId"] = "41"
	proof, err := p.RetireAppTransaction(context.Background(), lifecycleDevice(), providers.AppRequest{Action: "install", AppID: "dev.vilox.fixture"}, transaction, recorder)
	if err != nil || proof != "package-installer-final:73:-115" {
		t.Fatal(proof, err)
	}
	if !reflect.DeepEqual(original, transaction) || !reflect.DeepEqual(original, recorder.transaction) {
		t.Fatal("retirement rewrote original transaction", transaction, recorder.transaction)
	}
	effects, _ := os.ReadFile(filepath.Join(recorder.root, "effects"))
	calls, _ := os.ReadFile(filepath.Join(recorder.root, "calls"))
	if string(effects) != "abandon\n" || !strings.Contains(string(calls), "-t 42 shell 'pm' 'install-abandon' '73'") {
		t.Fatal("retirement resumed installation or used old carrier", string(effects), string(calls))
	}
}

func TestGenericAppRetirementRefusesIdentityChangeDuringInspection(t *testing.T) {
	for field, value := range map[string]string{"serial": "OTHER", "boot": nextBoot, "user": "10"} {
		t.Run(field, func(t *testing.T) {
			p, _, recorder := appInstallFixture(t, "after-abandon")
			if err := os.WriteFile(filepath.Join(recorder.root, "history"), []byte("Active install sessions:\n  Session 73:\n"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(recorder.root, "after-read-"+field), []byte(value), 0600); err != nil {
				t.Fatal(err)
			}
			proof, err := p.RetireAppTransaction(context.Background(), lifecycleDevice(), providers.AppRequest{Action: "install", AppID: "dev.vilox.fixture"}, appTransactionFixture(), recorder)
			if err == nil || proof != "" {
				t.Fatal("changed identity admitted retirement", proof, err)
			}
			if effects, _ := os.ReadFile(filepath.Join(recorder.root, "effects")); len(effects) != 0 {
				t.Fatal("changed identity dispatched abandon", string(effects))
			}
		})
	}
}

func TestGenericAppInspectionReadsFinalHistoryWithoutAdoptingChangedTransport(t *testing.T) {
	final := "Historical install sessions:\n  Session 73:\n    mDestroyed=true mFinalStatus=1 mFinalMessage=Session installed\n"
	for _, mode := range []string{"final", "pending", "other-session", "duplicate", "missing-status", "hardware", "boot", "user", "hardware-during-read", "boot-during-read", "user-during-read"} {
		t.Run(mode, func(t *testing.T) {
			p, _, recorder := appInstallFixture(t, "final")
			history := final
			fields := map[string]string{}
			switch mode {
			case "pending":
				history = strings.ReplaceAll(final, "mFinalStatus=1", "mFinalStatus=0")
			case "other-session":
				history = strings.ReplaceAll(final, "Session 73:", "Session 74:")
			case "duplicate":
				history += strings.TrimPrefix(final, "Historical install sessions:\n")
			case "missing-status":
				history = "Historical install sessions:\n  Session 73:\n    mDestroyed=true\n"
			case "hardware":
				fields["serial"] = "OTHER"
			case "boot":
				fields["boot"] = nextBoot
			case "user":
				fields["user"] = "10"
			case "hardware-during-read":
				fields["after-read-serial"] = "OTHER"
			case "boot-during-read":
				fields["after-read-boot"] = nextBoot
			case "user-during-read":
				fields["after-read-user"] = "10"
			}
			fields["history"] = history
			for name, value := range fields {
				if err := os.WriteFile(filepath.Join(recorder.root, name), []byte(value), 0600); err != nil {
					t.Fatal(err)
				}
			}
			transaction := appTransactionFixture()
			transaction["transportId"] = "41" // original carrier has retired; current is 42
			original := make(map[string]string, len(transaction))
			for key, value := range transaction {
				original[key] = value
			}
			request := providers.AppRequest{Action: "install", AppID: "dev.vilox.fixture"}
			proof, err := p.InspectAppTransaction(context.Background(), lifecycleDevice(), request, transaction)
			if mode == "final" {
				if err != nil || proof != "package-installer-final:73:1" {
					t.Fatal(proof, err)
				}
			} else if err == nil || proof != "" {
				t.Fatal("unconfirmed history was accepted", proof, err)
			}
			if raw, _ := os.ReadFile(filepath.Join(recorder.root, "effects")); len(raw) != 0 || recorder.transaction != nil || !reflect.DeepEqual(original, transaction) {
				t.Fatal("inspection mutated or rebound the original transaction", string(raw), transaction)
			}
		})
	}
}

func TestGenericAppCommitRefusalIsTerminalOnlyWithExactFinalHistory(t *testing.T) {
	for _, mode := range []string{"refused-pending", "refused-final"} {
		t.Run(mode, func(t *testing.T) {
			p, artifact, recorder := appInstallFixture(t, mode)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			defer cancel()
			_, err := p.ExecuteApp(ctx, lifecycleDevice(), providers.AppRequest{Action: "install", AppID: "dev.vilox.fixture", Artifact: artifact}, recorder)
			var terminal *providers.AppTerminalError
			if errors.As(err, &terminal) != (mode == "refused-final") {
				t.Fatal(err)
			}
			if terminal != nil && terminal.Proof != "package-installer-final:73:-115:INSTALL_FAILED_TEST_ONLY" {
				t.Fatal(terminal)
			}
		})
	}
}
