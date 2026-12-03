package providers

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
)

type RawObservation struct {
	Projection      contracts.ObservationProjection
	Capture         json.RawMessage `json:"capture"`
	TreeStructure   string
	TreeComplete    *bool
	Tree            []contracts.UINode
	Screenshot      []byte
	AppContext      string
	Viewport        map[string]any
	CaptureSeq      string
	SessionID       string
	KeyboardVisible *bool
}
type Preparation struct {
	Artifact, TestArtifact, TeamID, Transport string
	WorkspaceID                               string
}
type Prepared struct {
	BindingProof map[string]any
	Device       contracts.Device
	Resources    []contracts.ResourceClosure
}
type ResetRequest struct{ Mode, App, Artifact string }

// CaptureOptions carries the consumer's read requirements.
type CaptureOptions struct {
	Keyboard bool
}

// ToolExecutor is the platform's App/installer port, separate from the native
// UI RPC. Its reply describes the actual platform tool, never an invented
// executor response or a test verdict.
type ToolExecutor interface {
	ExecuteTool(context.Context, contracts.Device, contracts.NativeCommand) (contracts.Receipt, error)
}

// A failed endpoint or inventory source cannot erase verified neighbours.
// CompletedKinds establishes absence only for those runtime inventories.
type DiscoveryFailure struct{ Kind, DebugTarget, Code string }
type Discovery struct {
	Devices        []contracts.Device
	CompletedKinds []string
	Failures       []DiscoveryFailure
}

type Provider interface {
	Platform() string
	// Selected known devices let adapters bound per-carrier enrichment to the
	// requested identities. No selection retains complete discovery.
	Discover(context.Context, ...contracts.Device) (Discovery, error)
	ProbeControl(context.Context, contracts.Device) error
	ValidateInstallArtifact(context.Context, contracts.Device, string, string) error
	PreparationAdapter
	AppContext(context.Context, contracts.Device) (string, error)
	Observe(context.Context, contracts.Device, contracts.ObservationProjection, CaptureOptions) (RawObservation, error)
	Execute(context.Context, contracts.Device, contracts.NativeCommand) (contracts.NativeExecutionReply, error)
	SessionStatus(context.Context, contracts.Device) (contracts.NativeExecutionStatus, error)
	StopSession(context.Context, contracts.Device) (contracts.NativeSessionStopResult, error)
	OpenSession(context.Context, contracts.Device) (contracts.NativeHello, error)
	Reset(context.Context, contracts.Device, ResetRequest) (string, error)
	Boot(context.Context, contracts.Device) (string, error)
}
