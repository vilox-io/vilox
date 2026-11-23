package harmony

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/netip"
	"slices"
	"strconv"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

var _ providers.NetworkCaptureAdapter = (*Provider)(nil)
var _ providers.NetworkCaptureRoutingAdapter = (*Provider)(nil)

func captureProtocol(code string) error { return &providers.ProtocolError{Code: code} }

func captureOwner(d contracts.Device, owner contracts.NativeNetworkCaptureOwner) error {
	if d.Platform != "harmony" || d.DeviceID != owner.DeviceID || d.PreparationID == "" || contracts.Validate("NativeNetworkCaptureOwner", owner) != nil {
		return &providers.TransportError{Cause: errors.New("NETWORK_CAPTURE_OWNER_MISMATCH")}
	}
	return nil
}

func capturePlanRequest(plan providers.NetworkCapturePlan, owner contracts.NativeNetworkCaptureOwner, hash string) error {
	if plan.Platform != "harmony" || plan.Owner != owner || plan.PlanHash == "" || plan.PlanHash != hash || len(plan.ActualApps) == 0 {
		return &providers.TransportError{Cause: errors.New("NETWORK_CAPTURE_FROZEN_PLAN_MISMATCH")}
	}
	return nil
}

// Retain the call target before the live identity read. bootFromNative verifies
// hardware and the same Registry generation, so a replacement cannot supply the
// proof for a different Agent selected afterwards. Closing this Agent still
// fails the original call; it never selects a replacement or retries an effect.
func (p *Provider) captureAgent(ctx context.Context, d contracts.Device) (*providers.Agent, error) {
	agent, err := p.Registry.Get(d)
	if err != nil {
		return nil, &providers.TransportError{Cause: err}
	}
	if d.ConnectionGeneration == "" || agent.ConnectionGeneration() != d.ConnectionGeneration {
		return nil, captureProtocol("NETWORK_CAPTURE_CONTROL_SOURCE_IDENTITY_CHANGED")
	}
	boot, err := p.bootFromNative(ctx, d, true)
	if err != nil {
		return nil, err
	}
	if d.BootIdentity == "" || boot != d.BootIdentity {
		return nil, captureProtocol("NETWORK_CAPTURE_CONTROL_SOURCE_IDENTITY_CHANGED")
	}
	return agent, nil
}

func (p *Provider) captureCall(ctx context.Context, d contracts.Device, owner contracts.NativeNetworkCaptureOwner, method string, request, result any) error {
	if scope, ok := ctx.Value(sourceCarrierKey{}).(*sourceCarrier); ok {
		return p.callSourceCarrier(ctx, scope, d, owner, method, request, result, nil)
	}
	if scope, ok := ctx.Value(captureCleanupKey{}).(*captureCleanupConnection); ok {
		return p.callCaptureCleanup(ctx, scope, d, owner, method, request, result)
	}
	if method == "status" || method == "events" {
		return p.captureObservation(ctx, d, owner, method, request, result)
	}
	if err := captureOwner(d, owner); err != nil {
		return err
	}
	// Keep Stop and observation available for their exact original owner.
	// Huawei's emulator cannot admit a new VPN, regardless of SDK version.
	if d.Kind == "simulator" && (method == "prepare" || method == "consent" || method == "start") {
		return captureProtocol("HARMONY_EMULATOR_VPN_UNSUPPORTED")
	}
	agent, err := p.captureAgent(ctx, d)
	if err != nil {
		return err
	}
	if agent.ConfigurationPreparationID == "" || agent.ConfigurationPreparationID != owner.PreparationID {
		return captureProtocol("NETWORK_CAPTURE_CONFIGURATION_SOURCE_MISMATCH")
	}
	// Registry.Get selects the retained device/preparation carrier. A failed
	// call must not open HDC, reconnect, or re-admit the native operation.
	return agent.Call(ctx, "network-capture/"+method, request, result)
}

