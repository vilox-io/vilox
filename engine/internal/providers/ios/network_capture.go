package ios

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"reflect"
	"strconv"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

var _ providers.NetworkCaptureAdapter = (*Provider)(nil)
var _ providers.NetworkCaptureRoutingAdapter = (*Provider)(nil)
var _ providers.NetworkCaptureSourceAdapter = (*Provider)(nil)

func captureProtocol(code string) error { return &providers.ProtocolError{Code: code} }

func (p *Provider) captureAgent(ctx context.Context, d contracts.Device) (*providers.Agent, error) {
	if d.Platform != "ios" || d.PreparationID == "" || d.ConnectionGeneration == "" {
		return nil, captureProtocol("IOS_CAPTURE_CONTROL_NOT_PREPARED")
	}
	agent, err := p.Registry.Get(d)
	if err != nil {
		return nil, err
	}
	if agent.ConnectionGeneration() != d.ConnectionGeneration {
		return nil, providers.ErrNativeControlIdentityChanged
	}
	var hello contracts.NativeHello
	if err = agent.Call(ctx, "hello", contracts.NativeHelloRequest{DeviceID: d.DeviceID}, &hello); err != nil {
		return nil, err
	}
	if providers.ValidateHello(hello, d) != nil || hello.Session.SessionID != d.SessionID {
		return nil, providers.ErrNativeControlIdentityChanged
	}
	return agent, nil
}

func (p *Provider) captureCall(ctx context.Context, d contracts.Device, owner contracts.NativeNetworkCaptureOwner, method string, q, result any) error {
	if d.DeviceID != owner.DeviceID || contracts.Validate("NativeNetworkCaptureOwner", owner) != nil {
		return captureProtocol("NETWORK_CAPTURE_OWNER_MISMATCH")
	}
	if d.Kind != "physical" && (method == "prepare" || method == "consent" || method == "start") {
		return captureProtocol("IOS_SIMULATOR_PACKET_TUNNEL_UNSUPPORTED")
	}
	agent, err := p.captureAgent(ctx, d)
	if err != nil {
		return err
	}
	return agent.Call(ctx, "network-capture/"+method, q, result)
}

func capturePlanRequest(plan providers.NetworkCapturePlan, owner contracts.NativeNetworkCaptureOwner, hash string) error {
	if plan.Platform != "ios" || plan.Owner != owner || plan.PlanHash == "" || plan.PlanHash != hash ||
		plan.IOSPacketTunnelPlan == nil || len(plan.AppIDs) != 0 || len(plan.ActualApps) != 0 ||
		plan.ProxyAddress != "" || plan.DNSAddress != "" || plan.NetworkID != 0 || plan.UnderlyingNetworkHandle != "" {
		return captureProtocol("NETWORK_CAPTURE_FROZEN_PLAN_MISMATCH")
	}
	return nil
}

