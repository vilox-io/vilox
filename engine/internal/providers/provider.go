package providers

import (
	"context"
	"dev.vilox/engine/internal/contracts"
)

type RawObservation struct {
	Tree             []contracts.UINode
	Screenshot       []byte
	AppContext       string
	Viewport         map[string]any
	CaptureSeq       string
	ProviderInstance string
	Epoch            string
}
type Preparation struct {
	Artifact, TestArtifact, TeamID, Transport, Endpoint, CARef, ServerName string
	WorkspaceID                                                            string
}
type Prepared struct {
	BindingProof map[string]any
	Device       contracts.Device
	Resources    []contracts.ResourceClosure
}
type ResetRequest struct{ Mode, App, Artifact string }

type Provider interface {
	Platform() string
	Discover(context.Context) ([]contracts.Device, error)
	ProbeControl(context.Context, contracts.Device) error
	PreparationAdapter
	Observe(context.Context, contracts.Device) (RawObservation, error)
	Input(context.Context, contracts.Device, contracts.NativeCommand) (contracts.Receipt, error)
	Fence(context.Context, contracts.Device, string) (contracts.JournalProof, error)
	Journal(context.Context, contracts.Device) (contracts.JournalProof, error)
	Reset(context.Context, contracts.Device, ResetRequest) (string, error)
	Boot(context.Context, contracts.Device) (string, error)
}
