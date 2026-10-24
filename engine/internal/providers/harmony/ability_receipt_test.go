package harmony

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

// Original complete stdout from app_330c441a8d4eef1011d77d3aefa9e373.
// The official child exited zero; neither native test input nor a retry ran.
const missingAbilityReceipt = `error: failed to start ability.
Error Code:10104001  Error Message:The specified ability does not exist
Error cause: The specified Ability is not installed
  Try the following:
  > Check if the parameter abilityName of aa -a and the parameter bundleName of -b are correct
  > Check if the application corresponding to the specified bundleName is installed
  > For multi-HAP applications, it is necessary to confirm whether the HAP to which the ability belongs has been installed

`

func launchRequest() providers.AppRequest {
	return providers.AppRequest{Action: "launch", AppID: "dev.vilox.demo", Ability: "EntryAbility", Module: "entry"}
}

func requireLaunchFailure(t *testing.T, err error, stdout []byte) *providers.AppTerminalError {
	t.Helper()
	var failure *providers.AppTerminalError
	if !errors.As(err, &failure) || failure.Code != "HARMONY_LAUNCH_TARGET_NOT_FOUND" || failure.Proof != "hdc-launch-failed:dev.vilox.demo:EntryAbility:entry:aa:10104001" || !bytes.Equal(failure.Stdout, stdout) || len(failure.Stderr) != 0 {
		t.Fatalf("expected original target-resolution refusal: %#v: %v", failure, err)
	}
	return failure
}

func TestLaunchTargetFailureUsesCompleteOfficialReceipt(t *testing.T) {
	core := strings.Join(strings.Split(missingAbilityReceipt, "\n")[:3], "\n") + "\n"
	for _, raw := range []string{
		missingAbilityReceipt,
		strings.ReplaceAll(missingAbilityReceipt, "\n", "\r\n"),
		core,
		core + "\n \t\n",
		core + "  Try the following:\n  > Check the installed target module.\n",
		strings.TrimSuffix(missingAbilityReceipt, "\n\n"),
	} {
		requireLaunchFailure(t, launchResult([]byte(raw), nil, launchRequest()), []byte(raw))
		requireLaunchFailure(t, launchResult(nil, &providers.CommandError{ExitCode: 7, OutputComplete: true, Stdout: []byte(raw)}, launchRequest()), []byte(raw))
	}
	if err := launchResult([]byte("start ability successfully.\n"), nil, launchRequest()); err != nil {
		t.Fatal("complete success rejected", err)
	}
	if err := launchResult([]byte("start ability successfully.\r\n"), nil, launchRequest()); err != nil {
		t.Fatal("complete CRLF success rejected", err)
	}
	output := []byte(missingAbilityReceipt)
	failure := launchFailure(output, nil, launchRequest())
	output[0] = 'X'
	if string(failure.Stdout) != missingAbilityReceipt {
		t.Fatal("terminal receipt aliases mutable caller bytes")
	}
}

