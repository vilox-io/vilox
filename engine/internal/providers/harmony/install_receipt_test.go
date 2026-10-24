package harmony

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/providers"
)

const downgradeReceipt = "msg:error: failed to install bundle. code:9568263 error: install version downgrade.\nAppMod finish\n"

func requireInstallFailure(t *testing.T, err error) *providers.AppTerminalError {
	t.Helper()
	var failure *providers.AppTerminalError
	if !errors.As(err, &failure) || failure.Code != "HARMONY_INSTALL_FAILED" || !strings.Contains(failure.Proof, ":bms:9568263:") {
		t.Fatalf("expected complete BMS refusal: %v", err)
	}
	return failure
}

func TestInstallFailureUsesCompletePlatformReceiptInsteadOfHostExit(t *testing.T) {
	artifact := "/tmp/frozen.hap"
	for _, raw := range []string{
		downgradeReceipt,
		strings.ReplaceAll(downgradeReceipt, "\n", "\r\n"),
		"[Info]App install path:" + artifact + " " + downgradeReceipt,
		"[Info]App install path:" + artifact + ", queuesize:0, " + strings.Replace(downgradeReceipt, "downgrade.\n", "downgrade. \t] \t\n", 1),
	} {
		t.Run(raw, func(t *testing.T) {
			requireInstallFailure(t, installResult([]byte(raw), nil, "dev.vilox.mobile", artifact))
			requireInstallFailure(t, installResult(nil, &providers.CommandError{ExitCode: 1, OutputComplete: true, Stdout: []byte(raw)}, "dev.vilox.mobile", artifact))
			if installComplete([]byte(raw)) {
				t.Fatal("explicit refusal became installation success")
			}
		})
	}
}

func TestInstallFailureRejectsIncompleteConflictingAndUnrelatedOutput(t *testing.T) {
	for _, raw := range []string{
		"", "AppMod finish\n", "9568263 install version downgrade\n",
		strings.TrimSuffix(downgradeReceipt, "\n"),
		strings.Replace(downgradeReceipt, "AppMod finish\n", "", 1),
		"untrusted: " + downgradeReceipt,
		"[Info]App install path:/tmp/other.hap " + downgradeReceipt,
		strings.Replace(downgradeReceipt, "code:9568263", "code:0", 1),
		strings.Replace(downgradeReceipt, "code:9568263", "code:not-a-code", 1),
		strings.Replace(downgradeReceipt, "code:9568263", "code:9568264", 1),
		strings.Replace(downgradeReceipt, "install version downgrade.", "operation timed out.", 1),
		strings.Replace(downgradeReceipt, "install version downgrade.", "unknown.", 1),
		strings.Replace(downgradeReceipt, "install version downgrade.", "install version downgrade", 1),
		strings.Replace(downgradeReceipt, "error: install version downgrade.", "error: install bundle successfully.", 1),
		strings.Replace(downgradeReceipt, "\n", "\v\n", 1),
		strings.Replace(downgradeReceipt, "\n", "\x00\n", 1),
		strings.Replace(downgradeReceipt, "downgrade", "down\rgrade", 1),
		"msg:install bundle successfully.\n" + downgradeReceipt,
		downgradeReceipt + "msg:install bundle successfully.\n",
		downgradeReceipt + "AppMod finish\n",
		downgradeReceipt + "later transport failure\n",
	} {
		t.Run(raw, func(t *testing.T) {
			err := installResult([]byte(raw), nil, "dev.vilox.mobile", "/tmp/frozen.hap")
			var terminal *providers.AppTerminalError
			if err == nil || errors.As(err, &terminal) {
				t.Fatalf("unconfirmed result became terminal: %q: %v", raw, err)
			}
		})
	}
	for _, err := range []error{
		errors.New("host disconnected"),
		&providers.CommandError{ExitCode: 1, OutputComplete: true, ContextErr: context.DeadlineExceeded, Stdout: []byte(downgradeReceipt)},
		&providers.CommandError{ExitCode: 1, OutputComplete: true, ContextErr: context.Canceled, Stdout: []byte(downgradeReceipt)},
		&providers.CommandError{ExitCode: 1, OutputComplete: true, Signal: syscall.SIGTERM, Stdout: []byte(downgradeReceipt)},
		&providers.CommandError{ExitCode: 1, OutputComplete: false, Stdout: []byte(downgradeReceipt)},
		&providers.CommandError{ExitCode: 0, OutputComplete: true, Stdout: []byte(downgradeReceipt)},
		&providers.CommandError{ExitCode: -1, OutputComplete: true, Stdout: []byte(downgradeReceipt)},
		&providers.CommandError{ExitCode: 1, OutputComplete: true, Stdout: []byte(downgradeReceipt), Stderr: []byte("disconnected")},
	} {
		var terminal *providers.AppTerminalError
		result := installResult(nil, err, "dev.vilox.mobile", "/tmp/frozen.hap")
		if result == nil || errors.As(result, &terminal) {
			t.Fatalf("host uncertainty became terminal: %#v: %v", err, result)
		}
	}
}

