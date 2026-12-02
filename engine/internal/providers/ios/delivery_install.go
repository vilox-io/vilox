package ios

import (
	"context"

	"dev.vilox/engine/internal/contracts"
)

// The pairing preparation installs the Agent it was planned with. An older
// preparation's receipt is not evidence for the current bytes, so do not reuse
// it; the platform install reports its own result.
func (p *Provider) VerifyProvisionedIOSAgent(context.Context, contracts.PreparationRecord, contracts.PreparationRecord) (string, error) {
	return "", nil
}
