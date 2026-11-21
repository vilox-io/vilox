package android

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"dev.vilox/engine/internal/providers"
)

// Runs the actual replacement shell transaction through the pinned ADB adapter,
// with isolated am/pm executables. No Android device or system package is used.
func replacementAdapterFixture(t *testing.T) (*Provider, providers.ExecutorReplacementScope, string) {
	t.Helper()
	root := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write("boot", testBoot)
	write("user", "0")
	write("outcome", "Success")
	write("am", `#!/bin/sh
if [ "$1" = get-current-user ]; then cat "$REPLACEMENT_ROOT/user"; exit; fi
printf 'force-stop\n' >> "$REPLACEMENT_ROOT/effects"
`)
	write("pm", `#!/bin/sh
printf 'uninstall\n' >> "$REPLACEMENT_ROOT/effects"
cat "$REPLACEMENT_ROOT/outcome"
if [ "$(cat "$REPLACEMENT_ROOT/outcome")" != Success ]; then exit 1; fi
`)
	tool := androidFakeTool(t, strings.ReplaceAll(`root=FIXTURE_DIRECTORY
export REPLACEMENT_ROOT="$root"
export PATH="$root:$PATH"
if [ "$1" = devices ]; then printf 'List of devices attached\n192.0.2.22:5555 device transport_id:42\n'; exit; fi
[ "$1" = -t ] && [ "$2" = 42 ] || exit 1
if [ "$3" = get-state ]; then printf 'device\n'; exit; fi
[ "$3" = shell ] || exit 1
case "$4" in
 *"'getprop' 'ro.kernel.qemu'"*) printf '0\n';;
 *"'getprop' 'ro.serialno'"*) if [ -f "$root/changed" ]; then printf 'OTHER\n'; else printf 'ANDROID123456\n'; fi;;
 *"'get-current-user'"*) cat "$root/user";;
 *"'/proc/sys/kernel/random/boot_id'"*) cat "$root/boot";;
 umask*)
 printf '%s' "$4" | sed "s|/proc/sys/kernel/random/boot_id|$root/boot|g;s|/data/local/tmp|$root|g" | /bin/sh > "$root/response"
 if [ -f "$root/lost" ]; then exit 1; fi
 cat "$root/response";;
 *"'cat' '/data/local/tmp/vilox-executor-replacement-"*)
 printf '%s' "$4" | sed "s|/data/local/tmp|$root|g" | /bin/sh;;
 *) exit 19;;
esac
`, "FIXTURE_DIRECTORY", shellWord(root)))
	p := New(tool, providers.NewRegistry())
	r, _, _ := processPreparation()
	scope, err := p.PlanExecutorReplacement(context.Background(), r, "replace-owned")
	if err != nil {
		t.Fatal(err)
	}
	return p, scope, root
}
func TestExecutorReplacementOfficialTerminalAndAbsentAreDistinct(t *testing.T) {
	for _, absent := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "already-absent"}[absent], func(t *testing.T) {
			p, s, root := replacementAdapterFixture(t)
			if absent {
				os.WriteFile(filepath.Join(root, "outcome"), []byte("Failure [not installed for 0]"), 0600)
			}
			r, err := p.RetireExecutor(context.Background(), s)
			if err != nil || !r.Terminal || r.ErrorCode != "" {
				t.Fatal(r, err)
			}
			want := "uninstalled"
			if absent {
				want = "already_absent"
			}
			if !strings.Contains(r.Proof, ":"+want+":") {
				t.Fatal(r)
			}
			again, err := p.InspectExecutorRetirement(context.Background(), s)
			if err != nil || !reflect.DeepEqual(again, r) {
				t.Fatal(again, err)
			}
			_, err = p.RetireExecutor(context.Background(), s)
			if err == nil {
				t.Fatal("same remote transaction replayed")
			}
			effects, _ := os.ReadFile(filepath.Join(root, "effects"))
			if string(effects) != "force-stop\nuninstall\n" {
				t.Fatal(string(effects))
			}
		})
	}
}
func TestExecutorReplacementLostReceiptOnlyReadsOriginalJob(t *testing.T) {
	p, s, root := replacementAdapterFixture(t)
	os.WriteFile(filepath.Join(root, "lost"), nil, 0600)
	if _, err := p.RetireExecutor(context.Background(), s); err == nil {
		t.Fatal("lost response hidden")
	}
	for i := 0; i < 3; i++ {
		r, err := p.InspectExecutorRetirement(context.Background(), s)
		if err != nil || !r.Terminal || r.Proof == "" {
			t.Fatal(r, err)
		}
	}
	effects, _ := os.ReadFile(filepath.Join(root, "effects"))
	if string(effects) != "force-stop\nuninstall\n" {
		t.Fatal(string(effects))
	}
}
func TestExecutorReplacementChangedHardwareBootOrUserDispatchesNothing(t *testing.T) {
	for _, change := range []string{"changed", "boot", "user"} {
		t.Run(change, func(t *testing.T) {
			p, s, root := replacementAdapterFixture(t)
			value := ""
			if change == "boot" {
				value = nextBoot
			}
			if change == "user" {
				value = "10"
			}
			os.WriteFile(filepath.Join(root, change), []byte(value), 0600)
			if _, err := p.RetireExecutor(context.Background(), s); err == nil {
				t.Fatal("changed scope accepted")
			}
			if raw, _ := os.ReadFile(filepath.Join(root, "effects")); len(raw) != 0 {
				t.Fatal(string(raw))
			}
		})
	}
}
func TestExecutorReplacementReceiptRejectsForeignOwnerAndNonterminalOutput(t *testing.T) {
	_, s, _ := replacementAdapterFixture(t)
	for _, out := range []string{"Failure [not installed for 10]", "Success-ish", "Failure [DELETE_FAILED_INTERNAL_ERROR]"} {
		raw, _ := json.Marshal(replacementReceipt{Owner: replacementDigest(s), UninstallExit: 1, UninstallOutput: base64.StdEncoding.EncodeToString([]byte(out))})
		r, err := parseReplacementReceipt(raw, s)
		if err != nil || r.Proof != "" || r.ErrorCode == "" {
			t.Fatal(r, err)
		}
	}
	raw, _ := json.Marshal(replacementReceipt{Owner: "other-owner", UninstallOutput: base64.StdEncoding.EncodeToString([]byte("Success"))})
	if _, err := parseReplacementReceipt(raw, s); err == nil {
		t.Fatal("foreign receipt accepted")
	}
}