func TestOriginalInstallFailureInterpreterRequiresExactFrozenCommandAndDoesNotDispatch(t *testing.T) {
	p := New(filepath.Join(t.TempDir(), "must-not-be-executed"), nil)
	d := ownedPreparation().BaseDevice
	r := providers.AppRequest{Action: "install", AppID: "dev.vilox.mobile", Artifact: preparationHAP(t, "entry", "entry", 23)}
	c := providers.Command{Tool: p.Tool, Args: []string{"-t", d.DebugTarget, "install", "-r", r.Artifact}}
	failure, err := p.InterpretAppFailure(d, r, c, []byte(downgradeReceipt), nil)
	if err != nil {
		t.Fatal(err)
	}
	requireInstallFailure(t, failure)
	for _, test := range []struct {
		name string
		edit func(*contracts.Device, *providers.AppRequest, *providers.Command)
	}{
		{"platform", func(d *contracts.Device, _ *providers.AppRequest, _ *providers.Command) { d.Platform = "android" }},
		{"hardware", func(d *contracts.Device, _ *providers.AppRequest, _ *providers.Command) {
			d.PlatformIdentityRef = "harmony:usb-key"
		}},
		{"missing carrier", func(d *contracts.Device, _ *providers.AppRequest, _ *providers.Command) { d.DebugTarget = "" }},
		{"changed carrier", func(d *contracts.Device, _ *providers.AppRequest, _ *providers.Command) {
			d.DebugTarget = "another-phone"
		}},
		{"action", func(_ *contracts.Device, r *providers.AppRequest, _ *providers.Command) { r.Action = "uninstall" }},
		{"invalid bundle", func(_ *contracts.Device, r *providers.AppRequest, _ *providers.Command) { r.AppID = "not-a-bundle" }},
		{"artifact", func(_ *contracts.Device, r *providers.AppRequest, _ *providers.Command) { r.Artifact += ".other" }},
		{"tool", func(_ *contracts.Device, _ *providers.AppRequest, c *providers.Command) { c.Tool += ".other" }},
		{"extra option", func(_ *contracts.Device, _ *providers.AppRequest, c *providers.Command) {
			c.Args = append(c.Args, "-d")
		}},
		{"stdin", func(_ *contracts.Device, _ *providers.AppRequest, c *providers.Command) { c.Stdin = []byte("input") }},
	} {
		t.Run(test.name, func(t *testing.T) {
			device, request, command := d, r, c
			command.Args = append([]string{}, c.Args...)
			test.edit(&device, &request, &command)
			if failure, err := p.InterpretAppFailure(device, request, command, []byte(downgradeReceipt), nil); err == nil || failure != nil {
				t.Fatal("different command interpreted", failure, err)
			}
		})
	}
	if failure, err := p.InterpretAppFailure(d, r, c, []byte(downgradeReceipt), []byte("additional diagnostic")); err == nil || failure != nil {
		t.Fatal("unconfirmed stderr ignored", failure, err)
	}
	// The immutable source already bound package identity before dispatch. A late
	// platform refusal describes that command, not today's state of the package.
	if err := os.Remove(r.Artifact); err != nil {
		t.Fatal(err)
	}
	if failure, err := p.InterpretAppFailure(d, r, c, []byte(downgradeReceipt), nil); err != nil || failure == nil {
		t.Fatal("late receipt depended on current package state", failure, err)
	}
}

