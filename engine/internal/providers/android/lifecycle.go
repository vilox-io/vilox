package android

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
	"regexp"
	"strings"
	"time"
)

var packageID = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z0-9_]+)+$`)

func shellWord(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
func (p *Provider) shell(ctx context.Context, d contracts.Device, args []string) ([]byte, error) {
	if d.Platform != "android" || d.DebugTarget == "" || strings.ContainsAny(d.DebugTarget, " \t\r\n") {
		return nil, errors.New("ANDROID_EXPLICIT_DEBUG_TARGET_REQUIRED")
	}
	words := make([]string, len(args))
	for i, s := range args {
		words[i] = shellWord(s)
	}
	return providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-s", d.DebugTarget, "shell", strings.Join(words, " ")}})
}
func (p *Provider) Input(ctx context.Context, d contracts.Device, c contracts.NativeCommand) (contracts.Receipt, error) {
	if c.Operation != "launch" && c.Operation != "terminate" && c.Operation != "install" && c.Operation != "reset" {
		return p.PlatformProvider.Input(ctx, d, c)
	}
	r := contracts.Receipt{InputID: c.InputID, PayloadHash: c.PayloadHash, Epoch: c.Epoch, ProviderInstance: c.ProviderInstance, Source: "verified_tool_receipt", At: time.Now().UTC().Format(time.RFC3339Nano)}
	reject := func(basis string) (contracts.Receipt, error) {
		r.Outcome = "rejected_before_effect"
		r.TerminalBasis = basis
		return r, nil
	}
	app, _ := c.Params["app"].(string)
	if !packageID.MatchString(app) {
		return reject("App identity rejected before invoking tool")
	}
	artifact, _ := c.Params["artifact"].(string)
	reset := providers.ResetRequest{App: app, Artifact: artifact}
	if c.Operation == "install" {
		if err := validateReplacementAPK(ctx, app, artifact); err != nil {
			return reject("Frozen APK package identity rejected before install")
		}
	}
	if c.Operation == "reset" {
		reset.Mode, _ = c.Params["mode"].(string)
		if err := validateReset(ctx, reset); err != nil {
			return reject("Reset parameters or replacement APK rejected before invoking tool")
		}
	}
	transport, err := p.pinLifecycleTransport(ctx, d)
	if err != nil {
		return reject("Selected ADB transport did not prove the expected hardware before tool dispatch")
	}
	if c.Operation == "reset" {
		proof, err := resetOnTransport(ctx, transport, reset)
		if err != nil {
			return r, err
		}
		r.Outcome = "native_settled_ok"
		r.TerminalBasis = proof
		return r, nil
	}
	if c.Operation == "install" {
		output, err := transport.run(ctx, []string{"install", "-r", artifact}, 2*time.Minute)
		if err != nil || !installSucceeded(output) {
			return r, errors.New("ANDROID_INSTALL_UNCONFIRMED")
		}
		if err = transport.verify(ctx); err != nil {
			return r, err
		}
		r.Outcome = "native_settled_ok"
		r.TerminalBasis = "package installation tool completed on verified ADB transport: " + sha(output)
		return r, nil
	}
	args := []string{"am", "force-stop", app}
	if c.Operation == "launch" {
		resolved, err := transport.shell(ctx, []string{"cmd", "package", "resolve-activity", "--brief", app})
		if err != nil {
			return reject("Launch resolution failed before invoking mutating tool")
		}
		component := ""
		for _, line := range strings.Split(string(resolved), "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, app+"/") && regexp.MustCompile(`^[A-Za-z0-9_.$]+/[A-Za-z0-9_.$]+$`).MatchString(line) {
				component = line
			}
		}
		if component == "" {
			return reject("No launch component; no mutating tool invoked")
		}
		args = []string{"am", "start", "-W", "-n", component}
		if values, ok := c.Params["arguments"].(map[string]any); ok {
			for key, value := range values {
				str, ok := value.(string)
				if !ok || len(key) > 100 || len(str) > 4096 {
					return reject("Launch arguments rejected before invoking mutating tool")
				}
				args = append(args, "--es", key, str)
			}
		}
	}
	output, err := transport.shell(ctx, args)
	if err != nil {
		return r, err
	}
	if c.Operation == "launch" && !strings.Contains(string(output), "Status: ok") {
		return r, errors.New("ANDROID_LAUNCH_TOOL_TERMINATION_UNCONFIRMED")
	}
	if err = transport.verify(ctx); err != nil {
		return r, err
	}
	r.Outcome = "native_settled_ok"
	r.TerminalBasis = "official ActivityManager tool completed on verified ADB transport; not a device-journal proof"
	return r, nil
}
func validateReplacementAPK(ctx context.Context, app, artifact string) error {
	if artifact == "" {
		return errors.New("FROZEN_INSTALL_ARTIFACT_REQUIRED")
	}
	aapt, err := androidTool("aapt2")
	if err != nil {
		return err
	}
	info, err := providers.Run(ctx, providers.Command{Tool: aapt, Args: []string{"dump", "badging", artifact}})
	if err != nil || !strings.Contains(string(info), "package: name='"+app+"'") {
		return errors.New("FROZEN_APK_PACKAGE_IDENTITY_MISMATCH")
	}
	return nil
}
func validateReset(ctx context.Context, r providers.ResetRequest) error {
	if !packageID.MatchString(r.App) {
		return errors.New("RESET_APP_SCOPE_REQUIRED")
	}
	switch r.Mode {
	case "app-data":
		return nil
	case "reinstall":
		return validateReplacementAPK(ctx, r.App, r.Artifact)
	default:
		return errors.New("RESET_UNSUPPORTED")
	}
}
func (p *Provider) Reset(ctx context.Context, d contracts.Device, request providers.ResetRequest) (string, error) {
	if err := validateReset(ctx, request); err != nil {
		return "", err
	}
	transport, err := p.pinLifecycleTransport(ctx, d)
	if err != nil {
		return "", err
	}
	return resetOnTransport(ctx, transport, request)
}
func resetOnTransport(ctx context.Context, transport *lifecycleTransport, request providers.ResetRequest) (string, error) {
	switch request.Mode {
	case "app-data":
		output, err := transport.shell(ctx, []string{"pm", "clear", request.App})
		if err != nil || strings.TrimSpace(string(output)) != "Success" {
			return "", errors.New("ANDROID_RESET_TOOL_UNCONFIRMED")
		}
		if err = transport.verify(ctx); err != nil {
			return "", err
		}
		return "pm-clear:" + request.App + ":" + sha(output), nil
	case "reinstall":
		output, err := transport.shell(ctx, []string{"pm", "uninstall", request.App})
		if err != nil || strings.TrimSpace(string(output)) != "Success" {
			return "", errors.New("ANDROID_UNINSTALL_UNCONFIRMED")
		}
		if err = transport.verify(ctx); err != nil {
			return "", err
		}
		out, err := transport.run(ctx, []string{"install", request.Artifact}, 2*time.Minute)
		if err != nil || !installSucceeded(out) {
			return "", errors.New("ANDROID_REINSTALL_UNCONFIRMED")
		}
		if err = transport.verify(ctx); err != nil {
			return "", err
		}
		return "reinstall:" + request.App + ":" + sha(out), nil
	default:
		return "", errors.New("RESET_UNSUPPORTED")
	}
}
func installSucceeded(output []byte) bool {
	lines := strings.Split(strings.TrimSpace(string(output)), "\n")
	return len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "Success"
}
