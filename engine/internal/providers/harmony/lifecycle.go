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

func (p *Provider) Input(ctx context.Context, d contracts.Device, c contracts.NativeCommand) (contracts.Receipt, error) {
	if c.Operation != "install" && c.Operation != "reset" && c.Operation != "terminate" {
		return p.PlatformProvider.Input(ctx, d, c)
	}
	app, _ := c.Params["app"].(string)
	r := contracts.Receipt{InputID: c.InputID, PayloadHash: c.PayloadHash, Epoch: c.Epoch, ProviderInstance: c.ProviderInstance, Source: "verified_tool_receipt", At: time.Now().UTC().Format(time.RFC3339Nano)}
	if c.Operation == "install" || c.Operation == "reset" {
		return r, errors.New("HARMONY_INSTALL_DURABLE_SOURCE_REQUIRED")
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
	return r, errors.New("HARMONY_LIFECYCLE_OPERATION_UNSUPPORTED")
}
func (p *Provider) Reset(ctx context.Context, d contracts.Device, r providers.ResetRequest) (string, error) {
	return "", errors.New("HARMONY_INSTALL_DURABLE_SOURCE_REQUIRED")
}

// Official HDC reports an explicit install message; arbitrary occurrences of
// "success" in a file path or error text do not acknowledge installation.
// https://github.com/openharmony/docs/blob/master/zh-cn/application-dev/dfx/hdc.md
// HDC replaces the bm output's newline with a space before formatting this
// message. Only ASCII horizontal whitespace may follow its terminal period.
// https://github.com/openharmony/developtools_hdc/blob/8efffcf2fa2f5d4f997f2de8eb287432959417c8/src/daemon/daemon_app.cpp#L169-L175
func installComplete(output []byte) bool {
	message, _, ok := installMessage(output, "")
	return ok && message == "install bundle successfully."
}
