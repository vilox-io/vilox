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

// CaptureOptions carries the consumer's read requirements. Value-only reads
// need neither unrelated native attributes nor a separate keyboard inventory.
type CaptureOptions struct {
	Keyboard  bool
	Fields    []string
	Selectors []contracts.Selector
}

// CandidateFields is explicit on the wire, including the ordinary complete
// readiness read. A scalar reader supplies its own selector/property union.
func (o CaptureOptions) CandidateFields() []string {
	if len(o.Fields) != 0 {
		return o.Fields
	}
	return []string{"id", "text", "class", "bounds", "enabled", "visible", "checked", "focused", "label", "placeholder", "hint", "role", "selected", "editable", "scrollable", "inputProtection", "keyboardVisible"}
}
func (o CaptureOptions) NeedsVisibility() bool {
	for _, field := range o.CandidateFields() {
		if field == "visible" || field == "keyboardVisible" {
			return true
		}
	}
	return false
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
	ObserveCandidate(context.Context, contracts.Device, CaptureOptions) (contracts.NativeCandidate, error)
	Observe(context.Context, contracts.Device, contracts.ObservationProjection, CaptureOptions) (RawObservation, error)
	Execute(context.Context, contracts.Device, contracts.NativeCommand) (contracts.NativeExecutionReply, error)
	SessionStatus(context.Context, contracts.Device) (contracts.NativeExecutionStatus, error)
	StopSession(context.Context, contracts.Device) (contracts.NativeSessionStopResult, error)
	OpenSession(context.Context, contracts.Device) (contracts.NativeHello, error)
	Reset(context.Context, contracts.Device, ResetRequest) (string, error)
	Boot(context.Context, contracts.Device) (string, error)
}
