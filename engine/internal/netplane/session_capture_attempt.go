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
	var session Session
	if _, err := n.DB.GetInWorkspace(ctx, "network_session", binding.SessionID, workspace, &session); err != nil {
		return false, err
	}
	if isExplicitProxyCapture(session) {
		return false, nil
	}
	if isHostCapture(session) {
		return true, n.startHostCaptureAttempt(ctx, session, binding)
	}
	if isIOSPacketCapture(session) {
		return true, n.startIOSPacketAttemptCapture(ctx, session, binding)
	}
	if session.Capture.Facts.Platform == "ios" {
		return true, errHostCaptureSetupRequired
	}
	return false, nil
}

func (n *Netplane) detachIOSAttemptCapture(ctx context.Context, workspace string, endpoint contracts.NetworkAttemptEndpoint) (bool, error) {
	var session Session
	if _, err := n.DB.GetInWorkspace(ctx, "network_session", endpoint.SessionID, workspace, &session); err != nil {
		return false, err
	}
	if isExplicitProxyCapture(session) {
		return false, nil
	}
	if isHostCapture(session) {
		return true, n.detachHostCaptureAttempt(ctx, session, endpoint)
	}
	if isIOSPacketCapture(session) {
		return true, n.detachIOSPacketAttemptCapture(ctx, workspace, endpoint)
	}
	return false, nil
}

func (n *Netplane) settleManualCapture(ctx context.Context, p contracts.NetworkSessionOwner, s Session) (Session, error) {
	if isExplicitProxyCapture(s) {
		return s, nil
	}
	if s.Handover.ManualCapture.Scope.Requested.Kind == "host-route" {
		return s, errors.New("HOST_ROUTE_CAPTURE_SOURCE_HANDOVER_UNSUPPORTED")
	}
	if isHostCapture(s) {
		return n.restoreHostCaptureManual(ctx, s)
	}
	if isHostRouteCapture(s) {
		return s, nil
	}
	if s.Handover.ManualCapture.ScopeHash == "" {
		return s, nil
	}
	manual := s.Handover.ManualCapture
	if manual.Facts.Platform == "ios" {
		return n.restoreManualIOSPacketCapture(ctx, s, p)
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
	if s.Capture.Facts.NativeCaptureID != "" {
		r, _, err := n.AndroidCapture.record(ctx, s.WorkspaceID, s.Capture.Facts.NativeCaptureID)
		if err != nil {
			return contracts.NativeNetworkCaptureRoutingResult{}, err
		}
		if r.Plan.Owner.NetworkSessionID != s.SessionID || r.Plan.Owner.DeviceID != s.DeviceID {
			return contracts.NativeNetworkCaptureRoutingResult{}, errors.New("NETWORK_CAPTURE_SOURCE_OWNER_CHANGED")
		}
		if _, err = n.captureControlDevice(ctx, r.Device); err != nil {
			return contracts.NativeNetworkCaptureRoutingResult{}, err
		}
	}
	if device.PlatformIdentityRef != s.Capture.Scope.DeviceIdentity || device.BootIdentity != s.Capture.Scope.BootIdentity {
		return contracts.NativeNetworkCaptureRoutingResult{}, errors.New("NETWORK_CAPTURE_DEVICE_IDENTITY_CHANGED")
	}
	if _, err := n.androidCaptureSourceGuards(ctx, s, device); err != nil {
		return contracts.NativeNetworkCaptureRoutingResult{}, err
	}
	source, _, err := n.captureNativeSource(ctx, s.WorkspaceID, device)
	if err != nil {
		return contracts.NativeNetworkCaptureRoutingResult{}, err
	}
	return adapter.NetworkCaptureRouting(ctx, device, contracts.NativeNetworkCaptureRoutingRequest{ProtocolVersion: contracts.NativeProtocolVersion, DeviceID: device.DeviceID, PreparationID: source.PreparationID})
}

func (n *Netplane) suspendSessionCapture(ctx context.Context, s Session) error {
	if isExplicitProxyCapture(s) {
		return nil
	} // Borrow/close fence the actual bindings and sockets.
	if isHostCapture(s) {
		return n.stopHostCapture(ctx, s)
	}
	if isHostRouteCapture(s) {
		return n.closeHostRouteCapture(ctx, s)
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
		if isIOSPacketCapture(s) {
			if s.Capture.Facts.NativeCaptureID == "" {
				return nil
			}
			if n.IOSPacketCapture == nil {
				return errors.New("IOS_PACKET_CAPTURE_CLEANUP_REQUIRED")
			}
			return n.IOSPacketCapture.Close(ctx, s.WorkspaceID, s.Capture.Facts.NativeCaptureID)
		}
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
		_, err = n.IOSPreparation.SetEndpoint(ctx, s.WorkspaceID, r.Plan.ID, "")
		return err
	}
	return nil
}

func (n *Netplane) restoreManualAndroidCapture(ctx context.Context, s Session, manual contracts.NetworkSessionCapture, owner contracts.NetworkSessionOwner) (Session, error) {
	if n.AndroidCapture == nil {
		return s, errors.New("ANDROID_CAPTURE_UNAVAILABLE")
	}
	if manual.Grant.ScopeHash != manual.ScopeHash || manual.ScopeHash != captureHash(manual.Scope) || captureHash(manual.Grant.Scope) != manual.ScopeHash || manual.Grant.ApprovedBy != owner.PrincipalID {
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
	if device.PlatformIdentityRef != manual.Scope.DeviceIdentity || device.BootIdentity != manual.Scope.BootIdentity {
		return s, nil
	}
	manualSession := s
	manualSession.Capture, manualSession.Owner = manual, owner
	if _, err := n.androidCaptureSourceGuards(ctx, manualSession, device); err != nil {
		return s, err
	}
	adapter, ok := n.AndroidCapture.config.Adapter.(providers.NetworkCaptureRoutingAdapter)
	if !ok {
		return s, errors.New("ANDROID_CAPTURE_ROUTING_UNAVAILABLE")
	}
	source, _, err := n.captureNativeSource(ctx, s.WorkspaceID, device)
	if err != nil {
		return s, err
	}
	routing, err := adapter.NetworkCaptureRouting(ctx, device, contracts.NativeNetworkCaptureRoutingRequest{ProtocolVersion: contracts.NativeProtocolVersion, DeviceID: device.DeviceID, PreparationID: source.PreparationID})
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
