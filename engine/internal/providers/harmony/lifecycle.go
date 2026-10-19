package harmony

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
	"regexp"
	"strings"
	"time"
)

func (p *Provider) install(ctx context.Context, d contracts.Device, app, artifact string) (string, error) {
	id, e := hapIdentity(artifact)
	if e != nil || id != app {
		return "", errors.New("FROZEN_HAP_BUNDLE_ID_MISMATCH")
	}
	if e = p.verifyDeviceIdentity(ctx, d); e != nil {
		return "", e
	}
	output, e := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", providers.DebugTarget(d), "install", "-r", artifact}, Timeout: 2 * time.Minute})
	if e != nil || !installComplete(output) {
		return "", errors.New("HARMONY_INSTALL_RECEIPT_UNCONFIRMED")
	}
	if e = p.verifyDeviceIdentity(ctx, d); e != nil {
		return "", e
	}
	return "hdc-install:" + app, nil
}
func (p *Provider) Input(ctx context.Context, d contracts.Device, c contracts.NativeCommand) (contracts.Receipt, error) {
	if c.Operation != "install" && c.Operation != "reset" && c.Operation != "terminate" {
		return p.PlatformProvider.Input(ctx, d, c)
	}
	app, _ := c.Params["app"].(string)
	artifact, _ := c.Params["artifact"].(string)
	r := contracts.Receipt{InputID: c.InputID, PayloadHash: c.PayloadHash, Epoch: c.Epoch, ProviderInstance: c.ProviderInstance, Source: "verified_tool_receipt", At: time.Now().UTC().Format(time.RFC3339Nano)}
	if c.Operation == "install" || c.Operation == "reset" {
		id, err := hapIdentity(artifact)
		mode, _ := c.Params["mode"].(string)
		if err != nil || id != app || c.Operation == "reset" && mode != "reinstall" {
			r.Outcome = "rejected_before_effect"
			r.TerminalBasis = "Frozen replacement HAP or reset mode rejected before tool dispatch"
			return r, nil
		}
	}
	if e := p.verifyDeviceIdentity(ctx, d); e != nil {
		r.Outcome = "rejected_before_effect"
		r.TerminalBasis = "Selected Harmony carrier did not match canonical hardware before tool dispatch"
		return r, nil
	}
	if c.Operation == "terminate" {
		if !regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.]+$`).MatchString(app) {
			r.Outcome = "rejected_before_effect"
			r.TerminalBasis = "App identity rejected before tool"
			return r, nil
		}
		output, e := p.shell(ctx, d, []string{"aa", "force-stop", app})
		if e != nil || !strings.Contains(string(output), "force stop process successfully.") {
			return r, errors.New("HARMONY_TERMINATION_TOOL_UNCONFIRMED")
		}
		if e = p.verifyDeviceIdentity(ctx, d); e != nil {
			return r, e
		}
		r.Outcome = "native_settled_ok"
		r.TerminalBasis = "AbilityManager force-stop tool completion; per-operation G3 gate required"
		return r, nil
	}
	var proof string
	var e error
	if c.Operation == "install" {
		proof, e = p.install(ctx, d, app, artifact)
	} else {
		mode, _ := c.Params["mode"].(string)
		proof, e = p.Reset(ctx, d, providers.ResetRequest{Mode: mode, App: app, Artifact: artifact})
	}
	if e != nil {
		return r, e
	}
	r.Outcome = "native_settled_ok"
	r.TerminalBasis = proof
	return r, nil
}
func (p *Provider) Reset(ctx context.Context, d contracts.Device, r providers.ResetRequest) (string, error) {
	if r.Mode != "reinstall" || r.Artifact == "" || r.App == "" {
		return "", errors.New("HARMONY_RESET_REINSTALL_REQUIRES_FROZEN_HAP")
	}
	// Validate replacement identity before the destructive half of reinstall.
	if id, err := hapIdentity(r.Artifact); err != nil || id != r.App {
		return "", errors.New("FROZEN_HAP_BUNDLE_ID_MISMATCH")
	}
	if err := p.verifyDeviceIdentity(ctx, d); err != nil {
		return "", err
	}
	output, e := p.shell(ctx, d, []string{"bm", "uninstall", "-n", r.App})
	if e != nil || !regexp.MustCompile(`(?m)^uninstall bundle successfully\.\r?$`).Match(output) {
		return "", errors.New("HARMONY_UNINSTALL_RECEIPT_UNCONFIRMED")
	}
	return p.install(ctx, d, r.App, r.Artifact)
}

// Official HDC reports an explicit install message; arbitrary occurrences of
// "success" in a file path or error text do not acknowledge installation.
// https://github.com/openharmony/docs/blob/master/zh-cn/application-dev/dfx/hdc.md
// HDC replaces the bm output's newline with a space before formatting this
// message. Only ASCII horizontal whitespace may follow its terminal period.
// https://github.com/openharmony/developtools_hdc/blob/8efffcf2fa2f5d4f997f2de8eb287432959417c8/src/daemon/daemon_app.cpp#L169-L175
func installComplete(output []byte) bool {
	return regexp.MustCompile(`(?m)msg:install bundle successfully\.[ \t]*(?:\][ \t]*)?\r?$`).Match(output)
}