func installRefusalTool(t *testing.T) (string, string) {
	t.Helper()
	effects := filepath.Join(t.TempDir(), "effects")
	tool := fakeTool(t, "case \"$3\" in\ninstall) printf 'install\\n' >> '"+effects+"'; printf '%s\\n' 'msg:error: failed to install bundle. code:9568263 error: install version downgrade.' 'AppMod finish';;\nshell) case \"$4\" in\n\"'bm' 'get' '--udid'\") printf '"+testUDID+"\\n';;\n\"'param' 'get' 'const.ohos.apiversion'\") printf '26\\n';;\n\"'bm' 'uninstall' '-n' 'dev.vilox.mobile'\") printf 'uninstall\\n' >> '"+effects+"'; printf 'uninstall bundle successfully.\\n';;\n*) exit 9;; esac;;\n*) exit 9;; esac\n")
	return tool, effects
}

func TestFreshInstallRequiresOriginalDurableSource(t *testing.T) {
	for _, action := range []string{"app", "install", "reset"} {
		t.Run(action, func(t *testing.T) {
			tool, effects := installRefusalTool(t)
			p := New(tool, nil)
			d := ownedPreparation().BaseDevice
			artifact := preparationHAP(t, "entry", "entry", 23)
			var err error
			if action == "app" {
				_, err = p.ExecuteApp(context.Background(), d, providers.AppRequest{Action: "install", AppID: "dev.vilox.mobile", Artifact: artifact}, appCommandsTest{})
			} else {
				_, err = p.ExecuteTool(context.Background(), d, contracts.NativeCommand{RequestID: "input-test", Operation: action, Params: map[string]any{"app": "dev.vilox.mobile", "artifact": artifact, "mode": "reinstall"}})
			}
			if err == nil {
				t.Fatal("installation without durable checkpoint accepted")
			}
			if _, err = os.Stat(effects); !os.IsNotExist(err) {
				t.Fatal("unbound source dispatched a mutating tool", err)
			}
		})
	}
}

func TestLegacyPreparationInstallationNeverAcquiresNewSource(t *testing.T) {
	for _, kind := range []string{"install", "install_test"} {
		t.Run(kind, func(t *testing.T) {
			tool, effects := installRefusalTool(t)
			r := ownedPreparation()
			r.BaseDevice.DeviceID = r.DeviceID
			r.State = "preparing"
			r.StudioInstance = "studio_test"
			r.Steps = nil
			r.Resources = nil
			providers.AddStep(&r, kind, "harmony_installation")
			r.Steps[0].State = "dispatching"
			result, err := New(tool, nil).ExecutePreparation(context.Background(), r, 0)
			if err == nil || err.Error() != "HARMONY_INSTALL_ORIGINAL_SOURCE_NOT_RECORDED" || len(result.Resources) != 0 || result.Device.DeviceID != "" {
				t.Fatal(result, err)
			}
			next, err := lifecycle.Receipt(r, 0, result.Resources, result.Device, result.Binding, &lifecycle.StepFailure{Code: "PREPARATION_EFFECT_UNCONFIRMED"}, "finished")
			if err != nil || next.State != "needs_attention" || next.Steps[0].State != "unknown" || next.Resources[0].Status != "pending" {
				t.Fatal(next, err)
			}
			next.State = "preparing"
			if _, err = lifecycle.Begin(next, 0, "retry"); !errors.Is(err, lifecycle.ErrReplay) {
				t.Fatal("legacy install replay permitted", err)
			}
			if _, err = os.Stat(effects); !os.IsNotExist(err) {
				t.Fatal("legacy source installed again", err)
			}
		})
	}
}

func TestInstallDiagnosticsKeepsIncompleteCaptureAndHostTerminationSeparate(t *testing.T) {
	stdout, stderr := []byte("partial"), []byte("disconnected")
	failure := &providers.CommandError{ExitCode: -1, Stdout: stdout, Stderr: stderr, OutputComplete: false, ContextErr: context.Canceled, Signal: syscall.SIGTERM}
	capture := installDiagnostics("prepare:install", nil, failure)["harmonyInstallDiagnostics"].(map[string]any)
	stdout[0], stderr[0] = 'X', 'X'
	if string(capture["stdout"].([]byte)) != "partial" || string(capture["stderr"].([]byte)) != "disconnected" || capture["outputComplete"] != false || capture["contextError"] != context.Canceled.Error() || capture["signal"] != syscall.SIGTERM.String() {
		t.Fatal("capture aliased mutable buffers or dropped termination metadata", capture)
	}
	if err := installResult(nil, failure, "dev.vilox.mobile", "/tmp/frozen.hap"); err == nil {
		t.Fatal("host termination became platform completion")
	}
}
