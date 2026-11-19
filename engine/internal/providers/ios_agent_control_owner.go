package providers

import (
	"context"

	"dev.vilox/engine/internal/contracts"
)

// An owner admits only its frozen bootstrap. It is neither hello success nor
// readiness; a terminal response still belongs to one exact close request.
type IOSAgentControlOwner struct {
	BootstrapSHA256  string                             `json:"bootstrapSha256"`
	Closed           bool                               `json:"closed"`
	TerminalResponse *contracts.IOSAgentControlResponse `json:"terminalResponse,omitempty"`
}

type IOSAgentControlOwnerProvider interface {
	ReadIOSAgentControlOwner(context.Context, contracts.Device, contracts.IOSAgentControlBootstrap) (IOSAgentControlOwner, error)
}

type IOSAgentControlWakeObserver interface {
	IOSAgentWakeNotDelivered(context.Context, contracts.Device, contracts.IOSAgentControlRequest, []byte) (bool, error)
}