// A replacement prepared carrier may observe an exact durable capture owner;
// it cannot mutate that owner's plan. Fresh physical and boot observations
// validate the selected transport, independently from the old preparation ID.
func (p *Provider) captureObservation(ctx context.Context, d contracts.Device, owner contracts.NativeNetworkCaptureOwner, method string, request, result any) error {
	if d.Platform != "harmony" || d.DeviceID != owner.DeviceID || contracts.Validate("NativeNetworkCaptureOwner", owner) != nil {
		return captureProtocol("NETWORK_CAPTURE_OWNER_MISMATCH")
	}
	if d.PreparationID == "" || d.ConnectionGeneration == "" || d.BootIdentity == "" {
		return captureProtocol("HARMONY_CAPTURE_OBSERVATION_NOT_PREPARED")
	}
	agent, err := p.captureAgent(ctx, d)
	if err != nil {
		return err
	}
	// Journal reads can also belong to an explicitly admitted source retirement
	// on a new native controller. Netplane validates that saved controller;
	// the reply below must still retain the exact original capture owner.
	if agent.ConfigurationPreparationID == "" {
		return captureProtocol("NETWORK_CAPTURE_CONFIGURATION_SOURCE_MISMATCH")
	}
	return agent.Call(ctx, "network-capture/"+method, request, result)
}

func resultOwner(r contracts.NativeNetworkCaptureResult) contracts.NativeNetworkCaptureOwner {
	return contracts.NativeNetworkCaptureOwner{DeviceID: r.DeviceID, PreparationID: r.PreparationID, NetworkSessionID: r.NetworkSessionID, RouteID: r.RouteID, CaptureID: r.CaptureID, Generation: r.Generation}
}

func captureApps(actual []contracts.NativeNetworkCaptureApp, requested []string, frozen []contracts.NativeNetworkCaptureApp) bool {
	if len(actual) == 0 || len(actual) != len(requested) {
		return false
	}
	wanted := make(map[string]bool, len(requested))
	for _, app := range requested {
		if app == "" || wanted[app] {
			return false
		}
		wanted[app] = true
	}
	seen := map[string]bool{}
	for _, app := range actual {
		if !wanted[app.AppID] || seen[app.AppID] || app.Uid != nil {
			return false
		}
		seen[app.AppID] = true
	}
	if len(frozen) != 0 {
		if len(frozen) != len(actual) {
			return false
		}
		for _, app := range frozen {
			if !seen[app.AppID] || app.Uid != nil {
				return false
			}
			delete(seen, app.AppID)
		}
	}
	return true
}

