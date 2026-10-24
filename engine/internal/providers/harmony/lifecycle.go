package harmony

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
)

func (p *Provider) ExecuteTool(ctx context.Context, d contracts.Device, c contracts.NativeCommand) (contracts.Receipt, error) {
	if c.Operation == "install" || c.Operation == "reset" {
		return contracts.Receipt{}, errors.New("HARMONY_INSTALL_DURABLE_SOURCE_REQUIRED")
	}
	return contracts.Receipt{}, errors.New("HARMONY_NATIVE_OPERATION_REQUIRES_EXECUTION_SESSION")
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
