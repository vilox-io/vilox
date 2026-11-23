package android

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
	if d.Platform != "android" || d.DeviceID != owner.DeviceID || d.PreparationID == "" || contracts.Validate("NativeNetworkCaptureOwner", owner) != nil {
		return &providers.TransportError{Cause: errors.New("NETWORK_CAPTURE_OWNER_MISMATCH")}
	}
	return nil
}

func capturePlanRequest(plan providers.NetworkCapturePlan, owner contracts.NativeNetworkCaptureOwner, hash string) error {
	if plan.Platform != "android" || plan.Owner != owner || plan.PlanHash == "" || plan.PlanHash != hash || len(plan.ActualApps) == 0 {
		return &providers.TransportError{Cause: errors.New("NETWORK_CAPTURE_FROZEN_PLAN_MISMATCH")}
	}
	return nil
}

func (p *Provider) captureCall(ctx context.Context, d contracts.Device, owner contracts.NativeNetworkCaptureOwner, method string, request, result any) error {
	if err := captureOwner(d, owner); err != nil {
		return err
	}
	agent, err := p.Registry.Get(d)
	if err != nil {
		return &providers.TransportError{Cause: err}
	}
	if agent.ConfigurationPreparationID == "" || agent.ConfigurationPreparationID != owner.PreparationID {
		return captureProtocol("NETWORK_CAPTURE_CONFIGURATION_SOURCE_MISMATCH")
	}
	// Registry.Get selects the retained device/preparation carrier. A failed
	// call must not open ADB, reconnect, or re-admit the native operation.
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
	seen := map[string]int64{}
	for _, app := range actual {
		if !wanted[app.AppID] {
			return false
		}
		if _, exists := seen[app.AppID]; exists {
			return false
		}
		if app.Uid == nil {
			return false
		}
		seen[app.AppID] = *app.Uid
	}
	if len(frozen) != 0 {
		if len(frozen) != len(actual) {
			return false
		}
		for _, app := range frozen {
			uid, exists := seen[app.AppID]
			if !exists || app.Uid == nil || uid != *app.Uid {
				return false
			}
			delete(seen, app.AppID)
		}
	}
	return true
}

