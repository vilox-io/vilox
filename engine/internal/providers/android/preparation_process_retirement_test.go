package android

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

type nativeRetirementFixture struct {
	cleanupTransportFixture
}

func newNativeRetirementFixture(t *testing.T) nativeRetirementFixture {
	t.Helper()
	f := newCleanupTransportFixture(t)
	f.record.BindingProof["androidNativeBootIdentity"] = testBoot
	f.record.StudioInstance = "original-studio"
	f.record.Resources = []contracts.ResourceClosure{{Kind: "native_launcher", ResourceID: f.record.PreparationID + ":native_launcher", OwnerScope: "studio",
		OwnerID: f.record.PreparationID, DeviceID: f.record.DeviceID, Status: "closed", ProofRef: "host-launcher-inventory-closed:" + f.record.PreparationID}}
	f.provider.Registry = providers.NewRegistry()
	f.provider.Registry.Root = filepath.Join(f.root, "state")
	dir := filepath.Dir(f.provider.nativeReceiptPath(f.record, "intent"))
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := writeNativeReceipt(f.provider.nativeReceiptPath(f.record, "intent"), nativeOwner(f.record)); err != nil {
		t.Fatal(err)
	}
	f.write(t, "processes", "UID PID NAME\n0 1 init\n2000 100 adbd\n")
	tool, err := os.ReadFile(f.provider.Tool)
	if err != nil {
		t.Fatal(err)
	}
	patched := strings.Replace(string(tool), "[ \"$3\" = shell ] || exit 14\ncase \"$4\" in", `[ "$3" = shell ] || exit 14
case "$4" in
 *"'ps' '-A' '-o' 'UID,PID,NAME'"*)
  cat "$root/processes"
  if [ -f "$root/reboot-during-inventory" ]; then printf '654b2e40-d280-4cca-834e-bb9e10fef003' > "$root/boot"; fi
  if [ -f "$root/user-during-inventory" ]; then printf '1' > "$root/user"; fi;;
`, 1)
	if err := os.WriteFile(f.provider.Tool, []byte(patched), 0700); err != nil {
		t.Fatal(err)
	}
	return nativeRetirementFixture{f}
}

func (f nativeRetirementFixture) terminal(t *testing.T, mutate func(*nativeProcessTerminal)) {
	t.Helper()
	terminal := nativeProcessTerminal{Owner: nativeOwner(f.record), At: time.Now().UTC().Format(time.RFC3339Nano), HostExited: true,
		ExitCode: 0, InstrumentationFinished: true, ResultCode: -1, UID: "10123"}
	if mutate != nil {
		mutate(&terminal)
	}
	if err := writeNativeReceipt(f.provider.nativeReceiptPath(f.record, "terminal"), terminal); err != nil {
		t.Fatal(err)
	}
}

func TestNativeRetirementDoesNotRequireCurrentAPKOrRestartAnAbsentProvider(t *testing.T) {
	for _, mode := range []string{"boot-ended", "watcher-finished", "different-uid-now-running"} {
		t.Run(mode, func(t *testing.T) {
			f := newNativeRetirementFixture(t)
			f.write(t, "hash", strings.Repeat("d", 64))
			f.write(t, "bootstrap-unreadable", "")
			if mode == "boot-ended" {
				f.write(t, "boot", nextBoot)
			} else {
				f.terminal(t, nil)
			}
			if mode == "different-uid-now-running" {
				f.write(t, "processes", "UID PID NAME\n0 1 init\n10124 77 dev.vilox.mobile\n")
			}
			before, _ := json.Marshal(f.record)
			proof, err := f.provider.ClosePreparationResourceVia(context.Background(), f.record, f.resource, f.carrier)
			if err != nil || proof == "" {
				t.Fatal(proof, err, f.read(t, "commands"))
			}
			after, _ := json.Marshal(f.record)
			commands := f.read(t, "commands")
			if string(before) != string(after) || f.read(t, "effects") != "" || strings.Contains(commands, "'pm' 'path'") || strings.Contains(commands, "'content'") || strings.Contains(commands, "'force-stop'") {
				t.Fatal("retirement mutated a device or reinterpreted the original owner", commands)
			}
		})
	}
}

