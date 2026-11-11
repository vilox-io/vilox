package providers

import (
	"context"

	"dev.vilox/engine/internal/contracts"
)

// NetworkCapturePlan is the Engine's frozen native observation. Before a lost
// prepare is reconciled, PlanHash and ActualApps are absent; the requested AppIDs
// and endpoints still fix the only plan that status may discover. Native owns
// UID resolution and the opaque PlanHash. UI execution sessions are unrelated.
type NetworkCapturePlan struct {
	Platform                string
	Owner                   contracts.NativeNetworkCaptureOwner
	AppIDs                  []string
	PlanHash                string
	ActualApps              []contracts.NativeNetworkCaptureApp
	ProxyAddress            string
	DNSAddress              string
	UnderlyingNetworkHandle string
	NetworkID               int64
	CarrierAddress          string
	CarrierToken            string
}

// NetworkCaptureAdapter is optional. Calls use an already prepared native
// carrier; no method implicitly opens consent UI or chains another method on
// the caller's behalf. Lost mutation replies are reconciled only by
// the owner issuing Status with that original request ID.
type NetworkCaptureAdapter interface {
	NetworkCapturePrepare(context.Context, contracts.Device, contracts.NativeNetworkCapturePrepareRequest) (contracts.NativeNetworkCaptureResult, error)
	NetworkCaptureConsent(context.Context, contracts.Device, NetworkCapturePlan, contracts.NativeNetworkCaptureMutationRequest) (contracts.NativeNetworkCaptureResult, error)
	NetworkCaptureStart(context.Context, contracts.Device, NetworkCapturePlan, contracts.NativeNetworkCaptureMutationRequest) (contracts.NativeNetworkCaptureResult, error)
	NetworkCaptureStatus(context.Context, contracts.Device, NetworkCapturePlan, contracts.NativeNetworkCaptureStatusRequest) (contracts.NativeNetworkCaptureResult, error)
	NetworkCaptureStop(context.Context, contracts.Device, NetworkCapturePlan, contracts.NativeNetworkCaptureStopRequest) (contracts.NativeNetworkCaptureResult, error)
	NetworkCaptureEvents(context.Context, contracts.Device, contracts.NativeNetworkCaptureEventsRequest) (contracts.NativeNetworkCaptureEventsResult, error)
}

// NetworkCaptureRoutingAdapter reads current native routing without creating a
// capture. It is independent so manual capture adapters need not discover routes.
type NetworkCaptureRoutingAdapter interface {
	NetworkCaptureRouting(context.Context, contracts.Device, contracts.NativeNetworkCaptureRoutingRequest) (contracts.NativeNetworkCaptureRoutingResult, error)
}

// SourceRetirementAuthorization is an internal, persisted closure intent. It
// authorizes one exact shared source, never an arbitrary bundle or process.
type SourceRetirementAuthorization struct {
	WorkspaceID          string
	SessionID            string
	CaptureID            string
	Generation           string
	PlanHash             string
	StopRequestID        string
	RequestID            string
	PreparationID        string
	ConnectionGeneration string
	SourceResourceID     string
	FenceProofRef        string
}

// PreparationSourceLifecycle is composed by the Engine. Dependency IO happens
// outside the Authority device lane, before its transport/source is destroyed.
type PreparationSourceLifecycle interface {
	BeforeExecutorRetirement(context.Context, contracts.PreparationRecord, contracts.Device, ExecutorReplacementScope) error
	AfterExecutorRetirement(context.Context, contracts.PreparationRecord, contracts.Device, ExecutorReplacementScope, string) error
	BeforePreparationClose(context.Context, contracts.PreparationRecord, contracts.Device, *SourceRetirementAuthorization) error
	BeforePreparationSourceClose(context.Context, contracts.PreparationRecord, contracts.ResourceClosure, SourceRetirementAuthorization) error
	AfterPreparationSourceClose(context.Context, contracts.PreparationRecord, contracts.ResourceClosure, *SourceRetirementAuthorization) error
}

// SourceTerminationReceipt separates the formal stop acknowledgement, actual
// process exit and system observation. Unknown OS state is not disconnection.
type SourceTerminationReceipt struct {
	PreparationID       string `json:"preparationId"`
	SourceResourceID    string `json:"sourceResourceId"`
	DeviceID            string `json:"deviceId"`
	PlatformIdentityRef string `json:"platformIdentityRef"`
	BootIdentity        string `json:"bootIdentity"`
	BundleID            string `json:"bundleId"`
	StopOutput          string `json:"stopOutput"`
	ProcessInventory    string `json:"processInventory"`
	ProcessExited       bool   `json:"processExited"`
	PlatformState       string `json:"platformState"`
	PlatformOutput      string `json:"platformOutput"`
	ObservedAt          string `json:"observedAt"`
}

type PreparationCaptureSourceCloser interface {
	TerminatePreparationCaptureSource(context.Context, contracts.PreparationRecord, contracts.ResourceClosure, contracts.Device, func() error) (SourceTerminationReceipt, error)
	ObservePreparationCaptureSource(context.Context, contracts.PreparationRecord, contracts.ResourceClosure, contracts.Device, SourceTerminationReceipt) (SourceTerminationReceipt, error)
}

type NetworkCaptureSourceAdapter interface {
	NetworkCaptureSourceFence(context.Context, contracts.Device, NetworkCapturePlan, contracts.NativeNetworkCaptureSourceFenceRequest, func() error) (contracts.NativeNetworkCaptureSourceFenceResult, error)
	NetworkCaptureSourceRetirement(context.Context, contracts.Device, NetworkCapturePlan, contracts.NativeNetworkCaptureSourceRetirementRequest, func() error) (contracts.NativeNetworkCaptureResult, error)
}
