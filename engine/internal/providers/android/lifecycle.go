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

// ExecuteTool is the official-tool boundary; it is never a native execution RPC.
func (p *Provider) ExecuteTool(ctx context.Context, d contracts.Device, c contracts.NativeCommand) (contracts.Receipt, error) {
	receipt := contracts.Receipt{InputID: c.RequestID, Epoch: d.Epoch, SessionID: d.SessionID, Source: "verified_tool_receipt", At: time.Now().UTC().Format(time.RFC3339Nano)}
	reject := func(code string) (contracts.Receipt, error) {
		receipt.Outcome = "rejected_before_effect"
		receipt.TerminalBasis = code
		return receipt, nil
	}
	if c.Operation != "install" && c.Operation != "reset" {
		return reject("ANDROID_TOOL_OPERATION_UNSUPPORTED")
	}
	if c.SessionID == "" || c.SessionID != d.SessionID {
		return reject("NATIVE_CONTROL_IDENTITY_CHANGED")
	}
	app, _ := c.Params["app"].(string)
	if !packageID.MatchString(app) {
		return reject("ANDROID_APP_IDENTITY_INVALID")
	}
	artifact, _ := c.Params["artifact"].(string)
	reset := providers.ResetRequest{App: app, Artifact: artifact}
	if c.Operation == "install" {
		if err := validateReplacementAPK(ctx, app, artifact); err != nil {
			return reject("ANDROID_INSTALL_ARTIFACT_INVALID")
		}
	}
	if c.Operation == "reset" {
		reset.Mode, _ = c.Params["mode"].(string)
		if err := validateReset(ctx, reset); err != nil {
			return reject("ANDROID_RESET_INVALID")
		}
	}
	user, err := p.preparedAndroidUser(ctx, d)
	if err != nil {
		return reject(err.Error())
	}
	transport, err := p.pinLifecycleTransport(ctx, d)
	if err != nil {
		return reject("ANDROID_HARDWARE_UNCONFIRMED")
	}
	if c.Operation == "reset" {
		proof, err := resetOnTransport(ctx, transport, user, reset)
		if err != nil {
			return receipt, err
		}
		receipt.TerminalBasis = proof
	} else {
		output, err := transport.run(ctx, []string{"install", "--user", user, "-r", artifact}, 2*time.Minute)
		if err != nil || !installSucceeded(output) {
			return receipt, errors.New("ANDROID_INSTALL_UNCONFIRMED")
		}
		if err = transport.verify(ctx); err != nil {
			return receipt, err
		}
		receipt.TerminalBasis = "android-package-install-tool-completed"
	}
	receipt.Outcome = "native_settled_ok"
	return receipt, nil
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
	user, err := p.preparedAndroidUser(ctx, d)
	if err != nil {
		return "", err
	}
	transport, err := p.pinLifecycleTransport(ctx, d)
	if err != nil {
		return "", err
	}
	return resetOnTransport(ctx, transport, user, request)
}
func resetOnTransport(ctx context.Context, transport *lifecycleTransport, user string, request providers.ResetRequest) (string, error) {
	switch request.Mode {
	case "app-data":
		output, err := transport.shell(ctx, []string{"pm", "clear", "--user", user, request.App})
		if err != nil || strings.TrimSpace(string(output)) != "Success" {
			return "", errors.New("ANDROID_RESET_TOOL_UNCONFIRMED")
		}
		if err = transport.verify(ctx); err != nil {
			return "", err
		}
		return "pm-clear:" + request.App + ":" + sha(output), nil
	case "reinstall":
		output, err := transport.shell(ctx, []string{"pm", "uninstall", "--user", user, request.App})
		if err != nil || strings.TrimSpace(string(output)) != "Success" {
			return "", errors.New("ANDROID_UNINSTALL_UNCONFIRMED")
		}
		if err = transport.verify(ctx); err != nil {
			return "", err
		}
		out, err := transport.run(ctx, []string{"install", "--user", user, request.Artifact}, 2*time.Minute)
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
