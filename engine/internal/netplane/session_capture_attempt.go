package netplane

import (
	"context"
	"errors"
	"time"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

func (n *Netplane) startIOSAttemptCapture(ctx context.Context, workspace string, binding contracts.Binding) (bool, error) {
	var s Session
	if _, err := n.DB.GetInWorkspace(ctx, "network_session", binding.SessionID, workspace, &s); err != nil {
		return false, err
	}
	if isExplicitProxyCapture(s) {
		return false, nil
	}
	if isIOSSimulatorCapture(s) {
		return true, n.startIOSSimulatorAttempt(ctx, s, binding)
	}
	if s.Capture.Facts.Platform != "ios" {
		return false, nil
	}
	if n.IOSPreparation == nil || s.Capture.Facts.IosPlanID == "" {
		return true, ErrIOSWriterUnavailable
	}
	preparation, err := n.IOSPreparation.Get(ctx, workspace, s.Capture.Facts.IosPlanID)
	if err != nil {
		return true, err
	}
	if preparation.Plan.Scope == "shared-mac-host" {
		return true, errIOSSimulatorCaptureSetupRequired
	}
	if s.Owner.Kind != "run" || s.Owner.RunID != binding.OwnerID || s.Capture.GrantedRunID != binding.OwnerID || s.Capture.Scope.Authority.DefinitionHash != s.Owner.DefinitionHash || s.Capture.Grant.ScopeHash != s.Capture.ScopeHash {
		return true, errors.New("NETWORK_CAPTURE_RUN_SCOPE_CHANGED")
	}
	var endpoint contracts.NetworkAttemptEndpoint
	if _, err := n.DB.GetInWorkspace(ctx, "network_endpoint", binding.EndpointID, workspace, &endpoint); err != nil {
		return true, err
	}
	if endpoint.State != "active" || endpoint.RunID != binding.OwnerID || endpoint.AttemptID != binding.AttemptID || endpoint.BindingID != binding.BindingID || endpoint.SessionID != s.SessionID || endpoint.DefinitionHash != s.Owner.DefinitionHash {
		return true, errors.New("NETWORK_ENDPOINT_OWNER_CHANGED")
	}
	if n.Routes == nil {
		return true, errors.New("PROXY_ROUTE_MANAGER_UNAVAILABLE")
	}
	route, err := n.Routes.GetReady(ctx, workspace, endpoint.RouteID, binding.DeviceID)
	if err != nil {
		return true, err
	}
	if route.EndpointID != endpoint.EndpointID || route.ProxyAddress != endpoint.ProxyAddress || route.HostAddress != endpoint.HostAddress {
		return true, errors.New("PROXY_ENDPOINT_OWNER_CHANGED")
	}
	record, err := n.IOSPreparation.manager.SetEndpoint(ctx, s.Capture.Facts.IosPlanID, endpoint.ProxyAddress)
	if err != nil {
		return true, err
	}
	if !record.ProxyVerified || record.EndpointAddress != endpoint.ProxyAddress || record.Detached {
		return true, errors.New("IOS_PROXY_SWITCH_UNCONFIRMED")
	}
	return true, nil
}

// The endpoint is already fenced by CloseAttempt. Restore the original Mac
// proxy before retiring its listener; the bounded writer remains owned by the
// Session for the next attempt or the final manual return.
func (n *Netplane) detachIOSAttemptCapture(ctx context.Context, workspace string, endpoint contracts.NetworkAttemptEndpoint) (bool, error) {
	var s Session
	if _, err := n.DB.GetInWorkspace(ctx, "network_session", endpoint.SessionID, workspace, &s); err != nil {
		return false, err
	}
	if isExplicitProxyCapture(s) {
		return false, nil
	}
	if isIOSSimulatorCapture(s) {
		return true, n.detachIOSSimulatorAttempt(ctx, s, endpoint)
	}
	if s.Capture.Facts.ProxyAttachmentID != "" {
		r, _, err := n.attachmentRecord(ctx, s)
		if err != nil {
			return true, err
		}
		if r.State == "detached" {
			return true, nil
		}
		if r.State != "attempt" || r.AttemptID != endpoint.AttemptID || r.RunID != endpoint.RunID || r.BindingID != endpoint.BindingID {
			return true, errors.New("EMULATOR_PROXY_ATTEMPT_OWNER_CHANGED")
		}
		return true, n.switchProxyAttachment(ctx, s, nil)
	}
	if s.Capture.Facts.Platform != "ios" {
		return false, nil
	}
	if n.IOSPreparation == nil || s.Capture.Facts.IosPlanID == "" {
		return true, ErrIOSWriterUnavailable
	}
	record, err := n.IOSPreparation.Get(ctx, workspace, s.Capture.Facts.IosPlanID)
	if err != nil {
		return true, err
	}
	if record.Detached {
		return true, nil
	}
	if record.EndpointAddress != "" && record.EndpointAddress != endpoint.ProxyAddress {
		return true, errors.New("IOS_PROXY_ATTEMPT_OWNER_CHANGED")
	}
	_, err = n.IOSPreparation.manager.SetEndpoint(ctx, record.Plan.ID, "")
	return true, err
}

func (n *Netplane) settleManualCapture(ctx context.Context, p contracts.NetworkSessionOwner, s Session) (Session, error) {
	if isExplicitProxyCapture(s) {
		return s, nil
	}
	if s.Handover.ManualCapture.Scope.Requested.Kind == "host-route" {
		return s, errors.New("HOST_ROUTE_CAPTURE_SOURCE_HANDOVER_UNSUPPORTED")
	}
	if isIOSSimulatorCapture(s) {
		return n.restoreIOSSimulatorManual(ctx, s)
	}
	if isHostRouteCapture(s) {
		return s, nil
	}
	if s.Capture.Facts.ProxyAttachmentID != "" {
		// The existing Resume path has drained/sealed the borrowed binding and
		// restored the manual binding. No device proxy setting changed.
		return s, n.switchProxyAttachment(ctx, s, nil)
	}
	if s.Handover.ManualCapture.ScopeHash == "" {
		return s, nil
	}
	manual := s.Handover.ManualCapture
	if manual.Facts.Platform == "ios" {
		if n.IOSPreparation == nil {
			return s, ErrIOSWriterUnavailable
		}
		record, err := n.IOSPreparation.Get(ctx, s.WorkspaceID, manual.Facts.IosPlanID)
		if err != nil {
			return s, err
		}
		if record.Plan.Scope == "shared-mac-host" {
			return s, errIOSSimulatorCaptureSetupRequired
		}
		record, err = n.IOSPreparation.manager.SetEndpoint(ctx, record.Plan.ID, record.Plan.Binding.ProxyAddress)
		if err != nil || !record.ProxyVerified {
			return s, errors.Join(err, errors.New("IOS_PROXY_MANUAL_RETURN_UNCONFIRMED"))
		}
		// Keep the reusable definition grant in Capture. Handover's immutable
		// manual capture retains the configuration actually restored here.
		return s, nil
	}
	if manual.Facts.Platform == "android" {
		// Native capture plans contain their binding generation. A retired
		// manual plan must be prepared anew against the restored binding, using
		// the still valid Session approval; its old plan is never restarted.
		return n.restoreManualAndroidCapture(ctx, s, manual, p)
	}
	if manual.Facts.Platform == "harmony" {
		return n.restoreManualHarmonyCapture(ctx, s, manual, p)
	}
	return s, nil
}

func captureCurrentSession(ctx context.Context, n *Netplane, workspace, id string) (Session, error) {
	var s Session
	_, err := n.DB.GetInWorkspace(ctx, "network_session", id, workspace, &s)
	if errors.Is(err, store.ErrNotFound) {
		return s, errors.New("NETWORK_SESSION_OWNER_CHANGED")
	}
	return s, err
}

func (n *Netplane) readCaptureRouting(ctx context.Context, s Session) (contracts.NativeNetworkCaptureRoutingResult, error) {
	if isHostRouteCapture(s) {
		return contracts.NativeNetworkCaptureRoutingResult{}, errors.New("HOST_ROUTE_CAPTURE_NATIVE_ROUTING_UNSUPPORTED")
	}
	if n.AndroidCapture == nil {
		return contracts.NativeNetworkCaptureRoutingResult{}, errors.New("ANDROID_CAPTURE_UNAVAILABLE")
	}
	adapter, ok := n.AndroidCapture.config.Adapter.(providers.NetworkCaptureRoutingAdapter)
	if !ok {
		return contracts.NativeNetworkCaptureRoutingResult{}, errors.New("ANDROID_CAPTURE_ROUTING_UNAVAILABLE")
	}
	var device contracts.Device
	if _, err := n.DB.Get(ctx, "device", s.DeviceID, &device); err != nil {
		return contracts.NativeNetworkCaptureRoutingResult{}, err
	}
	if device.PlatformIdentityRef != s.Capture.Scope.DeviceIdentity || device.BootIdentity != s.Capture.Scope.BootIdentity || device.ConnectionGeneration != s.Capture.Scope.ConnectionGeneration {
		return contracts.NativeNetworkCaptureRoutingResult{}, errors.New("NETWORK_CAPTURE_DEVICE_IDENTITY_CHANGED")
	}
	return adapter.NetworkCaptureRouting(ctx, device, contracts.NativeNetworkCaptureRoutingRequest{ProtocolVersion: contracts.NativeProtocolVersion, DeviceID: device.DeviceID, PreparationID: device.PreparationID})
}

func (n *Netplane) suspendSessionCapture(ctx context.Context, s Session) error {
	if isExplicitProxyCapture(s) {
		return nil
	} // Borrow/close fence the actual bindings and sockets.
	if isIOSSimulatorCapture(s) {
		return n.stopIOSSimulatorCapture(ctx, s)
	}
	if isHostRouteCapture(s) {
		return n.closeHostRouteCapture(ctx, s)
	}
	if s.Capture.Facts.ProxyAttachmentID != "" {
		return n.switchProxyAttachment(ctx, s, nil)
	}
	switch s.Capture.Facts.Platform {
	case "harmony":
		if s.Capture.Facts.NativeCaptureID == "" {
			return nil
		}
		if n.HarmonyCapture == nil {
			return errors.New("HARMONY_CAPTURE_CLEANUP_REQUIRED")
		}
		return n.HarmonyCapture.Close(ctx, s.WorkspaceID, s.Capture.Facts.NativeCaptureID)
	case "android":
		if s.Capture.Facts.NativeCaptureID == "" {
			return nil
		}
		if n.AndroidCapture == nil {
			return errors.New("ANDROID_CAPTURE_CLEANUP_REQUIRED")
		}
		r, _, err := n.AndroidCapture.record(ctx, s.WorkspaceID, s.Capture.Facts.NativeCaptureID)
		if err != nil {
			return err
		}
		return n.AndroidCapture.closeCapture(ctx, r)
	case "ios":
		if s.Capture.Facts.IosPlanID == "" {
			return nil
		}
		if n.IOSPreparation == nil {
			return ErrIOSWriterUnavailable
		}
		r, err := n.IOSPreparation.Get(ctx, s.WorkspaceID, s.Capture.Facts.IosPlanID)
		if err != nil {
			return err
		}
		if r.State == "planned" {
			return nil
		}
		_, err = n.IOSPreparation.manager.SetEndpoint(ctx, r.Plan.ID, "")
		return err
	}
	return nil
}

func (n *Netplane) restoreManualAndroidCapture(ctx context.Context, s Session, manual contracts.NetworkSessionCapture, owner contracts.NetworkSessionOwner) (Session, error) {
	if n.AndroidCapture == nil {
		return s, errors.New("ANDROID_CAPTURE_UNAVAILABLE")
	}
	if manual.Grant.ScopeHash != manual.ScopeHash || manual.ScopeHash != captureHash(manual.Scope) || manual.Grant.ApprovedBy != owner.PrincipalID {
		return s, errors.New("NETWORK_CAPTURE_MANUAL_SCOPE_CHANGED")
	}
	var principal authz.Principal
	if _, err := n.DB.Get(ctx, "principal", owner.PrincipalID, &principal); err != nil {
		return s, err
	}
	if principal.Revoked {
		return s, nil
	} // Original environment is already restored.
	if principal.ExpiresAt != "" {
		expiry, err := time.Parse(time.RFC3339Nano, principal.ExpiresAt)
		if err != nil {
			return s, err
		}
		if !time.Now().Before(expiry) {
			return s, nil
		}
	}
	var device contracts.Device
	if _, err := n.DB.Get(ctx, "device", s.DeviceID, &device); err != nil {
		return s, err
	}
	if device.PlatformIdentityRef != manual.Scope.DeviceIdentity || device.BootIdentity != manual.Scope.BootIdentity || device.ConnectionGeneration != manual.Scope.ConnectionGeneration {
		return s, nil
	}
	adapter, ok := n.AndroidCapture.config.Adapter.(providers.NetworkCaptureRoutingAdapter)
	if !ok {
		return s, errors.New("ANDROID_CAPTURE_ROUTING_UNAVAILABLE")
	}
	routing, err := adapter.NetworkCaptureRouting(ctx, device, contracts.NativeNetworkCaptureRoutingRequest{ProtocolVersion: contracts.NativeProtocolVersion, DeviceID: device.DeviceID, PreparationID: device.PreparationID})
	if err != nil {
		return s, err
	}
	result, err := n.AndroidCapture.Prepare(ctx, principal, s.WorkspaceID, s.SessionID, store.ID("manual_capture_prepare"), manual.Scope.Requested.AppIDs, routing.DnsAddress, routing.UnderlyingNetworkHandle)
	if err != nil {
		return s, err
	}
	if result.State != "prepared" {
		return s, errors.New("ANDROID_CAPTURE_CONSENT_REQUIRED")
	}
	result, err = n.AndroidCapture.Start(ctx, principal, s.WorkspaceID, result.CaptureID, store.ID("manual_capture_start"))
	if err != nil {
		return s, err
	}
	if result.State != "running" {
		return s, errors.New("ANDROID_CAPTURE_NOT_RUNNING")
	}
	return captureCurrentSession(ctx, n, s.WorkspaceID, s.SessionID)
}
