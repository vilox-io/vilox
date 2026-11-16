package harmony

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

// This is an explicitly scoped mutation admission, not a relaxed status path.
// The current prepared controller is independent from the old capture owner.
func (p *Provider) captureSourceController(ctx context.Context, d contracts.Device, owner contracts.NativeNetworkCaptureOwner, controller string, method string, q, result any, admit func() error) error {
	if scope, ok := ctx.Value(sourceCarrierKey{}).(*sourceCarrier); ok {
		if controller != scope.source.PreparationID || method != "fence" {
			return captureProtocol("HARMONY_SOURCE_CARRIER_METHOD_DENIED")
		}
		return p.callSourceCarrier(ctx, scope, d, owner, method, q, result, admit)
	}
	if d.Platform != "harmony" || d.DeviceID != owner.DeviceID || controller == "" || d.PreparationID == "" || d.ConnectionGeneration == "" || d.BootIdentity == "" || admit == nil {
		return captureProtocol("NETWORK_CAPTURE_SOURCE_CONTROLLER_MISMATCH")
	}
	boot, err := p.bootFromNative(ctx, d, true)
	if err != nil {
		return err
	}
	if boot != d.BootIdentity {
		return captureProtocol("HARMONY_CAPTURE_OBSERVATION_IDENTITY_CHANGED")
	}
	agent, err := p.Registry.Get(d)
	if err != nil {
		return err
	}
	if agent.ConfigurationPreparationID != controller {
		return captureProtocol("NETWORK_CAPTURE_SOURCE_CONTROLLER_MISMATCH")
	}
	if agent.ConnectionGeneration() != d.ConnectionGeneration {
		return captureProtocol("HARMONY_CAPTURE_OBSERVATION_BINDING_CHANGED")
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = admit(); err != nil {
		return err
	}
	return agent.Call(ctx, "network-capture/"+method, q, result)
}

func (p *Provider) NetworkCaptureSourceFence(ctx context.Context, d contracts.Device, plan providers.NetworkCapturePlan, q contracts.NativeNetworkCaptureSourceFenceRequest, admit func() error) (r contracts.NativeNetworkCaptureSourceFenceResult, err error) {
	if contracts.Validate("NativeNetworkCaptureSourceFenceRequest", q) != nil {
		return r, captureProtocol("NATIVE_REQUEST_SHAPE_INVALID")
	}
	if err = capturePlanRequest(plan, q.Owner, q.PlanHash); err != nil {
		return r, err
	}
	if err = p.captureSourceController(ctx, d, q.Owner, q.ControllerPreparationID, "fence", q, &r, admit); err != nil {
		return r, err
	}
	if contracts.Validate("NativeNetworkCaptureSourceFenceResult", r) != nil || r.Owner != q.Owner || r.PlanHash != q.PlanHash || r.StopRequestID != q.StopRequestID || r.ControllerPreparationID != q.ControllerPreparationID || r.Operation.RequestID != q.RequestID || r.Operation.Kind != "source_fence" || r.Operation.State != "completed" {
		return r, captureProtocol("NETWORK_CAPTURE_SOURCE_FENCE_INVALID")
	}
	return r, nil
}

func (p *Provider) NetworkCaptureSourceRetirement(ctx context.Context, d contracts.Device, plan providers.NetworkCapturePlan, q contracts.NativeNetworkCaptureSourceRetirementRequest, admit func() error) (r contracts.NativeNetworkCaptureResult, err error) {
	if contracts.Validate("NativeNetworkCaptureSourceRetirementRequest", q) != nil {
		return r, captureProtocol("NATIVE_REQUEST_SHAPE_INVALID")
	}
	if err = capturePlanRequest(plan, q.Owner, q.PlanHash); err != nil {
		return r, err
	}
	if q.ControllerPreparationID == q.SourceTermination.PreparationID || q.RequestID != q.SourceTermination.RequestID {
		return r, captureProtocol("NETWORK_CAPTURE_SOURCE_CONTROLLER_MISMATCH")
	}
	if err = p.captureSourceController(ctx, d, q.Owner, q.ControllerPreparationID, "retire-source", q, &r, admit); err != nil {
		return r, err
	}
	if contracts.Validate("NativeNetworkCaptureResult", r) != nil {
		return r, captureProtocol("NETWORK_CAPTURE_REPLY_INVALID")
	}
	return r, captureResult(r, plan, q.RequestID, "source_retirement")
}