func TestNativeRetirementRejectsIncompleteAndForeignFactsWithoutEffects(t *testing.T) {
	for _, mode := range []string{"old-record", "no-intent", "foreign-intent", "launcher-active", "foreign-launcher", "no-terminal", "host-exit-only", "foreign-terminal", "invalid-terminal", "missing-uid", "foreign-user-uid", "uid-child-renamed", "uid-still-present", "empty-inventory", "truncated-inventory", "duplicate-pid", "no-init", "hardware", "user", "boot-during-inventory", "user-during-inventory"} {
		t.Run(mode, func(t *testing.T) {
			f := newNativeRetirementFixture(t)
			f.write(t, "hash", strings.Repeat("d", 64))
			f.terminal(t, nil)
			switch mode {
			case "old-record":
				delete(f.record.BindingProof, "androidNativeBootIdentity")
				f.write(t, "boot", nextBoot)
			case "no-intent":
				_ = os.Remove(f.provider.nativeReceiptPath(f.record, "intent"))
			case "foreign-intent":
				owner := nativeOwner(f.record)
				owner.PreparationID = "foreign"
				_ = writeNativeReceipt(f.provider.nativeReceiptPath(f.record, "intent"), owner)
			case "launcher-active":
				f.record.Resources[0].Status = "pending"
			case "foreign-launcher":
				f.record.Resources[0].OwnerID = "foreign"
			case "no-terminal":
				_ = os.Remove(f.provider.nativeReceiptPath(f.record, "terminal"))
			case "host-exit-only":
				f.terminal(t, func(v *nativeProcessTerminal) { v.InstrumentationFinished = false })
			case "foreign-terminal":
				f.terminal(t, func(v *nativeProcessTerminal) { v.Owner.ProcessKey = "foreign" })
			case "invalid-terminal":
				_ = os.WriteFile(f.provider.nativeReceiptPath(f.record, "terminal"), []byte("{"), 0600)
			case "missing-uid":
				f.terminal(t, func(v *nativeProcessTerminal) { v.UID = "" })
			case "foreign-user-uid":
				f.terminal(t, func(v *nativeProcessTerminal) { v.UID = "110123" })
			case "uid-child-renamed":
				f.write(t, "processes", "UID PID NAME\n0 1 init\n10123 99 arbitrary-child-name\n")
			case "uid-still-present":
				f.write(t, "processes", "UID PID NAME\n0 1 init\n10123 77 dev.vilox.mobile\n")
			case "empty-inventory":
				f.write(t, "processes", "")
			case "truncated-inventory":
				f.write(t, "processes", "UID PID NAME\n0 1 init")
			case "duplicate-pid":
				f.write(t, "processes", "UID PID NAME\n0 1 init\n2000 1 adbd\n")
			case "no-init":
				f.write(t, "processes", "UID PID NAME\n2000 100 adbd\n")
			case "hardware":
				f.write(t, "serial", "OTHER_DEVICE")
			case "user":
				f.write(t, "user", "1")
			case "boot-during-inventory":
				f.write(t, "reboot-during-inventory", "")
			case "user-during-inventory":
				f.write(t, "user-during-inventory", "")
			}
			proof, err := f.provider.ClosePreparationResourceVia(context.Background(), f.record, f.resource, f.carrier)
			if err == nil || proof != "" || f.read(t, "effects") != "" {
				t.Fatal("unproven/foreign producer was closed", proof, err, f.read(t, "commands"))
			}
		})
	}
}

func TestMissingRetirementFactsDoNotBlockTheExistingBootstrapOwnedStop(t *testing.T) {
	for _, mode := range []string{"missing-uid", "invalid-terminal", "no-intent", "incomplete-uid-inventory", "launcher-active"} {
		t.Run(mode, func(t *testing.T) {
			f := newNativeRetirementFixture(t)
			f.terminal(t, nil)
			switch mode {
			case "missing-uid":
				f.terminal(t, func(v *nativeProcessTerminal) { v.UID = "" })
			case "invalid-terminal":
				_ = os.WriteFile(f.provider.nativeReceiptPath(f.record, "terminal"), []byte("{"), 0600)
			case "no-intent":
				_ = os.Remove(f.provider.nativeReceiptPath(f.record, "intent"))
			case "incomplete-uid-inventory":
				f.write(t, "processes", "UID PID NAME\n0 1 init")
			case "launcher-active":
				f.record.Resources[0].Status = "pending"
			}
			proof, err := f.provider.ClosePreparationResource(context.Background(), f.record, f.resource)
			if err != nil || proof != "owned-android-mobile-process-closed:"+f.record.PreparationID || f.read(t, "effects") != "force-stop:43\n" {
				t.Fatal("optional retirement facts gated normal owned closure", proof, err, f.read(t, "commands"))
			}
		})
	}
}

func TestInstrumentationTerminalRequiresCompleteWatcherFrame(t *testing.T) {
	for _, tc := range []struct {
		name, raw string
		want      bool
	}{
		{"finished", "INSTRUMENTATION_RESULT: shortMsg=Process crashed.\nINSTRUMENTATION_CODE: 0\n", true},
		{"partial", "INSTRUMENTATION_CODE: 0", false},
		{"host-disconnected", "error: device offline\n", false},
		{"duplicate", "INSTRUMENTATION_CODE: 0\nINSTRUMENTATION_CODE: 0\n", false},
		{"later-output", "INSTRUMENTATION_CODE: 0\nINSTRUMENTATION_FAILED\n", false},
		{"invalid-number", "INSTRUMENTATION_CODE: unknown\n", false},
		{"oversized-line", strings.Repeat("x", 2048) + "INSTRUMENTATION_CODE: 0\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := &instrumentationTerminalWriter{}
			for _, b := range []byte(tc.raw) {
				_, _ = w.Write([]byte{b})
			}
			got := w.markers == 1 && !w.invalid && len(w.line) == 0 && !w.overlong
			if got != tc.want {
				t.Fatal(got, w)
			}
			if cap(w.line) > 2048 {
				t.Fatal("unbounded output retained")
			}
		})
	}
}

