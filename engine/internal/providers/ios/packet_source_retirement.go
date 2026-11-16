package ios

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"reflect"
	"strconv"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

func validateIOSPacketSourceRequest(d contracts.Device, plan providers.NetworkCapturePlan, owner contracts.NativeNetworkCaptureOwner, hash, controller string, identity contracts.IOSPacketTunnelSourceIdentity) error {
	if d.DeviceID != owner.DeviceID || d.Platform != "ios" || d.Kind != "physical" || controller == "" ||
		plan.IOSPacketTunnelPlan == nil || !reflect.DeepEqual(plan.IOSPacketTunnelPlan.SourceIdentity, identity) {
		return captureProtocol("IOS_PACKET_SOURCE_CONTROLLER_MISMATCH")
	}
	return captureOwnedPlan(plan, owner, hash)
}

func validateIOSPacketSourceFence(q contracts.NativeIOSPacketSourceObserveRequest, r contracts.NativeIOSPacketSourceFenceResult) error {
	if contracts.Validate("NativeIOSPacketSourceFenceResult", r) != nil || r.Owner != q.Owner || r.PlanHash != q.PlanHash ||
		!reflect.DeepEqual(r.SourceIdentity, q.SourceIdentity) || r.Operation.Kind != "source_fence" {
		return captureProtocol("IOS_PACKET_SOURCE_FENCE_INVALID")
	}
	hash := sha256.Sum256([]byte(r.FrontierJson))
	var frontier contracts.IOSPacketSourceFrontierInventory
	if hex.EncodeToString(hash[:]) != r.FrontierSHA256 || contracts.DecodeJSON([]byte(r.FrontierJson), &frontier) != nil ||
		contracts.Validate("IOSPacketSourceFrontierInventory", frontier) != nil || frontier.Owner != q.Owner || frontier.PlanHash != q.PlanHash ||
		!reflect.DeepEqual(frontier.SourceIdentity, q.SourceIdentity) || frontier.FenceRequestID != r.Operation.RequestID {
		return captureProtocol("IOS_PACKET_SOURCE_FRONTIER_INVALID")
	}
	previous := ""
	for _, operation := range frontier.Operations {
		if operation.RequestID <= previous || operation.RequestID == frontier.FenceRequestID {
			return captureProtocol("IOS_PACKET_SOURCE_FRONTIER_INVALID")
		}
		previous = operation.RequestID
	}
	frontierHigh, _ := strconv.ParseInt(frontier.EventHighWatermark, 10, 64)
	high, _ := strconv.ParseInt(r.EventHighWatermark, 10, 64)
	if high < frontierHigh {
		return captureProtocol("IOS_PACKET_SOURCE_FRONTIER_INVALID")
	}
	return nil
}

func (p *Provider) IOSPacketSourceObserve(ctx context.Context, d contracts.Device, plan providers.NetworkCapturePlan, q contracts.NativeIOSPacketSourceObserveRequest) (r contracts.NativeIOSPacketSourceObserveResult, err error) {
	if contracts.Validate("NativeIOSPacketSourceObserveRequest", q) != nil {
		return r, captureProtocol("NATIVE_REQUEST_SHAPE_INVALID")
	}
	if err = validateIOSPacketSourceRequest(d, plan, q.Owner, q.PlanHash, q.ControllerPreparationID, q.SourceIdentity); err != nil {
		return r, err
	}
	agent, err := p.captureAgent(ctx, d)
	if err != nil {
		return r, err
	}
	if agent.ConfigurationPreparationID != q.ControllerPreparationID {
		return r, captureProtocol("IOS_PACKET_SOURCE_CONTROLLER_MISMATCH")
	}
	if err = agent.Call(ctx, "network-capture/source-observe", q, &r); err != nil {
		return r, err
	}
	if contracts.Validate("NativeIOSPacketSourceObserveResult", r) != nil || r.Owner != q.Owner || r.PlanHash != q.PlanHash ||
		r.ControllerPreparationID != q.ControllerPreparationID || r.RequestID != q.RequestID || !reflect.DeepEqual(r.SourceIdentity, q.SourceIdentity) {
		return r, captureProtocol("IOS_PACKET_SOURCE_OBSERVATION_INVALID")
	}
	if err = captureResult(r.Capture, plan, q.RequestID, "status"); err != nil {
		return r, err
	}
	if r.Fence.Operation.RequestID != "" {
		err = validateIOSPacketSourceFence(q, r.Fence)
	}
	return r, err
}