func captureResult(result contracts.NativeNetworkCaptureResult, plan providers.NetworkCapturePlan, requestID, kind string) error {
	if result.Platform != "android" || plan.Platform != "android" || plan.NetworkID != 0 || plan.CarrierAddress != "" || plan.CarrierToken != "" {
		return captureProtocol("NETWORK_CAPTURE_REPLY_PLATFORM_MISMATCH")
	}
	if result.AppScopeApplied && (result.State != "active" || result.TunClosed || result.Permission != "granted") || result.State == "active" && !result.AppScopeApplied {
		return captureProtocol("NETWORK_CAPTURE_REPLY_SCOPE_INVALID")
	}
	if resultOwner(result) != plan.Owner {
		return captureProtocol("NETWORK_CAPTURE_REPLY_OWNER_MISMATCH")
	}
	if result.State == "unknown" {
		if kind != "status" || result.PlanHash != "" || len(result.ActualApps) != 0 || result.ProxyAddress != "" || result.DnsAddress != "" || len(result.CaptureHostAddresses) != 0 || result.UnderlyingNetworkHandle != "" || result.TunClosed || result.ProducersRetired || result.EventHighWatermark != "0" || result.Operation != (contracts.NativeNetworkCaptureOperation{}) {
			return captureProtocol("NETWORK_CAPTURE_UNKNOWN_FACTS_INVALID")
		}
		return nil
	}
	if result.PlanHash == "" || plan.PlanHash != "" && result.PlanHash != plan.PlanHash || !captureApps(result.ActualApps, plan.AppIDs, plan.ActualApps) || result.ProxyAddress != plan.ProxyAddress || result.DnsAddress != plan.DNSAddress || !slices.Equal(result.CaptureHostAddresses, plan.CaptureHostAddresses) || result.UnderlyingNetworkHandle != plan.UnderlyingNetworkHandle {
		return captureProtocol("NETWORK_CAPTURE_REPLY_PLAN_MISMATCH")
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
	if q.Platform != "android" || q.CaptureHostAddresses == nil {
		return r, captureProtocol("NETWORK_CAPTURE_REQUEST_PLATFORM_MISMATCH")
	}
	if err = p.captureCall(ctx, d, q.Owner, "prepare", q, &r); err != nil {
		return r, err
	}
	plan := providers.NetworkCapturePlan{Platform: "android", Owner: q.Owner, AppIDs: q.AppIDs, ProxyAddress: q.ProxyAddress, DNSAddress: q.DnsAddress, CaptureHostAddresses: slices.Clone(*q.CaptureHostAddresses), UnderlyingNetworkHandle: q.UnderlyingNetworkHandle}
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

type captureReadCall func(context.Context, contracts.Device, contracts.NativeNetworkCaptureOwner, string, any, any) error

func (p *Provider) NetworkCaptureStatus(ctx context.Context, d contracts.Device, plan providers.NetworkCapturePlan, q contracts.NativeNetworkCaptureStatusRequest) (contracts.NativeNetworkCaptureResult, error) {
	return captureStatus(p.captureCall, ctx, d, plan, q)
}
func (p *Provider) NetworkCaptureEvents(ctx context.Context, d contracts.Device, q contracts.NativeNetworkCaptureEventsRequest) (contracts.NativeNetworkCaptureEventsResult, error) {
	return captureEvents(p.captureCall, ctx, d, q)
}

func captureStatus(call captureReadCall, ctx context.Context, d contracts.Device, plan providers.NetworkCapturePlan, q contracts.NativeNetworkCaptureStatusRequest) (r contracts.NativeNetworkCaptureResult, err error) {
	if plan.Owner != q.Owner || len(plan.AppIDs) == 0 || plan.ProxyAddress == "" || plan.DNSAddress == "" || plan.UnderlyingNetworkHandle == "" || (plan.PlanHash == "") != (len(plan.ActualApps) == 0) || plan.PlanHash == "" && q.RequestID == "" {
		return r, &providers.TransportError{Cause: errors.New("NETWORK_CAPTURE_FROZEN_PLAN_MISMATCH")}
	}
	if err = call(ctx, d, q.Owner, "status", q, &r); err != nil {
		return r, err
	}
	return r, captureResult(r, plan, q.RequestID, "status")
}

func captureEvents(call captureReadCall, ctx context.Context, d contracts.Device, q contracts.NativeNetworkCaptureEventsRequest) (r contracts.NativeNetworkCaptureEventsResult, err error) {
	after, err := strconv.ParseInt(q.After, 10, 64)
	if err != nil || after < 0 {
		return r, &providers.TransportError{Cause: errors.New("NETWORK_CAPTURE_CURSOR_INVALID")}
	}
	if err = call(ctx, d, q.Owner, "events", q, &r); err != nil {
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
	if d.Platform != "android" || d.DeviceID != q.DeviceID || d.PreparationID == "" {
		return r, &providers.TransportError{Cause: errors.New("NETWORK_CAPTURE_OWNER_MISMATCH")}
	}
	agent, err := p.Registry.Get(d)
	if err != nil {
		return r, &providers.TransportError{Cause: err}
	}
	if agent.ConfigurationPreparationID == "" || agent.ConfigurationPreparationID != q.PreparationID {
		return r, captureProtocol("NETWORK_CAPTURE_CONFIGURATION_SOURCE_MISMATCH")
	}
	if err = agent.Call(ctx, "network-capture/routing", q, &r); err != nil {
		return r, err
	}
	if r.Platform != "android" || r.DeviceID != q.DeviceID || r.PreparationID != q.PreparationID {
		return r, captureProtocol("NETWORK_CAPTURE_ROUTING_REPLY_OWNER_MISMATCH")
	}
	handle, handleErr := strconv.ParseInt(r.UnderlyingNetworkHandle, 10, 64)
	dns, dnsErr := netip.ParseAddrPort(r.DnsAddress)
	if handleErr != nil || handle <= 0 || dnsErr != nil || dns.Port() != 53 {
		return r, captureProtocol("NETWORK_CAPTURE_ROUTING_REPLY_INVALID")
	}
	return r, nil
}