func captureResult(r contracts.NativeNetworkCaptureResult, plan providers.NetworkCapturePlan, requestID, kind string) error {
	if contracts.Validate("NativeNetworkCaptureResult", r) != nil || r.Platform != "ios" || plan.Platform != "ios" ||
		(contracts.NativeNetworkCaptureOwner{DeviceID: r.DeviceID, PreparationID: r.PreparationID, NetworkSessionID: r.NetworkSessionID, RouteID: r.RouteID, CaptureID: r.CaptureID, Generation: r.Generation}) != plan.Owner {
		return captureProtocol("NETWORK_CAPTURE_REPLY_OWNER_MISMATCH")
	}
	if len(r.ActualApps) != 0 || r.AppScopeApplied || r.ProxyAddress != "" || r.DnsAddress != "" || r.NetworkID != 0 || r.UnderlyingNetworkHandle != "" || r.CarrierAddress != "" {
		return captureProtocol("IOS_CAPTURE_CONNECTION_SCOPE_REQUIRED")
	}
	if r.State == "unknown" {
		if kind != "status" || r.Permission != "unknown" || r.PlanHash != "" || r.IosPacketTunnel != nil ||
			r.SystemConsent != nil || r.AdmissionProof != nil || r.Operation != (contracts.NativeNetworkCaptureOperation{}) ||
			r.TunClosed || r.ProducersRetired || r.EventHighWatermark != "0" {
			return captureProtocol("NETWORK_CAPTURE_UNKNOWN_FACTS_INVALID")
		}
		return nil
	}
	if plan.IOSPacketTunnelPlan == nil || r.PlanHash == "" || plan.PlanHash != "" && plan.PlanHash != r.PlanHash ||
		r.IosPacketTunnel == nil || !reflect.DeepEqual(r.IosPacketTunnel.SourceIdentity, plan.IOSPacketTunnelPlan.SourceIdentity) {
		return captureProtocol("NETWORK_CAPTURE_REPLY_PLAN_MISMATCH")
	}
	operation := r.Operation
	if r.IosForegroundHandoff != nil && r.IosForegroundHandoff.RequestID != operation.RequestID {
		return captureProtocol("IOS_CAPTURE_FOREGROUND_REQUEST_MISMATCH")
	}
	if kind == "status" {
		if operation == (contracts.NativeNetworkCaptureOperation{}) && plan.PlanHash != "" {
			return nil
		}
		if requestID == "" || operation.RequestID != requestID || plan.PlanHash == "" && operation.Kind != "prepare" {
			return captureProtocol("NETWORK_CAPTURE_REPLY_OPERATION_MISMATCH")
		}
	} else if operation.RequestID != requestID || operation.Kind != kind {
		return captureProtocol("NETWORK_CAPTURE_REPLY_OPERATION_MISMATCH")
	}
	if r.State == "active" && (r.Permission != "granted" || r.TunClosed || r.ProducersRetired) {
		return captureProtocol("IOS_CAPTURE_ACTIVE_FACTS_INVALID")
	}
	if r.State == "closed" {
		proof := r.AdmissionProof
		if proof == nil || proof.Generation != plan.Owner.Generation || proof.PlanHash != r.PlanHash ||
			r.IosPacketTunnel.ConfigurationRestoredHash != plan.IOSPacketTunnelPlan.ConfigurationBaselineHash {
			return captureProtocol("NETWORK_CAPTURE_REPLY_ADMISSION_INVALID")
		}
		switch proof.Basis {
		case "fenced_before_admission", "admitted_producers_drained":
			if proof.StopRequestID == "" || operation.Kind == "stop" && (operation.State != "completed" || operation.RequestID != proof.StopRequestID) {
				return captureProtocol("NETWORK_CAPTURE_REPLY_ADMISSION_INVALID")
			}
		case "source_terminated_and_generation_fenced":
			if proof.SourceTermination == nil || contracts.Validate("CaptureSourceTerminationProof", proof.SourceTermination) != nil {
				return captureProtocol("NETWORK_CAPTURE_REPLY_ADMISSION_INVALID")
			}
		default:
			return captureProtocol("NETWORK_CAPTURE_REPLY_ADMISSION_INVALID")
		}
	} else if r.AdmissionProof != nil {
		return captureProtocol("NETWORK_CAPTURE_REPLY_ADMISSION_INVALID")
	}
	return nil
}

func (p *Provider) NetworkCapturePrepare(ctx context.Context, d contracts.Device, q contracts.NativeNetworkCapturePrepareRequest) (r contracts.NativeNetworkCaptureResult, err error) {
	if q.Platform != "ios" || contracts.Validate("NativeNetworkCapturePrepareRequest", q) != nil {
		return r, captureProtocol("NETWORK_CAPTURE_REQUEST_PLATFORM_MISMATCH")
	}
	if err = p.captureCall(ctx, d, q.Owner, "prepare", q, &r); err != nil {
		return r, err
	}
	plan := providers.NetworkCapturePlan{Platform: "ios", Owner: q.Owner, IOSPacketTunnelPlan: q.IosPacketTunnelPlan, CarrierToken: q.CarrierToken}
	return r, captureResult(r, plan, q.RequestID, "prepare")
}

func (p *Provider) captureMutation(ctx context.Context, d contracts.Device, plan providers.NetworkCapturePlan, q contracts.NativeNetworkCaptureMutationRequest, kind string) (r contracts.NativeNetworkCaptureResult, err error) {
	if err = capturePlanRequest(plan, q.Owner, q.PlanHash); err != nil {
		return r, err
	}
	if contracts.Validate("NativeNetworkCaptureMutationRequest", q) != nil || kind == "consent" && q.IosConnectionAuthorization == nil {
		return r, captureProtocol("IOS_CAPTURE_CONNECTION_APPROVAL_REQUIRED")
	}
	if err = p.captureCall(ctx, d, q.Owner, kind, q, &r); err != nil {
		return r, err
	}
	return r, captureResult(r, plan, q.RequestID, kind)
}

