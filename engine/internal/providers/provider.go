package providers

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
)

type RawObservation struct {
	Capture          json.RawMessage `json:"capture"`
	TreeStructure    string
	TreeComplete     *bool
	Tree             []contracts.UINode
	Screenshot       []byte
	AppContext       string
	Viewport         map[string]any
	CaptureSeq       string
	ProviderInstance string
	Epoch            string
	KeyboardVisible  *bool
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
	Discover(context.Context) (Discovery, error)
	ProbeControl(context.Context, contracts.Device) error
	ValidateInstallArtifact(context.Context, contracts.Device, string, string) error
	PreparationAdapter
	ObserveCandidate(context.Context, contracts.Device) (contracts.NativeCandidate, error)
	Observe(context.Context, contracts.Device) (RawObservation, error)
	Input(context.Context, contracts.Device, contracts.NativeCommand) (contracts.Receipt, error)
	Fence(context.Context, contracts.Device, string) (contracts.JournalProof, error)
	Journal(context.Context, contracts.Device) (contracts.JournalProof, error)
	Reset(context.Context, contracts.Device, ResetRequest) (string, error)
	Boot(context.Context, contracts.Device) (string, error)
}
