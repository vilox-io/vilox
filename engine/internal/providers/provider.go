package providers

import (
	"context"

	"github.com/vilox-io/vilox/engine/contracts"
)

// RawObservation is the strict native observe reply. Combined reads share
// a capture sequence, but the tree and pixels are sampled sequentially.
type RawObservation struct {
	ResponseWaitMs   int64  `json:"-"`
	ResponseBytes    int64  `json:"-"`
	ResponseLength   int64  `json:"-"`
	ResponseStage    string `json:"-"`
	ScreenReadMs     *int64 `json:"screenReadMs,omitempty"`
	ScreenEncodeMs   *int64 `json:"screenEncodeMs,omitempty"`
	ResponseReadMs   int64  `json:"-"`
	ResponseDecodeMs int64  `json:"-"`
	Projection       contracts.ObservationProjection
	TreeStructure    string
	TreeComplete     *bool
	Tree             []contracts.UINode
	Screenshot       []byte
	AppContext       string
	Viewport         map[string]any
	CaptureSeq       string
	SessionID        string
	KeyboardVisible  *bool
}
type Preparation struct {
	Artifact, TestArtifact, TeamID, Transport string
	WorkspaceID                               string
}
type Prepared struct {
	Device contracts.Device
}
type ResetRequest struct{ Mode, App, Artifact string }

// CaptureOptions carries the consumer's read requirements.
type CaptureOptions struct {
	Keyboard bool
	// An expired condition can leave its last SDK read in flight.
	WaitForReadIdle bool
	// FollowForeground asks the executor to read the application currently in
	// the foreground instead of its case-pinned application. Case execution
	// leaves this false so ordinary AppContext assertions remain pinned.
	FollowForeground bool
	// ExternalRecovery tells the registry that the caller owns the device-side
	// observation slot and will recover a proven-dead runner after releasing it.
	// Run-internal reads leave this false so their existing transparent recovery
	// remains unchanged.
	ExternalRecovery bool
}

// A failed endpoint or inventory source cannot erase verified neighbours.
type DiscoveryFailure struct{ Kind, DebugTarget, Source, Code, Message string }
type Discovery struct {
	Devices  []contracts.Device
	Failures []DiscoveryFailure
}

type Provider interface {
	Platform() string
	// Selected known devices let adapters bound per-carrier enrichment to the
	// requested identities. No selection retains complete discovery.
	Discover(context.Context, ...contracts.Device) (Discovery, error)
	PreparationAdapter
	AppContext(context.Context, contracts.Device) (string, error)
	Observe(context.Context, contracts.Device, contracts.ObservationProjection, CaptureOptions) (RawObservation, error)
	Execute(context.Context, contracts.Device, contracts.NativeCommand) (contracts.NativeExecutionReply, error)
	Reset(context.Context, contracts.Device, ResetRequest) error
	SetDeviceProxy(context.Context, contracts.Device, string) error
	ClearDeviceProxy(context.Context, contracts.Device) error
	// InstallDeviceCA drives the platform's certificate trust path for the
	// capture host CA. Platforms that cannot write the system trust store
	// programmatically (physical Android/iOS, and HarmonyOS whose store is
	// system-only) report installed=false; the caller surfaces the manual step.
	InstallDeviceCA(context.Context, contracts.Device, string) (bool, error)
}