func (p *Provider) NetworkCaptureConsent(ctx context.Context, d contracts.Device, plan providers.NetworkCapturePlan, q contracts.NativeNetworkCaptureMutationRequest) (contracts.NativeNetworkCaptureResult, error) {
	return p.captureMutation(ctx, d, plan, q, "consent")
}
func (p *Provider) NetworkCaptureStart(ctx context.Context, d contracts.Device, plan providers.NetworkCapturePlan, q contracts.NativeNetworkCaptureMutationRequest) (contracts.NativeNetworkCaptureResult, error) {
	return p.captureMutation(ctx, d, plan, q, "start")
}
func (p *Provider) NetworkCaptureStop(ctx context.Context, d contracts.Device, plan providers.NetworkCapturePlan, q contracts.NativeNetworkCaptureStopRequest) (r contracts.NativeNetworkCaptureResult, err error) {
	if err = capturePlanRequest(plan, q.Owner, q.PlanHash); err != nil {
		return r, err
	}
	if contracts.Validate("NativeNetworkCaptureStopRequest", q) != nil {
		return r, captureProtocol("NATIVE_REQUEST_SHAPE_INVALID")
	}
	if err = p.captureCall(ctx, d, q.Owner, "stop", q, &r); err != nil {
		return r, err
	}
	return r, captureResult(r, plan, q.RequestID, "stop")
}
func (p *Provider) NetworkCaptureStatus(ctx context.Context, d contracts.Device, plan providers.NetworkCapturePlan, q contracts.NativeNetworkCaptureStatusRequest) (r contracts.NativeNetworkCaptureResult, err error) {
	if contracts.Validate("NativeNetworkCaptureStatusRequest", q) != nil || plan.Platform != "ios" || plan.Owner != q.Owner ||
		plan.IOSPacketTunnelPlan == nil || plan.PlanHash == "" && q.RequestID == "" || q.WaitForSettlement && q.RequestID == "" {
		return r, captureProtocol("NETWORK_CAPTURE_FROZEN_PLAN_MISMATCH")
	}
	if err = p.captureCall(ctx, d, q.Owner, "status", q, &r); err != nil {
		return r, err
	}
	return r, captureResult(r, plan, q.RequestID, "status")
}
func (p *Provider) NetworkCaptureEvents(ctx context.Context, d contracts.Device, q contracts.NativeNetworkCaptureEventsRequest) (r contracts.NativeNetworkCaptureEventsResult, err error) {
	if contracts.Validate("NativeNetworkCaptureEventsRequest", q) != nil {
		return r, captureProtocol("NATIVE_REQUEST_SHAPE_INVALID")
	}
	if err = p.captureCall(ctx, d, q.Owner, "events", q, &r); err != nil {
		return r, err
	}
	after, _ := strconv.ParseInt(q.After, 10, 64)
	high, highErr := strconv.ParseInt(r.EventHighWatermark, 10, 64)
	if contracts.Validate("NativeNetworkCaptureEventsResult", r) != nil || r.Owner != q.Owner || highErr != nil || high < after || int64(len(r.Events)) > q.Limit {
		return r, captureProtocol("NETWORK_CAPTURE_EVENT_PAGE_INVALID")
	}
	previous := after
	for _, event := range r.Events {
		sequence, err := strconv.ParseInt(event.Sequence, 10, 64)
		hash := sha256.Sum256([]byte(event.EventJson))
		if err != nil || previous == 1<<63-1 || sequence != previous+1 || sequence > high || hex.EncodeToString(hash[:]) != event.Sha256 {
			return r, captureProtocol("NETWORK_CAPTURE_EVENT_SEQUENCE_INVALID")
		}
		previous = sequence
	}
	if r.NextAfter != strconv.FormatInt(previous, 10) || previous == after && high > after {
		return r, captureProtocol("NETWORK_CAPTURE_EVENT_PAGE_INVALID")
	}
	return r, nil
}