func captureResult(result contracts.NativeNetworkCaptureResult, plan providers.NetworkCapturePlan, requestID, kind string) error {
	if result.Platform != "harmony" || plan.Platform != "harmony" || plan.UnderlyingNetworkHandle != "" || plan.NetworkID < 100 || plan.CarrierAddress == "" || plan.CarrierToken == "" {
		return captureProtocol("NETWORK_CAPTURE_REPLY_PLATFORM_MISMATCH")
	}
	if result.AppScopeApplied && (result.State != "active" || result.TunClosed || result.Permission != "granted") || result.State == "active" && !result.AppScopeApplied {
		return captureProtocol("NETWORK_CAPTURE_REPLY_SCOPE_INVALID")
	}
	if resultOwner(result) != plan.Owner {
		return captureProtocol("NETWORK_CAPTURE_REPLY_OWNER_MISMATCH")
	}
	if result.State == "unknown" {
		if kind != "status" || result.Permission != "unknown" || result.PlanHash != "" || len(result.ActualApps) != 0 || result.ProxyAddress != "" || result.DnsAddress != "" || len(result.CaptureHostAddresses) != 0 || result.UnderlyingNetworkHandle != "" || result.AppScopeApplied || result.NetworkID != 0 || result.CarrierAddress != "" || result.TunClosed || result.ProducersRetired || result.EventHighWatermark != "0" || result.Operation != (contracts.NativeNetworkCaptureOperation{}) || result.AdmissionProof != nil || result.SystemConsent != nil {
			return captureProtocol("NETWORK_CAPTURE_UNKNOWN_FACTS_INVALID")
		}
		return nil
	}
	if result.PlanHash == "" || plan.PlanHash != "" && result.PlanHash != plan.PlanHash || !captureApps(result.ActualApps, plan.AppIDs, plan.ActualApps) || result.ProxyAddress != plan.ProxyAddress || result.DnsAddress != plan.DNSAddress || !slices.Equal(result.CaptureHostAddresses, plan.CaptureHostAddresses) || result.UnderlyingNetworkHandle != "" || result.NetworkID != plan.NetworkID || result.CarrierAddress != plan.CarrierAddress {
		return captureProtocol("NETWORK_CAPTURE_REPLY_PLAN_MISMATCH")
	}
	if result.SystemConsent == nil {
		return captureProtocol("NETWORK_CAPTURE_REPLY_CONSENT_INVALID")
	}
	if result.State == "closed" {
		proof := result.AdmissionProof
		if proof == nil || proof.Generation != plan.Owner.Generation || proof.PlanHash != result.PlanHash || proof.Basis != "source_terminated_and_generation_fenced" && proof.StopRequestID == "" || !result.TunClosed || !result.ProducersRetired || result.AppScopeApplied {
			return captureProtocol("NETWORK_CAPTURE_REPLY_ADMISSION_INVALID")
		}
		switch proof.Basis {
		case "fenced_before_admission":
			if result.SystemConsent.State == "observed" {
				return captureProtocol("NETWORK_CAPTURE_REPLY_ADMISSION_INVALID")
			}
		case "admitted_producers_drained":
			if result.SystemConsent.State != "observed" {
				return captureProtocol("NETWORK_CAPTURE_REPLY_ADMISSION_INVALID")
			}
		case "source_terminated_and_generation_fenced":
			if proof.SourceTermination == nil || contracts.Validate("CaptureSourceTerminationProof", proof.SourceTermination) != nil {
				return captureProtocol("NETWORK_CAPTURE_REPLY_ADMISSION_INVALID")
			}
			if result.Operation.Kind == "source_retirement" && (result.Operation.RequestID != proof.SourceTermination.RequestID || result.Operation.State != "completed") {
				return captureProtocol("NETWORK_CAPTURE_REPLY_ADMISSION_INVALID")
			}
		default:
			return captureProtocol("NETWORK_CAPTURE_REPLY_ADMISSION_INVALID")
		}
		if proof.Basis != "source_terminated_and_generation_fenced" && result.Operation.Kind == "stop" && (result.Operation.RequestID != proof.StopRequestID || result.Operation.State != "completed") {
			return captureProtocol("NETWORK_CAPTURE_REPLY_ADMISSION_INVALID")
		}
	} else if result.AdmissionProof != nil {
		return captureProtocol("NETWORK_CAPTURE_REPLY_ADMISSION_INVALID")
	}
	operation := result.Operation
	if kind == "status" {
		if plan.PlanHash == "" && (operation.RequestID != requestID || operation.Kind != "prepare") {
			return captureProtocol("NETWORK_CAPTURE_REPLY_OPERATION_MISMATCH")
		}
		// Missing operation means this request ID has no observed admission;
		// it must not become permission to replay the original mutation.
		if operation == (contracts.NativeNetworkCaptureOperation{}) {
			return nil
		}
		if requestID == "" || operation.RequestID != requestID {
			return captureProtocol("NETWORK_CAPTURE_REPLY_OPERATION_MISMATCH")
		}
	} else if operation.RequestID != requestID || operation.Kind != kind {
		return captureProtocol("NETWORK_CAPTURE_REPLY_OPERATION_MISMATCH")
	}
	return nil
}