func (p *Provider) IOSPacketSourceFence(ctx context.Context, d contracts.Device, plan providers.NetworkCapturePlan, q contracts.NativeIOSPacketSourceFenceRequest, admit func() error) (r contracts.NativeIOSPacketSourceFenceResult, err error) {
	if contracts.Validate("NativeIOSPacketSourceFenceRequest", q) != nil {
		return r, captureProtocol("NATIVE_REQUEST_SHAPE_INVALID")
	}
	if err = validateIOSPacketSourceRequest(d, plan, q.Owner, q.PlanHash, q.ControllerPreparationID, q.SourceIdentity); err != nil {
		return r, err
	}
	if err = p.captureSourceController(ctx, d, q.ControllerPreparationID, "source-fence", q, &r, admit); err != nil {
		return r, err
	}
	observation := contracts.NativeIOSPacketSourceObserveRequest{ProtocolVersion: q.ProtocolVersion, Owner: q.Owner, PlanHash: q.PlanHash, ControllerPreparationID: q.ControllerPreparationID, SourceIdentity: q.SourceIdentity, RequestID: q.RequestID}
	if err = validateIOSPacketSourceFence(observation, r); err != nil {
		return r, err
	}
	var frontier contracts.IOSPacketSourceFrontierInventory
	if contracts.DecodeJSON([]byte(r.FrontierJson), &frontier) != nil || frontier.HostStopRequestID != q.HostStopRequestID || r.Operation.RequestID != q.RequestID || r.ControllerPreparationID != q.ControllerPreparationID {
		return r, captureProtocol("IOS_PACKET_SOURCE_FRONTIER_INVALID")
	}
	return r, nil
}

func (p *Provider) IOSPacketSourceEvents(ctx context.Context, d contracts.Device, q contracts.NativeIOSPacketSourceEventsRequest) (r contracts.NativeNetworkCaptureEventsResult, err error) {
	if contracts.Validate("NativeIOSPacketSourceEventsRequest", q) != nil || d.Platform != "ios" || d.Kind != "physical" ||
		d.DeviceID != q.Owner.DeviceID || q.ControllerPreparationID == "" {
		return r, captureProtocol("NATIVE_REQUEST_SHAPE_INVALID")
	}
	agent, err := p.captureAgent(ctx, d)
	if err != nil {
		return r, err
	}
	if agent.ConfigurationPreparationID != q.ControllerPreparationID {
		return r, captureProtocol("IOS_PACKET_SOURCE_CONTROLLER_MISMATCH")
	}
	if err = agent.Call(ctx, "network-capture/source-events", q, &r); err != nil {
		return r, err
	}
	return r, validateCaptureEvents(q.Owner, q.After, q.Limit, r)
}

func (p *Provider) IOSPacketSourceRetirement(ctx context.Context, d contracts.Device, plan providers.NetworkCapturePlan, q contracts.NativeIOSPacketSourceRetirementRequest, admit func() error) (r contracts.NativeNetworkCaptureResult, err error) {
	if contracts.Validate("NativeIOSPacketSourceRetirementRequest", q) != nil || q.RequestID != q.Proof.RequestID {
		return r, captureProtocol("NATIVE_REQUEST_SHAPE_INVALID")
	}
	if err = validateIOSPacketSourceRequest(d, plan, q.Owner, q.PlanHash, q.ControllerPreparationID, q.SourceIdentity); err != nil {
		return r, err
	}
	if err = p.captureSourceController(ctx, d, q.ControllerPreparationID, "source-retirement", q, &r, admit); err != nil {
		return r, err
	}
	return r, captureResult(r, plan, q.RequestID, "source_retirement")
}
