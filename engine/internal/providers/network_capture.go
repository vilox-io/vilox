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
	Owner                   contracts.NativeNetworkCaptureOwner
	AppIDs                  []string
	PlanHash                string
	ActualApps              []contracts.NativeNetworkCaptureApp
	ProxyAddress            string
	DNSAddress              string
	UnderlyingNetworkHandle string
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