func (p *Provider) NetworkCapturePrepare(ctx context.Context, d contracts.Device, q contracts.NativeNetworkCapturePrepareRequest) (r contracts.NativeNetworkCaptureResult, err error) {
	if q.Platform != "harmony" || q.CaptureHostAddresses == nil {
		return r, captureProtocol("NETWORK_CAPTURE_REQUEST_PLATFORM_MISMATCH")
	}
	if err = p.captureCall(ctx, d, q.Owner, "prepare", q, &r); err != nil {
		return r, err
	}
	plan := providers.NetworkCapturePlan{Platform: "harmony", Owner: q.Owner, AppIDs: q.AppIDs, ProxyAddress: q.ProxyAddress, DNSAddress: q.DnsAddress, CaptureHostAddresses: slices.Clone(*q.CaptureHostAddresses), NetworkID: q.NetworkID, CarrierAddress: q.CarrierAddress, CarrierToken: q.CarrierToken}
	return r, captureResult(r, plan, q.RequestID, "prepare")
}
func (p *Provider) captureMutation(ctx context.Context, d contracts.Device, plan providers.NetworkCapturePlan, q contracts.NativeNetworkCaptureMutationRequest, kind string) (r contracts.NativeNetworkCaptureResult, err error) {
	if err = capturePlanRequest(plan, q.Owner, q.PlanHash); err != nil {
		return r, err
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
	if err = p.captureCall(ctx, d, q.Owner, "stop", q, &r); err != nil {
		return r, err
	}
	return r, captureResult(r, plan, q.RequestID, "stop")
}
func (p *Provider) NetworkCaptureStatus(ctx context.Context, d contracts.Device, plan providers.NetworkCapturePlan, q contracts.NativeNetworkCaptureStatusRequest) (r contracts.NativeNetworkCaptureResult, err error) {
	if q.WaitForSettlement && q.RequestID == "" {
		return r, captureProtocol("NETWORK_CAPTURE_STATUS_REQUEST_ID_REQUIRED")
	}
	if plan.Owner != q.Owner || len(plan.AppIDs) == 0 || plan.ProxyAddress == "" || plan.DNSAddress == "" || plan.Platform != "harmony" || plan.NetworkID < 100 || plan.CarrierAddress == "" || plan.CarrierToken == "" || plan.UnderlyingNetworkHandle != "" || (plan.PlanHash == "") != (len(plan.ActualApps) == 0) || plan.PlanHash == "" && q.RequestID == "" {
		return r, &providers.TransportError{Cause: errors.New("NETWORK_CAPTURE_FROZEN_PLAN_MISMATCH")}
	}
	if err = p.captureCall(ctx, d, q.Owner, "status", q, &r); err != nil {
		return r, err
	}
	return r, captureResult(r, plan, q.RequestID, "status")
}

func (p *Provider) NetworkCaptureEvents(ctx context.Context, d contracts.Device, q contracts.NativeNetworkCaptureEventsRequest) (r contracts.NativeNetworkCaptureEventsResult, err error) {
	after, err := strconv.ParseInt(q.After, 10, 64)
	if err != nil || after < 0 {
		return r, &providers.TransportError{Cause: errors.New("NETWORK_CAPTURE_CURSOR_INVALID")}
	}
	if err = p.captureCall(ctx, d, q.Owner, "events", q, &r); err != nil {
		return r, err
	}
	if r.Owner != q.Owner {
		return r, captureProtocol("NETWORK_CAPTURE_REPLY_OWNER_MISMATCH")
	}
	high, err := strconv.ParseInt(r.EventHighWatermark, 10, 64)
	if err != nil || high < after || int64(len(r.Events)) > q.Limit {
		return r, captureProtocol("NETWORK_CAPTURE_EVENT_PAGE_INVALID")
	}
	previous := after
	for _, event := range r.Events {
		sequence, err := strconv.ParseInt(event.Sequence, 10, 64)
		if err != nil || previous == 1<<63-1 || sequence != previous+1 || sequence > high {
			return r, captureProtocol("NETWORK_CAPTURE_EVENT_SEQUENCE_INVALID")
		}
		hash := sha256.Sum256([]byte(event.EventJson))
		if hex.EncodeToString(hash[:]) != event.Sha256 {
			return r, captureProtocol("NETWORK_CAPTURE_EVENT_HASH_MISMATCH")
		}
		previous = sequence
	}
	if r.NextAfter != strconv.FormatInt(previous, 10) || previous == after && high > after {
		return r, captureProtocol("NETWORK_CAPTURE_EVENT_PAGE_INVALID")
	}
	return r, nil
}

// NetworkCaptureRouting observes only the retained prepared carrier. It never
// reconnects, chooses another network, or mutates a capture after a read fails.
func (p *Provider) NetworkCaptureRouting(ctx context.Context, d contracts.Device, q contracts.NativeNetworkCaptureRoutingRequest) (r contracts.NativeNetworkCaptureRoutingResult, err error) {
	if d.Platform != "harmony" || d.DeviceID != q.DeviceID || d.PreparationID == "" {
		return r, &providers.TransportError{Cause: errors.New("NETWORK_CAPTURE_OWNER_MISMATCH")}
	}
	agent, err := p.captureAgent(ctx, d)
	if err != nil {
		return r, err
	}
	if agent.ConfigurationPreparationID == "" || agent.ConfigurationPreparationID != q.PreparationID {
		return r, captureProtocol("NETWORK_CAPTURE_CONFIGURATION_SOURCE_MISMATCH")
	}
	if err = agent.Call(ctx, "network-capture/routing", q, &r); err != nil {
		return r, err
	}
	if r.Platform != "harmony" || r.DeviceID != q.DeviceID || r.PreparationID != q.PreparationID {
		return r, captureProtocol("NETWORK_CAPTURE_ROUTING_REPLY_OWNER_MISMATCH")
	}
	dns, dnsErr := netip.ParseAddrPort(r.DnsAddress)
	if r.Permission != "unknown" || r.NetworkID < 100 || r.UnderlyingNetworkHandle != "" || dnsErr != nil || dns.Port() != 53 {
		return r, captureProtocol("NETWORK_CAPTURE_ROUTING_REPLY_INVALID")
	}
	return r, nil
}