func TestLaunchTargetFailureRejectsIncompleteConflictingAndUnrelatedOutput(t *testing.T) {
	for _, raw := range []string{
		"", "10104001", "error: failed to start ability.\n",
		"error: failed to start ability.\nError Code:10104001  Error Message:The specified ability does not exist\n",
		"error: failed to start ability.\nError Code:10104001  Error Message:The specified ability does not exist\nError cause: The specified Ability is not installed",
		strings.Replace(missingAbilityReceipt, "10104001", "10105001", 1),
		strings.Replace(missingAbilityReceipt, "10104001", "0", 1),
		strings.Replace(missingAbilityReceipt, "The specified Ability is not installed", "operation timed out", 1),
		strings.Replace(missingAbilityReceipt, "The specified ability does not exist", "unknown", 1),
		strings.Replace(missingAbilityReceipt, "  Try the following:", "Other diagnostic:", 1),
		strings.Replace(missingAbilityReceipt, "  > Check if the application corresponding to the specified bundleName is installed", "  > error: timed out", 1),
		strings.Replace(missingAbilityReceipt, "  > Check if the application corresponding to the specified bundleName is installed", "  > Error Code:10105001", 1),
		strings.Replace(missingAbilityReceipt, "  > Check if the application corresponding to the specified bundleName is installed", "  > start ability successfully.", 1),
		strings.Replace(missingAbilityReceipt, "  > Check if the application corresponding to the specified bundleName is installed", "  > ", 1),
		"untrusted: " + missingAbilityReceipt,
		"start ability successfully.\n" + missingAbilityReceipt,
		missingAbilityReceipt + "start ability successfully.\n",
		missingAbilityReceipt + missingAbilityReceipt,
		missingAbilityReceipt + "transport disconnected\n",
		strings.Replace(missingAbilityReceipt, "Error Code:", "Error\x00 Code:", 1),
		strings.Replace(missingAbilityReceipt, "not installed", "not\r installed", 1),
	} {
		t.Run(raw, func(t *testing.T) {
			err := launchResult([]byte(raw), nil, launchRequest())
			var failure *providers.AppTerminalError
			if err == nil || errors.As(err, &failure) {
				t.Fatalf("unconfirmed output became terminal: %q: %v", raw, err)
			}
		})
	}
	for _, err := range []error{
		errors.New("disconnected"),
		&providers.CommandError{ExitCode: 1, OutputComplete: true, ContextErr: context.DeadlineExceeded, Stdout: []byte(missingAbilityReceipt)},
		&providers.CommandError{ExitCode: 1, OutputComplete: true, ContextErr: context.Canceled, Stdout: []byte(missingAbilityReceipt)},
		&providers.CommandError{ExitCode: 1, OutputComplete: true, Signal: syscall.SIGTERM, Stdout: []byte(missingAbilityReceipt)},
		&providers.CommandError{ExitCode: 1, OutputComplete: false, Stdout: []byte(missingAbilityReceipt)},
		&providers.CommandError{ExitCode: 0, OutputComplete: true, Stdout: []byte(missingAbilityReceipt)},
		&providers.CommandError{ExitCode: -1, OutputComplete: true, Stdout: []byte(missingAbilityReceipt)},
		&providers.CommandError{ExitCode: 1, OutputComplete: true, Stdout: []byte(missingAbilityReceipt), Stderr: []byte("start ability successfully.\n")},
	} {
		var failure *providers.AppTerminalError
		result := launchResult(nil, err, launchRequest())
		if result == nil || errors.As(result, &failure) {
			t.Fatalf("host uncertainty became a terminal refusal: %#v: %v", err, result)
		}
	}
}