func (p *Provider) NetworkCaptureRouting(ctx context.Context, d contracts.Device, q contracts.NativeNetworkCaptureRoutingRequest) (r contracts.NativeNetworkCaptureRoutingResult, err error) {
	if q.Platform != "ios" || q.DeviceID != d.DeviceID || q.PreparationID != d.PreparationID ||
		contracts.Validate("NativeNetworkCaptureRoutingRequest", q) != nil {
		return r, captureProtocol("NETWORK_CAPTURE_ROUTING_OWNER_MISMATCH")
	}
	agent, err := p.captureAgent(ctx, d)
	if err != nil {
		return r, err
	}
	if err = agent.Call(ctx, "network-capture/routing", q, &r); err != nil {
		return r, err
	}
	if contracts.Validate("NativeNetworkCaptureRoutingResult", r) != nil || r.Platform != "ios" || r.DeviceID != q.DeviceID ||
		r.PreparationID != q.PreparationID || r.IosPacketTunnel == nil || r.ObservationKind != q.ObservationKind {
		return r, captureProtocol("NETWORK_CAPTURE_ROUTING_REPLY_INVALID")
	}
	if r.IosPacketTunnel.Supported && (!reflect.DeepEqual(r.IosPacketTunnel.SourceIdentity.Delivery, q.IosPacketTunnelDeliveryIdentity)) {
		return r, captureProtocol("IOS_CAPTURE_DELIVERY_IDENTITY_CHANGED")
	}
	if q.ObservationKind == "vpn-configuration" {
		if r.Owner == nil || q.Owner == nil || *r.Owner != *q.Owner || r.RequestID != q.RequestID ||
			r.IosForegroundHandoff != nil && r.IosForegroundHandoff.RequestID != q.RequestID {
			return r, captureProtocol("IOS_CAPTURE_ROUTING_REQUEST_MISMATCH")
		}
	}
	return r, nil
}

// Source fence and retirement use the explicitly admitted current controller;
// the original extension owner survives that controller's UI session lifetime.
func (p *Provider) captureSourceController(ctx context.Context, d contracts.Device, controller, method string, q, result any, admit func() error) error {
	agent, err := p.captureAgent(ctx, d)
	if err != nil {
		return err
	}
	if controller == "" || agent.ConfigurationPreparationID != controller || admit == nil {
		return errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_MISMATCH")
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
	if contracts.Validate("NativeNetworkCaptureSourceFenceRequest", q) != nil || d.DeviceID != q.Owner.DeviceID {
		return r, captureProtocol("NATIVE_REQUEST_SHAPE_INVALID")
	}
	if err = capturePlanRequest(plan, q.Owner, q.PlanHash); err != nil {
		return r, err
	}
	if err = p.captureSourceController(ctx, d, q.ControllerPreparationID, "fence", q, &r, admit); err != nil {
		return r, err
	}
	if contracts.Validate("NativeNetworkCaptureSourceFenceResult", r) != nil || r.Owner != q.Owner || r.PlanHash != q.PlanHash ||
		r.StopRequestID != q.StopRequestID || r.ControllerPreparationID != q.ControllerPreparationID ||
		r.Operation.RequestID != q.RequestID || r.Operation.Kind != "source_fence" || r.Operation.State != "completed" {
		return r, captureProtocol("NETWORK_CAPTURE_SOURCE_FENCE_INVALID")
	}
	return r, nil
}
func (p *Provider) NetworkCaptureSourceRetirement(ctx context.Context, d contracts.Device, plan providers.NetworkCapturePlan, q contracts.NativeNetworkCaptureSourceRetirementRequest, admit func() error) (r contracts.NativeNetworkCaptureResult, err error) {
	if contracts.Validate("NativeNetworkCaptureSourceRetirementRequest", q) != nil || q.RequestID != q.SourceTermination.RequestID || d.DeviceID != q.Owner.DeviceID {
		return r, captureProtocol("NATIVE_REQUEST_SHAPE_INVALID")
	}
	if err = capturePlanRequest(plan, q.Owner, q.PlanHash); err != nil {
		return r, err
	}
	if err = p.captureSourceController(ctx, d, q.ControllerPreparationID, "retire-source", q, &r, admit); err != nil {
		return r, err
	}
	return r, captureResult(r, plan, q.RequestID, "source_retirement")
}