func TestNativeProducerUsesManagedExitFenceAndDoesNotReplay(t *testing.T) {
	for _, mode := range []string{"finished", "client-disconnected", "nonzero-client-exit", "receipt-write-failed"} {
		t.Run(mode, func(t *testing.T) {
			f := newNativeRetirementFixture(t)
			if err := os.RemoveAll(filepath.Dir(f.provider.nativeReceiptPath(f.record, "intent"))); err != nil {
				t.Fatal(err)
			}
			tool, err := os.ReadFile(f.provider.Tool)
			if err != nil {
				t.Fatal(err)
			}
			body := `*"exec am instrument"*)
 printf 'launch\n' >> "$root/effects"
 while [ ! -f "$root/exit-gate" ]; do sleep 0.01; done
 if [ -f "$root/disconnected" ]; then printf 'error: device offline\n'; exit; fi
 printf 'package:dev.vilox.mobile uid:10123\nINSTRUMENTATION_RESULT: shortMsg=Process crashed.\nINSTRUMENTATION_CODE: 0\n'
 if [ -f "$root/nonzero" ]; then exit 1; fi;;
`
			patched := strings.Replace(string(tool), "case \"$4\" in\n *\"'ps'", "case \"$4\" in\n "+body+" *\"'ps'", 1)
			if patched == string(tool) {
				t.Fatal("fixture did not install owned launch handler")
			}
			if err := os.WriteFile(f.provider.Tool, []byte(patched), 0700); err != nil {
				t.Fatal(err)
			}
			if mode == "client-disconnected" {
				f.write(t, "disconnected", "")
			}
			if mode == "nonzero-client-exit" {
				f.write(t, "nonzero", "")
			}
			transport, err := f.provider.cleanupPreparationTransport(context.Background(), f.record)
			if err != nil {
				t.Fatal(err)
			}
			transport.target = "192.0.2.33:5555"
			if err := f.provider.startNativeProducer(context.Background(), f.record, transport); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				f.write(t, "exit-gate", "")
				_ = f.provider.Registry.Processes.StopAndWait(context.Background(), providers.ProcessKey(f.record))
			})
			if err := f.provider.startNativeProducer(context.Background(), f.record, transport); err == nil {
				t.Fatal("same preparation relaunched")
			}
			if mode == "receipt-write-failed" {
				if err := os.Mkdir(f.provider.nativeReceiptPath(f.record, "terminal"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			f.write(t, "exit-gate", "")
			deadline := time.Now().Add(3 * time.Second)
			var terminal nativeProcessTerminal
			for {
				err = readNativeReceipt(f.provider.nativeReceiptPath(f.record, "terminal"), &terminal)
				if mode == "receipt-write-failed" {
					// StopAndWait fences the original child *and* its receipt observer.
					if strings.Contains(f.read(t, "effects"), "launch") {
						if err := f.provider.Registry.Processes.StopAndWait(context.Background(), providers.ProcessKey(f.record)); err == nil {
							t.Fatal("failed receipt publication became successful closure")
						}
						break
					}
				} else if err == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("owned exit receipt did not complete", err, f.read(t, "commands"))
				}
				time.Sleep(time.Millisecond)
			}
			if mode != "receipt-write-failed" {
				if !terminal.HostExited || terminal.Owner != nativeOwner(f.record) || terminal.InstrumentationFinished != (mode == "finished") {
					t.Fatal(terminal)
				}
				if mode == "finished" && terminal.UID != "10123" {
					t.Fatal("original producer UID was not retained", terminal)
				}
				if err := f.provider.Registry.Processes.StopAndWait(context.Background(), providers.ProcessKey(f.record)); err != nil {
					t.Fatal(err)
				}
			} else if f.provider.Registry.Processes.CheckShutdown() == nil {
				t.Fatal("failed observer was forgotten")
			}
			if strings.Count(f.read(t, "effects"), "launch\n") != 1 {
				t.Fatal("launcher was repeated", f.read(t, "effects"))
			}
			if !strings.Contains(f.read(t, "commands"), "viloxDebugTarget '192.0.2.22:5555'") {
				t.Fatal("prior-launcher inventory lost the original carrier alias", f.read(t, "commands"))
			}
		})
	}
}
