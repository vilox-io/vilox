package providers

import (
	"context"
	"dev.vilox/engine/internal/contracts"
)

// Agent control is a paired platform service, not a UI executor or an IP data
// carrier. Only Authority constructs these internal tool requests.
type IOSAgentControlResponsePending struct{}

func (*IOSAgentControlResponsePending) Error() string {
	return "IOS_AGENT_CONTROL_RESPONSE_NOT_PUBLISHED"
}

// The original Stop has a durable mailbox intent but never passed its local
// foreground ownership gate. Close may continue that exact first dispatch.
type IOSAgentStopNotDispatched struct{}

func (*IOSAgentStopNotDispatched) Error() string { return "IOS_AGENT_STOP_NOT_DISPATCHED" }

type IOSAgentControlTool struct {
	Stage                string `json:"stage"`
	ControlPreparationID string `json:"controlPreparationId"`
	RequestID            string `json:"requestId"`
	Source               string `json:"source,omitempty"`
	SHA256               string `json:"sha256,omitempty"`
}
type IOSAgentControlProvider interface {
	PlanIOSAgentControl(context.Context, contracts.PreparationRecord, string) (contracts.PreparationRecord, error)
	InitializeIOSAgentControl(context.Context, contracts.PreparationRecord) (contracts.IOSAgentControlBootstrap, error)
	VerifyProvisionedIOSAgent(context.Context, contracts.PreparationRecord, contracts.PreparationRecord) (string, error)
	ReadIOSAgentControl(context.Context, contracts.Device, contracts.IOSAgentControlRequest) (contracts.IOSAgentControlResponse, error)
	ReadIOSAgentJournal(context.Context, contracts.Device, string, any, any) error
}
