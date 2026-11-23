package ios

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"reflect"
	"strconv"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

var _ providers.NetworkCaptureAdapter = (*Provider)(nil)
var _ providers.NetworkCaptureRoutingAdapter = (*Provider)(nil)
var _ providers.IOSPacketSourceAdapter = (*Provider)(nil)

func captureProtocol(code string) error { return &providers.ProtocolError{Code: code} }

type iosAgentControlClient struct {
	ConfigurationPreparationID string
	provider                   *Provider
	device                     contracts.Device
}

func (c *iosAgentControlClient) Call(ctx context.Context, method string, input, output any) error {
	if !strings.HasPrefix(method, "network-capture/") {
		return captureProtocol("IOS_AGENT_CONTROL_METHOD_INVALID")
	}
	return c.provider.AgentControlCall(ctx, c.device, strings.TrimPrefix(method, "network-capture/"), input, output)
}
func (p *Provider) captureAgent(ctx context.Context, d contracts.Device) (*iosAgentControlClient, error) {
	binding := d.IosAgentControl
	if d.Platform != "ios" || d.Kind != "physical" || binding.ControlPreparationID == "" || binding.State != "ready" || binding.DeviceID != d.DeviceID || p.AgentControlCall == nil {
		return nil, captureProtocol("IOS_AGENT_CONTROL_NOT_PREPARED")
	}
	return &iosAgentControlClient{ConfigurationPreparationID: binding.ControlPreparationID, provider: p, device: d}, nil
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

func captureOwnedPlan(plan providers.NetworkCapturePlan, owner contracts.NativeNetworkCaptureOwner, hash string) error {
	if plan.Platform != "ios" || plan.Owner != owner || plan.PlanHash == "" || plan.PlanHash != hash ||
		plan.IOSPacketTunnelPlan == nil || contracts.Validate("IOSPacketTunnelPlan", plan.IOSPacketTunnelPlan) != nil ||
		plan.IOSPacketTunnelPlan.ConfigurationLeaseID != owner.NetworkSessionID {
		return captureProtocol("NETWORK_CAPTURE_FROZEN_PLAN_MISMATCH")
	}
	return nil
}

func capturePlanRequest(plan providers.NetworkCapturePlan, owner contracts.NativeNetworkCaptureOwner, hash string) error {
	if err := captureOwnedPlan(plan, owner, hash); err != nil {
		return err
	}
	if len(plan.AppIDs) != 0 || len(plan.ActualApps) != 0 ||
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
		if (operation != (contracts.NativeNetworkCaptureOperation{}) || plan.PlanHash == "") &&
			(requestID == "" || operation.RequestID != requestID || plan.PlanHash == "" && operation.Kind != "prepare") {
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
		facts, nativePlan := r.IosPacketTunnel, plan.IOSPacketTunnelPlan
		if proof == nil || proof.Generation != plan.Owner.Generation || proof.PlanHash != r.PlanHash ||
			!r.TunClosed || !r.ProducersRetired || facts.PacketPumpState != "retired" || facts.CarrierState != "closed" ||
			facts.OSStatusObservedAt == "" || facts.ConfigurationObservedAt == "" || facts.ConfigurationRestored || facts.ConfigurationRestoredHash != "" {
			return captureProtocol("NETWORK_CAPTURE_REPLY_ADMISSION_INVALID")
		}
		// Capture Stop retires traffic while the independent Session owns its
		// configuration. Only configuration-restore can prove final restoration.
		lease := facts.ConfigurationLease
		if lease.LeaseID != plan.Owner.NetworkSessionID || lease.LeaseID != nativePlan.ConfigurationLeaseID ||
			lease.NetworkSessionID != plan.Owner.NetworkSessionID || lease.ConfigurationID != nativePlan.SourceIdentity.ConfigurationID ||
			lease.BaselineHash != nativePlan.ConfigurationBaselineHash || lease.ConfigurationHash == "" || lease.ObservedAt == "" {
			return captureProtocol("IOS_CAPTURE_CONFIGURATION_LEASE_INVALID")
		}
		switch lease.State {
		case "retained-inactive":
			if facts.SystemVPNStatus != "disconnected" || facts.ConfigurationPresence != "present" {
				return captureProtocol("IOS_CAPTURE_CONFIGURATION_LEASE_INVALID")
			}
		case "not-acquired":
			if lease.ConfigurationHash != nativePlan.ConfigurationBaselineHash ||
				!((facts.SystemVPNStatus == "disconnected" && facts.ConfigurationPresence == "present") ||
					(facts.SystemVPNStatus == "invalid" && facts.ConfigurationPresence == "absent")) {
				return captureProtocol("IOS_CAPTURE_CONFIGURATION_LEASE_INVALID")
			}
		default:
			return captureProtocol("IOS_CAPTURE_CONFIGURATION_LEASE_INVALID")
		}
		switch proof.Basis {
		case "fenced_before_admission", "admitted_producers_drained":
			if proof.StopRequestID == "" || operation.Kind == "stop" && (operation.State != "completed" || operation.RequestID != proof.StopRequestID) ||
				(proof.Basis == "fenced_before_admission") != (facts.ProviderRunID == "") {
				return captureProtocol("NETWORK_CAPTURE_REPLY_ADMISSION_INVALID")
			}
		case "ios_packet_source_retired_and_generation_fenced":
			proof := proof.IosSourceRetirement
			if proof == nil || contracts.Validate("IOSPacketSourceRetirementProof", proof) != nil ||
				proof.OriginalPreparationID != plan.Owner.PreparationID || proof.SourceResourceID != plan.Owner.CaptureID+":vpn" ||
				proof.ProviderRunID != facts.ProviderRunID ||
				operation.Kind == "source_retirement" && proof.RequestID != operation.RequestID {
				return captureProtocol("NETWORK_CAPTURE_REPLY_SOURCE_PROOF_INVALID")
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
	if err = captureOwnedPlan(plan, q.Owner, q.PlanHash); err != nil {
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
	return r, validateCaptureEvents(q.Owner, q.After, q.Limit, r)
}

func validateCaptureEvents(owner contracts.NativeNetworkCaptureOwner, afterValue string, limit int64, r contracts.NativeNetworkCaptureEventsResult) error {
	after, _ := strconv.ParseInt(afterValue, 10, 64)
	high, highErr := strconv.ParseInt(r.EventHighWatermark, 10, 64)
	if contracts.Validate("NativeNetworkCaptureEventsResult", r) != nil || r.Owner != owner || highErr != nil || high < after || int64(len(r.Events)) > limit {
		return captureProtocol("NETWORK_CAPTURE_EVENT_PAGE_INVALID")
	}
	previous := after
	for _, event := range r.Events {
		sequence, err := strconv.ParseInt(event.Sequence, 10, 64)
		hash := sha256.Sum256([]byte(event.EventJson))
		if err != nil || previous == 1<<63-1 || sequence != previous+1 || sequence > high || hex.EncodeToString(hash[:]) != event.Sha256 {
			return captureProtocol("NETWORK_CAPTURE_EVENT_SEQUENCE_INVALID")
		}
		previous = sequence
	}
	if r.NextAfter != strconv.FormatInt(previous, 10) || previous == after && high > after {
		return captureProtocol("NETWORK_CAPTURE_EVENT_PAGE_INVALID")
	}
	return nil
}

func (p *Provider) NetworkCaptureRouting(ctx context.Context, d contracts.Device, q contracts.NativeNetworkCaptureRoutingRequest) (r contracts.NativeNetworkCaptureRoutingResult, err error) {
	if q.Platform != "ios" || q.DeviceID != d.DeviceID ||
		contracts.Validate("NativeNetworkCaptureRoutingRequest", q) != nil {
		return r, captureProtocol("NETWORK_CAPTURE_ROUTING_OWNER_MISMATCH")
	}
	agent, err := p.captureAgent(ctx, d)
	if err != nil {
		return r, err
	}
	if q.PreparationID != agent.ConfigurationPreparationID {
		return r, captureProtocol("IOS_PACKET_SOURCE_CONTROLLER_MISMATCH")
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
	if err = agent.Call(ctx, "network-capture/"+method, q, result); err != nil {
		return err
	}
	// Authority durably admits the original mailbox operation before any
	// deliver/wake effect and resumes that same operation after an uncertain
	// result. Netplane therefore records dispatch only after the original
	// operation has completed.
	return admit()
}