func TestOriginalLaunchFailureInterpreterRequiresExactDeviceRequestAndCommand(t *testing.T) {
	p := New(filepath.Join(t.TempDir(), "must-not-execute"), nil)
	d, r := ownedPreparation().BaseDevice, launchRequest()
	shell, err := launchShell(r)
	if err != nil {
		t.Fatal(err)
	}
	c := providers.Command{Tool: p.Tool, Args: []string{"-t", d.DebugTarget, "shell", shell}}
	failure, err := p.InterpretAppFailure(d, r, c, []byte(missingAbilityReceipt), nil)
	if err != nil {
		t.Fatal(err)
	}
	requireLaunchFailure(t, failure, []byte(missingAbilityReceipt))
	for _, test := range []struct {
		name string
		edit func(*contracts.Device, *providers.AppRequest, *providers.Command)
	}{
		{"platform", func(d *contracts.Device, _ *providers.AppRequest, _ *providers.Command) { d.Platform = "ios" }},
		{"hardware", func(d *contracts.Device, _ *providers.AppRequest, _ *providers.Command) {
			d.PlatformIdentityRef = "harmony:usb-key"
		}},
		{"hardware extra line", func(d *contracts.Device, _ *providers.AppRequest, _ *providers.Command) {
			d.PlatformIdentityRef += "\n"
		}},
		{"missing target", func(d *contracts.Device, _ *providers.AppRequest, _ *providers.Command) { d.DebugTarget = "" }},
		{"different target", func(d *contracts.Device, _ *providers.AppRequest, _ *providers.Command) {
			d.DebugTarget = "other-device"
		}},
		{"target whitespace", func(d *contracts.Device, _ *providers.AppRequest, _ *providers.Command) { d.DebugTarget += " " }},
		{"action", func(_ *contracts.Device, r *providers.AppRequest, _ *providers.Command) { r.Action = "terminate" }},
		{"invalid app", func(_ *contracts.Device, r *providers.AppRequest, _ *providers.Command) { r.AppID = "not-app-id" }},
		{"different app", func(_ *contracts.Device, r *providers.AppRequest, _ *providers.Command) { r.AppID = "dev.vilox.mobile" }},
		{"ability", func(_ *contracts.Device, r *providers.AppRequest, _ *providers.Command) { r.Ability = "OtherAbility" }},
		{"module", func(_ *contracts.Device, r *providers.AppRequest, _ *providers.Command) { r.Module = "other" }},
		{"invalid ability", func(_ *contracts.Device, r *providers.AppRequest, _ *providers.Command) {
			r.Ability = "EntryAbility; true"
		}},
		{"invalid module", func(_ *contracts.Device, r *providers.AppRequest, _ *providers.Command) { r.Module = "entry\n" }},
		{"artifact", func(_ *contracts.Device, r *providers.AppRequest, _ *providers.Command) { r.Artifact = "/tmp/app.hap" }},
		{"url", func(_ *contracts.Device, r *providers.AppRequest, _ *providers.Command) {
			r.URL = "https://example.com"
		}},
		{"tool", func(_ *contracts.Device, _ *providers.AppRequest, c *providers.Command) { c.Tool += ".other" }},
		{"stdin", func(_ *contracts.Device, _ *providers.AppRequest, c *providers.Command) { c.Stdin = []byte("input") }},
		{"extra argument", func(_ *contracts.Device, _ *providers.AppRequest, c *providers.Command) {
			c.Args = append(c.Args, "-d")
		}},
		{"shell suffix", func(_ *contracts.Device, _ *providers.AppRequest, c *providers.Command) { c.Args[3] += "; true" }},
		{"unquoted shell", func(_ *contracts.Device, _ *providers.AppRequest, c *providers.Command) {
			c.Args[3] = "aa start -b dev.vilox.demo -a EntryAbility -m entry"
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			device, request, command := d, r, c
			command.Args = append([]string(nil), c.Args...)
			test.edit(&device, &request, &command)
			if failure, err := p.InterpretAppFailure(device, request, command, []byte(missingAbilityReceipt), nil); err == nil || failure != nil {
				t.Fatal("different command interpreted", failure, err)
			}
		})
	}
	for _, stderr := range [][]byte{[]byte("diagnostic"), []byte("start ability successfully.\n")} {
		if failure, err := p.InterpretAppFailure(d, r, c, []byte(missingAbilityReceipt), stderr); err == nil || failure != nil {
			t.Fatal("conflicting original stream ignored", failure, err)
		}
	}
}

func TestAppLaunchRefusalSettlesOnceForZeroAndNonzeroHostExit(t *testing.T) {
	for _, exit := range []int{0, 7} {
		t.Run(strconv.Itoa(exit), func(t *testing.T) {
			effects := filepath.Join(t.TempDir(), "effects")
			tool := fakeTool(t, "case \"$4\" in\n\"'bm' 'get' '--udid'\") printf '"+testUDID+"\\n';;\n\"'aa' 'start' '-b' 'dev.vilox.demo' '-a' 'EntryAbility' '-m' 'entry'\") printf 'launch\\n' >> "+word(effects)+"; printf '%s' "+word(missingAbilityReceipt)+"; exit "+strconv.Itoa(exit)+";;\n*) exit 9;; esac\n")
			proof, err := New(tool, nil).ExecuteApp(context.Background(), ownedPreparation().BaseDevice, launchRequest(), appCommandsTest{})
			requireLaunchFailure(t, err, []byte(missingAbilityReceipt))
			if proof != "" {
				t.Fatal("failed launch returned success proof", proof)
			}
			raw, err := os.ReadFile(effects)
			if err != nil || string(raw) != "launch\n" {
				t.Fatalf("launch repeated or omitted: %q: %v", raw, err)
			}
		})
	}
}
