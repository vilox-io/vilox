package netplane

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"html"
	"slices"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/proxyroute/iospreparation"
	"dev.vilox/engine/internal/proxyroute/iossimcapture"
	"dev.vilox/engine/internal/store"
)

var errHostCaptureSetupRequired = errors.New(iossimcapture.SetupRequired)

// Session owns product approval. Platform journals below it retain exact native
// operation IDs and configuration CAS; a product grant cannot invent OS rights.
func (n *Netplane) captureSession(ctx context.Context, p authz.Principal, workspace, id string) (s Session, revision int64, err error) {
	if err = captureAuthorize(p, workspace, "network.manual"); err != nil {
		return
	}
	revision, err = n.DB.GetInWorkspace(ctx, "network_session", id, workspace, &s)
	if err == nil && (sessionPrincipal(s) != p.ID || s.Owner.Kind != "manual" || s.Owner.PrincipalID != p.ID) {
		err = errors.New("NETWORK_SESSION_OWNER_CHANGED")
	}
	return
}

func (n *Netplane) saveSessionCapture(ctx context.Context, expected Session, capture contracts.NetworkSessionCapture, event string) (Session, error) {
	next := expected
	capture.UpdatedAt = store.Now()
	next.Capture = capture
	return n.saveCaptureTransition(ctx, expected, next, event)
}

func (n *Netplane) saveCaptureTransition(ctx context.Context, expected, next Session, event string, guards ...store.Doc) (Session, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	var current Session
	revision, err := n.DB.GetInWorkspace(ctx, "network_session", expected.SessionID, expected.WorkspaceID, &current)
	if err != nil {
		return current, err
	}
	if captureHash(current) != captureHash(expected) {
		return current, store.ErrConflict
	}
	current = next
	docs := append(guards, store.Doc{Kind: "network_session", ID: current.SessionID, Workspace: current.WorkspaceID, Value: current, Expected: &revision})
	if err = n.DB.Batch(ctx, docs, event, current.SessionID, nil); err == nil {
		if l := n.listeners[current.SessionID]; l != nil {
			l.session = current
		}
	}
	return current, err
}

func (n *Netplane) captureScope(ctx context.Context, s Session, params contracts.NetworkCapturePrepareParams) (scope contracts.NetworkCaptureAuthorityScope, device contracts.Device, err error) {
	if _, err = n.DB.Get(ctx, "device", s.DeviceID, &device); err != nil {
		return
	}
	// Harmony simulators cannot run the Agent VPN. Their apps scope instead
	// selects the signed host VM process through the macOS transparent capture,
	// the same carrier the iOS simulator uses; the guest NAT makes that VM
	// process the only reliable unit of attribution.
	if device.Platform == "harmony" && device.Kind == "simulator" &&
		params.CaptureScope.Kind != "host-route" && params.CaptureScope.Kind != "explicit-proxy" && params.CaptureScope.Kind != "apps" {
		return scope, device, errors.New("HARMONY_EMULATOR_VPN_UNSUPPORTED")
	}
	if device.Platform == "harmony" && device.Kind == "simulator" && params.CaptureScope.Kind == "apps" && len(params.CaptureScope.AppIDs) == 0 {
		return scope, device, errors.New("HOST_CAPTURE_APP_SCOPE_REQUIRED")
	}
	// An independently owned host route does not require a Native execution session.
	nativeIdentityRequired := params.CaptureScope.Kind != "host-route" && !(device.Platform == "ios" && device.Kind == "physical" && params.CaptureScope.Kind == "connection") && !(device.Platform == "harmony" && device.Kind == "simulator")
	if device.DeviceID != s.DeviceID || device.PlatformIdentityRef == "" || device.Presence.Status != "present" || nativeIdentityRequired && (device.BootIdentity == "" || device.ConnectionGeneration == "") {
		err = errors.New("NETWORK_CAPTURE_DEVICE_IDENTITY_REQUIRED")
		return
	}
	platform := device.Platform
	if params.Authority.Kind == "definition" && s.Capture.ScopeHash != "" {
		old := s.Capture.Scope.Requested
		next := params.CaptureScope
		if (old.Kind == "host-route" || next.Kind == "host-route") && (old.Kind != next.Kind || old.HostRouteID != next.HostRouteID) {
			err = errors.New("HOST_ROUTE_CAPTURE_SOURCE_HANDOVER_UNSUPPORTED")
			return
		}
	}
	if params.CaptureScope.Kind == "host-route" {
		if len(params.ServiceIDs) != 0 {
			err = errors.New("HOST_ROUTE_CAPTURE_EXACT_ROUTE_REQUIRED")
			return
		}
		if n.HostRoutes == nil {
			err = errors.New("HOST_ROUTE_CAPTURE_UNAVAILABLE")
			return
		}
		if _, err = n.HostRoutes.SelectCapture(ctx, s.WorkspaceID, params.CaptureScope.HostRouteID, device); err != nil {
			return
		}
	}
	if params.Authority.Kind == "definition" {
		var definition map[string]any
		_, err = n.DB.GetInWorkspace(ctx, "definition", params.Authority.DefinitionHash, s.WorkspaceID, &definition)
		if errors.Is(err, store.ErrNotFound) {
			_, err = n.DB.GetInWorkspace(ctx, "exploration_definition", params.Authority.DefinitionHash, s.WorkspaceID, &definition)
			if err != nil {
				return
			}
			definitionHash, hashErr := contracts.ExplorationDefinitionHash(definition)
			if hashErr != nil {
				err = hashErr
				return
			}
			frozenWorkspace, ok := definition["workspaceSnapshot"].(map[string]any)
			devices, _ := definition["deviceIds"].([]any)
			selected := false
			for _, id := range devices {
				if id == s.DeviceID {
					selected = true
				}
			}
			if !ok || frozenWorkspace["workspaceId"] != s.WorkspaceID || definitionHash != params.Authority.DefinitionHash || !selected {
				err = errors.New("NETWORK_CAPTURE_DEFINITION_SCOPE_CHANGED")
				return
			}
		} else if err != nil {
			return
		} else if definition["definitionHash"] != params.Authority.DefinitionHash || definition["workspaceId"] != s.WorkspaceID {
			err = errors.New("NETWORK_CAPTURE_DEFINITION_SCOPE_CHANGED")
			return
		}
	} else if params.Authority.Kind != "manual" || params.Authority.PrincipalID != sessionPrincipal(s) {
		err = errors.New("NETWORK_SESSION_OWNER_CHANGED")
		return
	}
	var ws contracts.Workspace
	if _, err = n.DB.GetInWorkspace(ctx, "workspace", s.WorkspaceID, s.WorkspaceID, &ws); err != nil {
		return
	}
	for _, app := range params.CaptureScope.AppIDs {
		if ws.Apps[platform] != app && !slices.Contains(ws.AllowedApps[platform], app) {
			err = errors.New("NETWORK_CAPTURE_APP_SCOPE_REQUIRED")
			return
		}
	}
	if device.Platform == "ios" && device.Kind == "physical" && params.CaptureScope.Kind == "connection" {
		if n.IOSPacketCapture == nil || n.IOSPacketCapture.config.EnsureControl == nil {
			return scope, device, errors.New("IOS_AGENT_CONTROL_PREPARATION_UNAVAILABLE")
		}
		device, err = n.IOSPacketCapture.config.EnsureControl(ctx, s.WorkspaceID, s.SessionID, sessionPrincipal(s))
		if err != nil {
			return scope, device, err
		}
	}
	if nativeCaptureNeedsControl(device, params.CaptureScope) {
		if n.ConfirmCaptureControl == nil || n.CaptureControlFailure == nil {
			return scope, device, errors.New("NETWORK_CAPTURE_CONTROL_UNAVAILABLE")
		}
		device, err = n.ConfirmCaptureControl(ctx, device)
		if err != nil {
			return
		}
	}
	resources := []string{"device-capture:" + s.DeviceID}
	if params.CaptureScope.Kind == "explicit-proxy" {
		if len(params.ServiceIDs) != 0 {
			return scope, device, errors.New("EXPLICIT_PROXY_EXACT_ENDPOINT_REQUIRED")
		}
		resources = []string{"proxy-route:" + s.RouteID}
	}
	if device.Kind == "simulator" && (device.Platform == "ios" || device.Platform == "harmony") && params.CaptureScope.Kind == "apps" {
		resources = append(resources, "host-transparent-provider")
	}
	if params.CaptureScope.Kind == "host-route" {
		resources = []string{"host-service-route:" + params.CaptureScope.HostRouteID}
	}
	requested := params.CaptureScope
	requested.AppIDs = slices.Clone(requested.AppIDs)
	slices.Sort(requested.AppIDs)
	services := slices.Clone(params.ServiceIDs)
	slices.Sort(services)
	scope = contracts.NetworkCaptureAuthorityScope{Authority: params.Authority, WorkspaceID: s.WorkspaceID, SessionID: s.SessionID, DeviceID: s.DeviceID, DeviceIdentity: device.PlatformIdentityRef, BootIdentity: device.BootIdentity, ConnectionGeneration: device.ConnectionGeneration, Requested: requested, ResourceKeys: resources, Operations: []string{"attach", "switch", "detach", "restore"}, ServiceIDs: services}
	if device.Platform == "ios" && device.Kind == "physical" && requested.Kind == "connection" {
		scope.BootIdentity = ""
		scope.ConnectionGeneration = ""
		scope.IosAgentControl = contracts.IOSAgentControlScope{ControlPreparationID: device.IosAgentControl.ControlPreparationID, SourceIdentity: device.IosAgentControl.SourceIdentity}
	}
	if device.Platform == "android" && requested.Kind == "apps" {
		key, source, _, sourceErr := n.androidCaptureSourceKey(ctx, s.WorkspaceID, device)
		if sourceErr != nil {
			return scope, device, sourceErr
		}
		carrier, _, sourceErr := n.androidSessionCapturePreparation(ctx, s, device)
		if sourceErr != nil {
			return scope, device, sourceErr
		}
		provider := n.AndroidCapture.config.Adapter.(providers.NetworkCaptureSourceProvider)
		if _, sourceErr = provider.VerifyNetworkCaptureSource(ctx, device, carrier, source); sourceErr != nil {
			return scope, device, sourceErr
		}
		if s.Capture.ScopeHash != "" {
			// Repeated preparation of this source preserves its immutable
			// approval snapshot; a new carrier does not replace the grant.
			if _, sourceErr = n.androidCaptureSourceGuards(ctx, s, device); sourceErr != nil {
				return scope, device, sourceErr
			}
			scope.ConnectionGeneration = s.Capture.Scope.ConnectionGeneration
		}
		scope.ResourceKeys = append(scope.ResourceKeys, key)
		slices.Sort(scope.ResourceKeys)
	}
	return
}

// Check the same workspace-bound preparation before publishing product scope
// and at native admission. Admission retains this exact record's CAS revision.
func (n *Netplane) androidSessionCapturePreparation(ctx context.Context, session Session, device contracts.Device) (contracts.PreparationRecord, int64, error) {
	if device.DeviceID != session.DeviceID || device.Platform != "android" || device.Fenced || device.Presence.Status != "present" || device.PreparationID == "" || device.PlatformIdentityRef == "" || device.DebugTarget == "" || device.BootIdentity == "" || device.ConnectionGeneration == "" {
		return contracts.PreparationRecord{}, 0, errors.New("ANDROID_CAPTURE_PREPARED_DEVICE_REQUIRED")
	}
	var preparation contracts.PreparationRecord
	revision, err := n.DB.GetInWorkspace(ctx, "preparation", device.PreparationID, session.WorkspaceID, &preparation)
	if err != nil {
		return contracts.PreparationRecord{}, 0, err
	}
	prepared := preparation.CandidateDevice
	if preparation.PreparationID != device.PreparationID || preparation.WorkspaceID != session.WorkspaceID || preparation.DeviceID != device.DeviceID || preparation.State != "completed" || prepared.DeviceID != device.DeviceID || prepared.PreparationID != device.PreparationID || prepared.PlatformIdentityRef != device.PlatformIdentityRef || prepared.BootIdentity != device.BootIdentity || prepared.ConnectionGeneration != device.ConnectionGeneration || prepared.DebugTarget != device.DebugTarget {
		return contracts.PreparationRecord{}, 0, errors.New("ANDROID_CAPTURE_PREPARATION_CHANGED")
	}
	return preparation, revision, nil
}

func nativeCaptureNeedsControl(device contracts.Device, scope contracts.NetworkCaptureScope) bool {
	if device.Platform == "harmony" && device.Kind == "simulator" {
		return false
	}
	return scope.Kind == "apps" && (device.Platform == "android" || device.Platform == "harmony")
}

// PrepareCapture checks read-only prerequisites before freezing the proposed
// scope for effectful platform I/O. An uncertain plan is never replaced by a
// new prepare ID. Handover closes only this Session's previous capture, retaining
// its manual configuration for return.
func (n *Netplane) PrepareCapture(ctx context.Context, p authz.Principal, workspace string, params contracts.NetworkCapturePrepareParams) (result Session, resultErr error) {
	ctx, release, lifecycleErr := n.beginSessionLifecycleOperation(ctx, params.SessionID)
	if lifecycleErr != nil {
		return Session{}, lifecycleErr
	}
	defer release()
	if err := contracts.Validate("NetworkCapturePrepareParams", params); err != nil {
		return Session{}, err
	}
	s, _, err := n.captureSession(ctx, p, workspace, params.SessionID)
	if err != nil {
		return s, err
	}
	if s.Generation != params.ExpectedGeneration || s.State != "active" {
		return s, store.ErrConflict
	}
	scope, device, err := n.captureScope(ctx, s, params)
	defer func() {
		if resultErr != nil && nativeCaptureNeedsControl(device, params.CaptureScope) && n.CaptureControlFailure != nil {
			if factErr := n.CaptureControlFailure(ctx, device, resultErr); factErr != nil {
				resultErr = errors.Join(resultErr, factErr)
			}
		}
	}()
	if err != nil {
		return s, err
	}
	platform := device.Platform
	if s.Capture.Scope.Requested.Kind == "shared-host" && scope.Requested.Kind != "shared-host" {
		return s, errors.New("NETWORK_CAPTURE_SOURCE_HANDOVER_UNSUPPORTED")
	}
	if scope.Requested.Kind == "explicit-proxy" {
		return n.prepareExplicitProxyCapture(ctx, s, scope, device)
	}
	if isExplicitProxyCapture(s) {
		return s, errors.New("NETWORK_CAPTURE_SOURCE_HANDOVER_UNSUPPORTED")
	}
	if platform == "ios" && device.Kind == "simulator" && scope.Requested.Kind != "host-route" {
		switch scope.Requested.Kind {
		case "shared-host":
			if scope.Authority.Kind != "manual" || len(scope.ServiceIDs) == 0 {
				return s, errors.New("IOS_HOST_PROXY_EXPLICIT_MANUAL_SCOPE_REQUIRED")
			}
			if n.IOSPreparation == nil || n.IOSPreparation.manager == nil {
				return s, ErrIOSWriterUnavailable
			}
		case "apps":
			if len(scope.ServiceIDs) != 0 {
				return s, errors.New("HOST_CAPTURE_APP_SCOPE_REQUIRED")
			}
			if _, setupErr := iossimcapture.Resolve(ctx); setupErr != nil {
				return s, setupErr
			}
		default:
			return s, errors.New("HOST_CAPTURE_SOURCE_SELECTION_REQUIRED")
		}
	}
	if s.Capture.ScopeHash != "" {
		if s.Capture.ScopeHash == captureHash(scope) {
			// The unchanged scope still owns its material dispatch; prepare
			// resends this Session's own CA so a restarted Agent is repaired.
			if harmonyCaptureRequiresCA(s, device) {
				if err = n.prepareHarmonyCertificate(ctx, s); err != nil {
					return s, err
				}
			}
			return n.VerifyCapture(ctx, p, workspace, contracts.NetworkCaptureSessionParams{SessionID: s.SessionID})
		}
		if s.Capture.State != "ready" && s.Capture.State != "active" && s.Capture.State != "authorization_required" {
			return s, errors.New("NETWORK_CAPTURE_RECONCILIATION_REQUIRED")
		}
	}
	// Reject read-only preparation prerequisites before retiring the old source
	// or publishing an intent whose effects would require reconciliation.
	var routing contracts.NativeNetworkCaptureRoutingResult
	if scope.Requested.Kind != "host-route" {
		switch platform {
		case "android":
			if n.AndroidCapture == nil || scope.Requested.Kind != "apps" {
				return s, errors.New("NETWORK_CAPTURE_APP_SCOPE_REQUIRED")
			}
			if _, _, err = n.androidSessionCapturePreparation(ctx, s, device); err != nil {
				return s, err
			}
			adapter, ok := n.AndroidCapture.config.Adapter.(providers.NetworkCaptureRoutingAdapter)
			if !ok {
				return s, errors.New("ANDROID_CAPTURE_ROUTING_UNAVAILABLE")
			}
			if n.Routes == nil {
				return s, errors.New("PROXY_ROUTE_MANAGER_UNAVAILABLE")
			}
			if _, err = n.Routes.GetReady(ctx, workspace, s.RouteID, s.DeviceID); err != nil {
				return s, err
			}
			source, _, sourceErr := n.captureNativeSource(ctx, workspace, device)
			if sourceErr != nil {
				return s, sourceErr
			}
			routing, err = adapter.NetworkCaptureRouting(ctx, device, contracts.NativeNetworkCaptureRoutingRequest{ProtocolVersion: contracts.NativeProtocolVersion, DeviceID: device.DeviceID, PreparationID: source.PreparationID})
			if err != nil {
				return s, err
			}
		case "ios":
			if device.Kind == "simulator" {
				break
			}
			if n.IOSPacketCapture == nil || scope.Requested.Kind != "connection" {
				return s, errors.New("IOS_PACKET_CONNECTION_CAPTURE_REQUIRED")
			}
		case "harmony":
			if device.Kind == "simulator" && scope.Requested.Kind == "apps" {
				// Host transparent capture preparation owns this source.
				break
			}
			if n.HarmonyCapture == nil || scope.Requested.Kind != "apps" {
				return s, errors.New("NETWORK_CAPTURE_APP_SCOPE_REQUIRED")
			}
		default:
			return s, errors.New("NETWORK_CAPTURE_PLATFORM_UNAVAILABLE")
		}
	}
	if s.Capture.ScopeHash != "" {
		previous := s
		if s.Capture.Scope.Authority.Kind == "manual" && scope.Authority.Kind == "definition" {
			s.Handover.ManualOwner = s.Owner
			s.Handover.ManualCapture = s.Capture
		}
		// The scope switch is a live closer of the previous capture until this
		// call returns; afterwards a leftover closing state is interrupted.
		defer n.beginClosure(s.SessionID)()
		s.Capture.State = "closing"
		s, err = n.saveCaptureTransition(ctx, previous, s, "network.capture_scope_switch_intent")
		if err != nil {
			return s, err
		}
		if err = n.suspendSessionCapture(ctx, s); err != nil {
			return s, err
		}
		if isIOSPacketCapture(s) {
			current, readErr := captureCurrentSession(ctx, n, workspace, s.SessionID)
			if readErr != nil {
				return s, readErr
			}
			if !sameSessionControl(current, s) || captureHash(current.Capture.Grant) != captureHash(s.Capture.Grant) ||
				current.Handover.ManualOwner != s.Handover.ManualOwner ||
				current.Handover.ManualCapture.ScopeHash != s.Handover.ManualCapture.ScopeHash ||
				captureHash(current.Handover.ManualCapture.Grant) != captureHash(s.Handover.ManualCapture.Grant) {
				return s, store.ErrConflict
			}
			s = current
		}
	}
	if scope.Requested.Kind == "host-route" {
		s, err = n.prepareHostRouteCapture(ctx, s, scope, device)
		if err == nil && device.Platform == "harmony" && s.Capture.Facts.HostRouteTransport == "https" {
			err = n.prepareHarmonyCertificate(ctx, s)
		}
		return s, err
	}
	if device.Kind == "simulator" && (platform == "ios" || platform == "harmony") && scope.Requested.Kind == "apps" {
		if isHostCapture(s) {
			if err = n.closeHostCaptureSessionCapture(ctx, workspace, s.SessionID, false); err != nil {
				return s, err
			}
		}
		s, err = n.prepareHostCapture(ctx, s, scope, device)
		if err == nil && harmonyCaptureRequiresCA(s, device) {
			err = n.prepareHarmonyCertificate(ctx, s)
		}
		return s, err
	}
	if device.Kind == "simulator" && (platform == "ios" || platform == "harmony") && isHostCapture(s) {
		if err = n.closeHostCaptureSessionCapture(ctx, workspace, s.SessionID, false); err != nil {
			return s, err
		}
	}
	now := store.Now()
	c := contracts.NetworkSessionCapture{State: "preparing", Scope: scope, ScopeHash: captureHash(scope), CreatedAt: now, UpdatedAt: now, Facts: contracts.NetworkCaptureFacts{Platform: platform, SourceStrength: "route-only", Permission: "unknown", EvidenceRefs: []string{}, ResourceIDs: []string{}}}
	// The shared-Mac transaction retains its actual system authorization and
	// original environment across handoff. Only product scope approval changes.
	if platform == "ios" && device.Kind == "simulator" && s.Capture.Facts.IosPlanID != "" {
		record, loadErr := n.IOSPreparation.Get(ctx, workspace, s.Capture.Facts.IosPlanID)
		if loadErr != nil {
			return s, loadErr
		}
		binding := record.Plan.Binding
		// A restarted/reconnected device needs a new plan. Reusing the host
		// writer does not make its pinned device identity current again.
		if slices.Equal(s.Capture.Scope.ServiceIDs, scope.ServiceIDs) &&
			binding.DeviceID == scope.DeviceID && binding.PlatformIdentity == scope.DeviceIdentity &&
			binding.BootIdentity == scope.BootIdentity && binding.ConnectionGeneration == scope.ConnectionGeneration &&
			scope.ConnectionGeneration == boundConnectionGeneration(s) {
			c.Facts = s.Capture.Facts
			c.Facts.IosConfiguration = physicalConfigurationFacts(record)
			if c.Facts.HostProxyConfiguration, err = hostProxyConfiguration(record); err != nil {
				return s, err
			}
			c.State, c.Facts.ProxyVerified = "authorization_required", false
			return n.saveSessionCapture(ctx, s, c, "network.capture_prepared")
		}
		if _, err = n.IOSPreparation.Close(ctx, workspace, s.Capture.Facts.IosPlanID); err != nil {
			return s, err
		}
	}
	s, err = n.saveSessionCapture(ctx, s, c, "network.capture_prepare_intent")
	if err != nil {
		return s, err
	}
	switch platform {
	case "android":
		_, err = n.AndroidCapture.Prepare(ctx, p, workspace, s.SessionID, store.ID("capture_prepare"), scope.Requested.AppIDs, routing.DnsAddress, routing.UnderlyingNetworkHandle)
		// The native admission atomically adds its exact capture locator to Session.
		if _, readErr := n.DB.GetInWorkspace(ctx, "network_session", s.SessionID, workspace, &s); readErr != nil {
			return s, errors.Join(err, readErr)
		}
		if err == nil {
			return n.VerifyCapture(ctx, p, workspace, contracts.NetworkCaptureSessionParams{SessionID: s.SessionID})
		}
	case "ios":
		if device.Kind == "physical" {
			var binding contracts.Binding
			if _, err = n.DB.GetInWorkspace(ctx, "binding", s.BindingID, workspace, &binding); err != nil {
				break
			}
			_, err = n.IOSPacketCapture.Prepare(ctx, s, binding)
			if _, readErr := n.DB.GetInWorkspace(ctx, "network_session", s.SessionID, workspace, &s); readErr != nil {
				return s, errors.Join(err, readErr)
			}
			c = s.Capture
			if err == nil {
				return n.VerifyCapture(ctx, p, workspace, contracts.NetworkCaptureSessionParams{SessionID: s.SessionID})
			}
			break
		}
		app := ""
		if len(scope.Requested.AppIDs) > 0 {
			app = scope.Requested.AppIDs[0]
		}
		var record iospreparation.Record
		record, err = n.IOSPreparation.Plan(ctx, workspace, s.SessionID, IOSPreparationPlanOptions{AppID: app, ServiceIDs: scope.ServiceIDs})
		if err == nil {
			c.Facts.IosPlanID = record.Plan.ID
			if c.Facts.HostProxyConfiguration, err = hostProxyConfiguration(record); err != nil {
				break
			}
			c.Facts.ResourceIDs = []string{preparationResourceID(record.Plan.ID)}
			c.Facts.EvidenceRefs = []string{"ios-proxy-plan:" + record.Plan.ID + ":" + record.Plan.Hash}
			c.State, c.Facts.Permission = "authorization_required", "required"
		}
	case "harmony":
		var binding contracts.Binding
		if _, err = n.DB.GetInWorkspace(ctx, "binding", s.BindingID, workspace, &binding); err != nil {
			break
		}
		_, err = n.HarmonyCapture.Prepare(ctx, s, binding, scope.Requested.AppIDs)
		if _, readErr := n.DB.GetInWorkspace(ctx, "network_session", s.SessionID, workspace, &s); readErr != nil {
			return s, errors.Join(err, readErr)
		}
		if err == nil {
			err = n.prepareHarmonyCertificate(ctx, s)
		}
		if err == nil {
			return n.VerifyCapture(ctx, p, workspace, contracts.NetworkCaptureSessionParams{SessionID: s.SessionID})
		}
	}
	if err != nil {
		c = s.Capture
		c.State, c.Facts.ErrorCode = "unresolved", err.Error()
	}
	updated, persistErr := n.saveSessionCapture(ctx, s, c, "network.capture_prepared")
	return updated, errors.Join(err, persistErr)
}

func (n *Netplane) AuthorizeCapture(ctx context.Context, p authz.Principal, workspace, requestID string, params contracts.NetworkCaptureAuthorizeParams) (Session, error) {
	ctx, release, lifecycleErr := n.beginSessionLifecycleOperation(ctx, params.SessionID)
	if lifecycleErr != nil {
		return Session{}, lifecycleErr
	}
	defer release()
	if err := p.Require("network.manual", workspace, true); err != nil {
		return Session{}, err
	}
	if err := contracts.Validate("NetworkCaptureAuthorizeParams", params); err != nil {
		return Session{}, err
	}
	s, _, err := n.captureSession(ctx, p, workspace, params.SessionID)
	if err != nil {
		return s, err
	}
	if s.Generation != params.ExpectedGeneration || s.Capture.ScopeHash != params.ScopeHash || s.Capture.ScopeHash != captureHash(s.Capture.Scope) {
		return s, store.ErrConflict
	}
	var approvalDevice contracts.Device
	if _, err = n.DB.Get(ctx, "device", s.DeviceID, &approvalDevice); err != nil {
		return s, err
	}
	if approvalDevice.Platform == "android" && s.Capture.Scope.Requested.Kind == "apps" {
		if _, err = n.androidCaptureSourceGuards(ctx, s, approvalDevice); err != nil {
			return s, err
		}
	} else if isHostCapture(s) {
		if err = n.validateHostCaptureSource(ctx, s, approvalDevice); err != nil {
			return s, err
		}
	}
	if isIOSPacketCapture(s) {
		if n.IOSPacketCapture == nil || s.Capture.Facts.NativeCaptureID == "" {
			return s, errors.New("IOS_PACKET_CAPTURE_PREPARATION_REQUIRED")
		}
		record, _, err := n.IOSPacketCapture.record(ctx, workspace, s.Capture.Facts.NativeCaptureID)
		if err != nil {
			return s, err
		}
		if params.ConfigurationPlanHash == "" || params.ConfigurationPlanHash != record.Plan.PlanHash {
			return s, &ConfigurationPlanReviewError{Code: codeIOSPacketPlanReview}
		}
	}
	if s.Capture.Facts.Platform == "ios" && s.Capture.Facts.IosPlanID != "" {
		if n.IOSPreparation == nil {
			return s, ErrIOSWriterUnavailable
		}
		record, err := n.IOSPreparation.Get(ctx, workspace, s.Capture.Facts.IosPlanID)
		if err != nil {
			return s, err
		}
		if record.Plan.Scope == "shared-mac-host" {
			if s.Capture.Scope.Requested.Kind != "shared-host" || s.Capture.Scope.Authority.Kind != "manual" || params.ConfigurationPlanHash != record.Plan.Hash {
				return s, &ConfigurationPlanReviewError{Code: codeIOSHostProxyPlanReview}
			}
		}
	}
	if s.Capture.Grant.ScopeHash == s.Capture.ScopeHash && capturePermissionAdmissible(s.Capture) {
		return n.VerifyCapture(ctx, p, workspace, contracts.NetworkCaptureSessionParams{SessionID: s.SessionID})
	}
	if s.Capture.State != "authorization_required" && s.Capture.State != "ready" {
		return s, errors.New("NETWORK_CAPTURE_PREPARATION_REQUIRED")
	}
	c := s.Capture
	if c.Grant.ScopeHash != c.ScopeHash {
		c.Grant = contracts.NetworkCaptureGrant{Scope: c.Scope, ScopeHash: c.ScopeHash, ApprovedBy: p.ID, ApprovedAt: store.Now()}
	}
	s, err = n.saveSessionCapture(ctx, s, c, "network.capture_scope_approved")
	if err != nil {
		return s, err
	}
	if isExplicitProxyCapture(s) {
		return n.verifyExplicitProxyCapture(ctx, s)
	}
	if isHostRouteCapture(s) {
		s, err = n.activateHostRouteCapture(ctx, s)
		if err != nil {
			return s, err
		}
		return n.verifyCaptureTrust(ctx, s)
	}
	if isHostCapture(s) {
		return n.advanceAuthorizedHostCapture(ctx, s)
	}
	switch c.Facts.Platform {
	case "harmony":
		if n.HarmonyCapture == nil {
			return s, errors.New("HARMONY_CAPTURE_UNAVAILABLE")
		}
		record, _, loadErr := n.HarmonyCapture.record(ctx, workspace, c.Facts.NativeCaptureID)
		if loadErr == nil {
			record, loadErr = n.HarmonyCapture.mutate(ctx, record, "consent", requestID)
		}
		if loadErr == nil && record.Pending {
			c.State = "preparing"
			c.Facts.Permission, c.Facts.ErrorCode = record.Result.Permission, record.ErrorCode
			c.Facts.AdmissionProof, c.Facts.SystemConsent = record.Result.AdmissionProof, record.Result.SystemConsent
			return n.saveSessionCapture(ctx, s, c, "network.capture_consent_pending")
		}
		err = loadErr
	case "android":
		var record androidCaptureRecord
		record, _, err = n.AndroidCapture.record(ctx, workspace, c.Facts.NativeCaptureID)
		if err == nil && (record.Capture.State == "consent_required" || record.Capture.State == "consent_denied") {
			_, err = n.AndroidCapture.Consent(ctx, p, workspace, record.Capture.CaptureID, requestID)
		}
	case "ios":
		if isIOSPacketCapture(s) {
			return n.authorizeIOSPacketSessionCapture(ctx, p, s, requestID)
		}
		var record iospreparation.Record
		record, err = n.IOSPreparation.Get(ctx, workspace, c.Facts.IosPlanID)
		if err == nil {
			_, err = n.IOSPreparation.Apply(ctx, workspace, record.Plan.ID, iospreparation.Authorization{PlanHash: record.Plan.Hash, BindingHash: record.Plan.BindingHash, SharedHostApproved: true, ServiceIDs: c.Scope.ServiceIDs})
		}
	default:
		err = errors.New("NETWORK_CAPTURE_PLATFORM_UNAVAILABLE")
	}
	if err != nil {
		return s, err
	}
	return n.VerifyCapture(ctx, p, workspace, contracts.NetworkCaptureSessionParams{SessionID: s.SessionID})
}

func (n *Netplane) VerifyCapture(ctx context.Context, p authz.Principal, workspace string, params contracts.NetworkCaptureSessionParams) (result Session, resultErr error) {
	ctx, release, lifecycleErr := n.beginSessionLifecycleOperation(ctx, params.SessionID)
	if lifecycleErr != nil {
		return Session{}, lifecycleErr
	}
	defer release()
	defer func() {
		if resultErr == nil {
			result, resultErr = n.verifyCaptureTrust(ctx, result)
		}
	}()
	s, _, err := n.captureSession(ctx, p, workspace, params.SessionID)
	if err != nil {
		return s, err
	}
	if s.State != "active" || s.Capture.State == "closed" || s.Capture.State == "closing" {
		return s, errors.New("NETWORK_CAPTURE_SESSION_NOT_READY")
	}
	c := s.Capture
	if c.ScopeHash == "" {
		return s, errors.New("NETWORK_CAPTURE_PREPARATION_REQUIRED")
	}
	if isExplicitProxyCapture(s) {
		return n.verifyExplicitProxyCapture(ctx, s)
	}
	if isHostRouteCapture(s) {
		return n.verifyHostRouteCapture(ctx, s)
	}
	if isHostCapture(s) {
		approvedUnstarted := s.Capture.State == "preparing" || s.Capture.State == "authorization_required"
		if approvedUnstarted && s.Capture.ScopeHash != "" && s.Capture.Grant.ScopeHash == s.Capture.ScopeHash && captureHash(s.Capture.Grant.Scope) == s.Capture.ScopeHash {
			return n.advanceAuthorizedHostCapture(ctx, s)
		}
		return n.verifyHostCapture(ctx, s)
	}
	switch c.Facts.Platform {
	case "harmony":
		return n.verifyHarmonySessionCapture(ctx, p, s)
	case "android":
		if n.AndroidCapture == nil || c.Facts.NativeCaptureID == "" {
			return s, errors.New("ANDROID_CAPTURE_RECONCILIATION_REQUIRED")
		}
		var record androidCaptureRecord
		record, _, err = n.AndroidCapture.record(ctx, workspace, c.Facts.NativeCaptureID)
		if err != nil {
			return s, err
		}
		routing, routingErr := n.readCaptureRouting(ctx, s)
		if routingErr != nil {
			return s, routingErr
		}
		if routing.Permission != "granted" && record.Capture.State != "consent_required" && record.Capture.State != "consent_denied" {
			// Retired plans cannot open consent UI again. Retire their actual
			// producers before creating one new permission plan; unknown stays fenced.
			if err = n.AndroidCapture.closeCapture(ctx, record); err != nil {
				return s, err
			}
			_, err = n.AndroidCapture.Prepare(ctx, p, workspace, s.SessionID, store.ID("capture_permission_prepare"), c.Scope.Requested.AppIDs, routing.DnsAddress, routing.UnderlyingNetworkHandle)
			if err != nil {
				return s, err
			}
			s, err = captureCurrentSession(ctx, n, workspace, s.SessionID)
			if err != nil {
				return s, err
			}
			c = s.Capture
			record, _, err = n.AndroidCapture.record(ctx, workspace, c.Facts.NativeCaptureID)
			if err != nil {
				return s, err
			}
		}
		var result contracts.AndroidNetworkCapture
		result, err = n.AndroidCapture.ownedStatus(ctx, p, workspace, record.Capture.CaptureID, record.LastRequestID, true)
		if err != nil {
			return s, err
		}
		c.Facts.ResourceIDs = []string{result.ResourceID}
		c.Facts.EvidenceRefs = []string{"native-capture-plan:" + result.CaptureID + ":" + result.NativeResult.PlanHash}
		c.Facts.ConfiguredScope = contracts.NetworkCaptureScope{}
		if result.State == "running" && result.NativeResult.AppScopeApplied {
			c.Facts.ConfiguredScope = contracts.NetworkCaptureScope{Kind: "apps", AppIDs: slices.Clone(result.AppIDs)}
		}
		c.State, c.Facts.Permission = "authorization_required", "required"
		if result.State == "prepared" || result.State == "running" {
			c.State, c.Facts.Permission = "ready", "granted"
			if result.State == "running" && c.Scope.Authority.Kind == "manual" {
				c.State = "active"
			}
		}
		if result.State == "consent_denied" {
			c.Facts.Permission = "denied"
		}
		if routing.Permission != "granted" {
			c.State, c.Facts.Permission = "authorization_required", "required"
			if result.State == "consent_denied" {
				c.Facts.Permission = "denied"
			}
		}
		if c.Grant.ScopeHash == c.ScopeHash && result.State == "prepared" && routing.Permission == "granted" {
			if c.Scope.Authority.Kind == "definition" {
				if err = n.AndroidCapture.closeCapture(ctx, record); err != nil {
					return s, err
				}
				closed, _, readErr := n.AndroidCapture.record(ctx, workspace, result.CaptureID)
				if readErr != nil {
					return s, readErr
				}
				c.Facts.EvidenceRefs = append(c.Facts.EvidenceRefs, closed.Capture.ProofRef)
			} else {
				result, err = n.AndroidCapture.Start(ctx, p, workspace, result.CaptureID, store.ID("capture_start"))
				if err != nil {
					return s, err
				}
				if err = attemptRunning(result); err != nil {
					return s, err
				}
				c.State = "active"
				c.Facts.ConfiguredScope = contracts.NetworkCaptureScope{Kind: "apps", AppIDs: slices.Clone(result.AppIDs)}
			}
		}
		if result.State == "closed" && result.ProofRef != "" && s.Capture.Facts.Permission == "granted" && c.Grant.ScopeHash == c.ScopeHash {
			c.State, c.Facts.Permission = "ready", "granted"
		}
	case "ios":
		if isIOSPacketCapture(s) {
			return n.verifyIOSPacketSessionCapture(ctx, p, s)
		}
		if n.IOSPreparation == nil || c.Facts.IosPlanID == "" {
			return s, ErrIOSWriterUnavailable
		}
		var result iospreparation.Record
		result, err = n.IOSPreparation.Verify(ctx, workspace, c.Facts.IosPlanID)
		if err != nil {
			return s, err
		}
		c.Facts.ProxyVerified, c.Facts.RestoreVerified = result.ProxyVerified, result.RestoreVerified
		if result.Plan.Scope == "shared-mac-host" && result.State != "planned" && !n.IOSPreparation.manager.HasSessionAuthorization(result.Plan) {
			if c.Facts.HostProxyConfiguration, err = hostProxyConfiguration(result); err != nil {
				return s, err
			}
			c.State, c.Facts.Permission, c.Facts.ErrorCode = "unresolved", "unknown", "IOS_PROXY_TRANSACTION_RETIRED"
			return n.saveSessionCapture(ctx, s, c, "network.capture_writer_retired")
		}
		if result.Plan.Scope == "shared-mac-host" {
			if c.Scope.Requested.Kind != "shared-host" || c.Scope.Authority.Kind != "manual" {
				return s, errors.New("IOS_HOST_PROXY_EXPLICIT_MANUAL_SCOPE_REQUIRED")
			}
		}
		if result.ProxyVerified {
			c.State, c.Facts.Permission, c.Facts.SourceStrength = "ready", "granted", "shared-host"
			c.Facts.ConfiguredScope = contracts.NetworkCaptureScope{Kind: "shared-host"}
		}
		if result.Detached && c.Grant.ScopeHash == c.ScopeHash {
			if c.Scope.Authority.Kind == "manual" {
				result, err = n.IOSPreparation.SetEndpoint(ctx, workspace, result.Plan.ID, result.Plan.Binding.ProxyAddress)
				if err != nil {
					return s, err
				}
				c.Facts.ProxyVerified = result.ProxyVerified
			}
			c.State, c.Facts.Permission = "ready", "granted"
		}
		if c.Facts.HostProxyConfiguration, err = hostProxyConfiguration(result); err != nil {
			return s, err
		}
		c.Facts.ErrorCode = result.ErrorCode
	}
	return n.saveSessionCapture(ctx, s, c, "network.capture_verified")
}

func (n *Netplane) CaptureMaterials(ctx context.Context, p authz.Principal, workspace string, params contracts.NetworkCaptureSessionParams) (contracts.NetworkCaptureMaterials, error) {
	s, _, err := n.captureSession(ctx, p, workspace, params.SessionID)
	if err != nil {
		return contracts.NetworkCaptureMaterials{}, err
	}
	material, err := n.captureMaterials(ctx, s)
	if err != nil {
		return material, err
	}
	harmonyMaterial := s.Capture.Scope.Requested.Kind == "apps" || isHostRouteCapture(s) && s.Capture.Facts.HostRouteTransport == "https"
	if s.Capture.Facts.Platform == "harmony" && isExplicitProxyCapture(s) {
		var device contracts.Device
		if _, err := n.DB.Get(ctx, "device", s.DeviceID, &device); err != nil {
			return material, err
		}
		harmonyMaterial = device.Kind == "simulator"
	}
	if s.Capture.Facts.Platform == "harmony" && harmonyMaterial {
		material.CaMaterial, err = n.harmonyCertificateFacts(ctx, s, material)
		if err != nil {
			return material, err
		}
	}
	return n.publishCaptureMaterials(ctx, s, material)
}

func (n *Netplane) captureMaterials(ctx context.Context, s Session) (contracts.NetworkCaptureMaterials, error) {
	if isExplicitProxyCapture(s) {
		return n.explicitProxyMaterials(ctx, s)
	}
	if isHostRouteCapture(s) {
		return n.hostRouteCaptureMaterials(ctx, s)
	}
	if isHostCapture(s) {
		return n.hostCaptureMaterials(ctx, s)
	}
	if s.Capture.Facts.Platform == "android" || s.Capture.Facts.Platform == "harmony" || isIOSPacketCapture(s) {
		return n.nativeAppCaptureMaterials(ctx, s)
	}
	if n.IOSPreparation == nil || s.Capture.Facts.IosPlanID == "" {
		return contracts.NetworkCaptureMaterials{}, errors.New("NETWORK_CAPTURE_MATERIALS_UNAVAILABLE")
	}
	material, err := n.IOSPreparation.Materials(ctx, s.WorkspaceID, s.Capture.Facts.IosPlanID)
	return contracts.NetworkCaptureMaterials{Platform: "ios", CaDer: base64.StdEncoding.EncodeToString(material.CADER), Profile: base64.StdEncoding.EncodeToString(material.Profile), GuideHtml: material.GuideHTML, Sha256: material.SHA256, ProfileSigned: material.ProfileSigned, Installed: material.Installed, TrustVerified: material.TrustVerified}, err
}

func (n *Netplane) nativeAppCaptureMaterials(ctx context.Context, s Session) (contracts.NetworkCaptureMaterials, error) {
	if s.Capture.Scope.Requested.Kind != "apps" && !isIOSPacketCapture(s) || s.Capture.ScopeHash == "" || s.Capture.Facts.NativeCaptureID == "" {
		return contracts.NetworkCaptureMaterials{}, errors.New("NETWORK_CAPTURE_MATERIALS_UNAVAILABLE")
	}
	platform := s.Capture.Facts.Platform
	var plan providers.NetworkCapturePlan
	var route contracts.ProxyRoute
	var device contracts.Device
	var principalID, bindingID, label, installation string
	switch platform {
	case "ios":
		if n.IOSPacketCapture == nil || !isIOSPacketCapture(s) {
			return contracts.NetworkCaptureMaterials{}, errors.New("NETWORK_CAPTURE_MATERIALS_UNAVAILABLE")
		}
		r, _, err := n.IOSPacketCapture.record(ctx, s.WorkspaceID, s.Capture.Facts.NativeCaptureID)
		if err != nil {
			return contracts.NetworkCaptureMaterials{}, err
		}
		if r.RunID != "" || r.AttemptID != "" || r.EndpointID != "" {
			return contracts.NetworkCaptureMaterials{}, errors.New("IOS_PACKET_CAPTURE_STORED_OWNER_MISMATCH")
		}
		plan, route, device, principalID, bindingID = r.Plan, r.Route, r.Device, r.PrincipalID, r.BindingID
		label = "iPhone"
		installation = "Install the reviewed CA profile only if this exact CA is not already installed, then enable its full trust in iPhone certificate trust settings. The Agent VPN and its transport identity do not establish target-App HTTPS trust."
	case "android":
		if n.AndroidCapture == nil {
			return contracts.NetworkCaptureMaterials{}, errors.New("NETWORK_CAPTURE_MATERIALS_UNAVAILABLE")
		}
		r, _, err := n.AndroidCapture.record(ctx, s.WorkspaceID, s.Capture.Facts.NativeCaptureID)
		if err != nil {
			return contracts.NetworkCaptureMaterials{}, err
		}
		if r.Ownership.Kind != "manual" {
			return contracts.NetworkCaptureMaterials{}, errors.New("ANDROID_CAPTURE_STORED_OWNER_MISMATCH")
		}
		plan, route, device, principalID, bindingID = r.Plan, r.Route, r.Device, r.Capture.PrincipalID, r.Capture.BindingID
		label = "Android"
		installation = "Import ca.cer as a CA certificate using the device's Android certificate-installation settings. The target App's network security configuration or custom TLS stack may exclude user-installed CAs."
	case "harmony":
		if n.HarmonyCapture == nil {
			return contracts.NetworkCaptureMaterials{}, errors.New("NETWORK_CAPTURE_MATERIALS_UNAVAILABLE")
		}
		r, _, err := n.HarmonyCapture.record(ctx, s.WorkspaceID, s.Capture.Facts.NativeCaptureID)
		if err != nil {
			return contracts.NetworkCaptureMaterials{}, err
		}
		if r.RunID != "" || r.AttemptID != "" || r.EndpointID != "" {
			return contracts.NetworkCaptureMaterials{}, errors.New("HARMONY_CAPTURE_STORED_OWNER_MISMATCH")
		}
		plan, route, device, principalID, bindingID = r.Plan, r.Route, r.Device, r.PrincipalID, r.BindingID
		label = "HarmonyOS"
		installation = "Use the device's HarmonyOS certificate management to import ca.cer as a CA certificate where supported by that system version and device policy. This is a DER certificate, not an Apple configuration profile. The target App's TLS stack may exclude user-installed CAs."
	default:
		return contracts.NetworkCaptureMaterials{}, errors.New("NETWORK_CAPTURE_MATERIALS_UNAVAILABLE")
	}
	if s.Owner.Kind != "manual" || principalID != sessionPrincipal(s) ||
		plan.Platform != platform || plan.Owner.CaptureID != s.Capture.Facts.NativeCaptureID || plan.Owner.NetworkSessionID != s.SessionID || plan.Owner.DeviceID != s.DeviceID || plan.Owner.RouteID != s.RouteID ||
		device.Platform != platform || device.PlatformIdentityRef != s.Capture.Scope.DeviceIdentity || platform != "ios" && (device.BootIdentity != s.Capture.Scope.BootIdentity || platform != "android" && device.ConnectionGeneration != boundConnectionGeneration(s)) || platform == "ios" && !iosAgentScopeMatches(device, s.Capture.Scope) ||
		route.WorkspaceID != s.WorkspaceID || route.SessionID != s.SessionID || route.DeviceID != s.DeviceID || route.RouteID != s.RouteID || route.Platform != platform || route.HostAddress != s.Address || route.ProxyAddress != plan.ProxyAddress || route.RunID != "" || route.AttemptID != "" || route.EndpointID != "" ||
		!slices.Equal(plan.AppIDs, s.Capture.Scope.Requested.AppIDs) {
		return contracts.NetworkCaptureMaterials{}, errors.New("NETWORK_CAPTURE_MATERIAL_OWNER_CHANGED")
	}
	if platform == "android" {
		current, err := n.captureControlDevice(ctx, device)
		if err != nil {
			return contracts.NetworkCaptureMaterials{}, err
		}
		if _, err = n.androidCaptureSourceGuards(ctx, s, current); err != nil {
			return contracts.NetworkCaptureMaterials{}, err
		}
	}
	if plan.PlanHash == "" {
		return contracts.NetworkCaptureMaterials{}, errors.New("NETWORK_CAPTURE_MATERIAL_PLAN_UNCONFIRMED")
	}
	ca, err := ReadHostCA(n.DB)
	if err != nil {
		return contracts.NetworkCaptureMaterials{}, err
	}
	n.mu.Lock()
	l := n.listeners[s.SessionID]
	if !listenerLive(l) || !sameSession(l.session, s) || l.current == nil || l.current.Info.BindingID != s.BindingID || l.current.Info.OwnerScope != "manual" || l.current.Info.OwnerID != s.SessionID {
		n.mu.Unlock()
		return contracts.NetworkCaptureMaterials{}, errors.New("NETWORK_CAPTURE_MATERIAL_OWNER_CHANGED")
	}
	// Rule edits replace the current binding without replacing the manual VPN.
	// Its original capture binding must still name this same session owner.
	var originalBinding contracts.Binding
	if _, err := n.DB.GetInWorkspace(ctx, "binding", bindingID, s.WorkspaceID, &originalBinding); err != nil {
		n.mu.Unlock()
		return contracts.NetworkCaptureMaterials{}, err
	}
	if originalBinding.BindingID != bindingID || originalBinding.SessionID != s.SessionID || originalBinding.DeviceID != s.DeviceID || originalBinding.OwnerScope != "manual" || originalBinding.OwnerID != s.SessionID {
		n.mu.Unlock()
		return contracts.NetworkCaptureMaterials{}, errors.New("NETWORK_CAPTURE_MATERIAL_OWNER_CHANGED")
	}
	var currentRoute contracts.ProxyRoute
	if _, err := n.DB.GetInWorkspace(ctx, "proxy_route", route.RouteID, s.WorkspaceID, &currentRoute); err != nil {
		n.mu.Unlock()
		return contracts.NetworkCaptureMaterials{}, err
	}
	if captureHash(currentRoute) != captureHash(route) {
		n.mu.Unlock()
		return contracts.NetworkCaptureMaterials{}, errors.New("NETWORK_CAPTURE_MATERIAL_ROUTE_CHANGED")
	}
	if !bytes.Equal(ca.Cert.Raw, l.CA.Cert.Raw) {
		n.mu.Unlock()
		return contracts.NetworkCaptureMaterials{}, errors.New("NETWORK_CAPTURE_MATERIAL_LISTENER_CA_CHANGED")
	}
	der := slices.Clone(l.CA.Cert.Raw)
	n.mu.Unlock()
	caHash := digest.Hash(der)
	guide := fmt.Sprintf("<!doctype html><meta charset=utf-8><title>%s app-VPN capture CA</title><p>Session %s · capture %s</p><p>CA SHA-256: %s</p><p>This is the public host CA used by this session's TLS listener, reused across workspaces and capture windows. If its hash is unchanged and trust was already established, reuse that trust; changing workspace or capture window does not require reinstalling the CA. This materials request does not install a certificate or inspect device trust. Installed and trustVerified remain false because neither fact was verified by this read.</p><p>%s</p><p>The target App's actual TLS stack must accept this CA. System or user trust configuration alone does not prove that acceptance, and these materials do not bypass certificate pinning. VPN activation and an App allowlist do not prove App traffic or UID ownership. Keep the original App URL, Host, headers, DNS and destination port.</p>", label, html.EscapeString(s.SessionID), html.EscapeString(plan.Owner.CaptureID), caHash, installation)
	materials := contracts.NetworkCaptureMaterials{Platform: platform, CaDer: base64.StdEncoding.EncodeToString(der), GuideHtml: guide, Sha256: map[string]string{"ca.cer": caHash, "guide.html": digest.Hash([]byte(guide))}, ProfileSigned: false, Installed: false, TrustVerified: false}
	if platform == "ios" {
		profile, err := iospreparation.CertificateProfile(der)
		if err != nil {
			return materials, err
		}
		materials.Profile = base64.StdEncoding.EncodeToString(profile)
		materials.Sha256["capture.mobileconfig"] = digest.Hash(profile)
	}
	return materials, nil
}

func (n *Netplane) CaptureEnvironment(ctx context.Context, p authz.Principal, workspace string, params contracts.NetworkCaptureSessionParams) (contracts.NetworkCaptureEnvironment, error) {
	s, _, err := n.captureSession(ctx, p, workspace, params.SessionID)
	if err != nil {
		return contracts.NetworkCaptureEnvironment{}, err
	}
	var device contracts.Device
	if _, err = n.DB.Get(ctx, "device", s.DeviceID, &device); err != nil {
		return contracts.NetworkCaptureEnvironment{}, err
	}
	out := contracts.NetworkCaptureEnvironment{ExplicitProxyAvailable: n.Routes != nil && s.RouteID != "", HostRouteAvailable: n.HostRoutes != nil && n.HostRoutes.SupportsCapture(device.Platform), Platform: device.Platform, RequestedScopes: []string{}, Limitations: []string{}}
	switch device.Platform {
	case "android":
		out.CaptureMode = "app-vpn"
		out.CaptureAvailable = n.AndroidCapture != nil
		out.Limitations = []string{"Android local loopback routes take priority over VPN routes; loopback traffic, including device-to-host reverse service routes, is outside app-VPN capture", "VPN activation and an App allowlist do not prove that an App request entered the tunnel"}
		if out.CaptureAvailable {
			out.RequestedScopes = []string{"apps"}
		}
	case "ios":
		out.CaptureMode = "system-proxy"
		if device.Kind == "simulator" {
			out.Limitations = []string{"Select a capture source explicitly. A shared Mac system proxy affects other system-proxy clients and simulators, not only the selected App", "Shared-host preparation preserves the original HTTP/HTTPS upstreams and non-HTTP proxy settings. Active PAC/discovery and unsupported upstream combinations are rejected before changing system settings", "The Mac must already trust the exact listener CA; preparation never installs or trusts it. Simulator trust and target-App TLS acceptance remain independent", "Shared-host capture is manual only; Run cannot borrow it as an isolated per-App source"}
			if n.IOSPreparation != nil && n.IOSPreparation.manager != nil {
				snapshot, snapshotErr := n.IOSPreparation.Snapshot(ctx)
				if snapshotErr == nil {
					out.HostProxy, snapshotErr = hostProxySnapshot(snapshot)
				}
				if snapshotErr == nil {
					out.RequestedScopes = append(out.RequestedScopes, "shared-host")
					out.CaptureAvailable = true
				} else {
					out.CaptureErrorCode = snapshotErr.Error()
				}
			}
			_, setupErr := iossimcapture.Resolve(ctx)
			if setupErr == nil {
				out.RequestedScopes = append(out.RequestedScopes, "apps")
				if !out.CaptureAvailable {
					out.CaptureMode = "transparent-proxy"
					out.CaptureErrorCode = ""
				}
				out.CaptureAvailable = true
				out.Limitations = append(out.Limitations, "The explicit apps source uses macOS transparent TCP capture. Its source selection, host isolation, CA trust and target-App TLS acceptance require separate runtime qualification; UDP/QUIC remain outside this carrier")
			} else if !out.CaptureAvailable && out.CaptureErrorCode == "" {
				out.CaptureErrorCode = ErrIOSWriterUnavailable.Error()
			}
			break
		}
		out.CaptureMode = "app-vpn"
		if n.IOSPacketCapture == nil {
			out.CaptureErrorCode = "IOS_PACKET_CAPTURE_UNAVAILABLE"
		} else if source, _, sourceErr := n.captureNativeSource(ctx, workspace, device); sourceErr != nil {
			out.CaptureErrorCode = sourceErr.Error()
		} else if adapter, ok := n.IOSPacketCapture.config.Adapter.(providers.NetworkCaptureSourceProvider); !ok {
			out.CaptureErrorCode = "IOS_PACKET_CAPTURE_SOURCE_IDENTITY_UNAVAILABLE"
		} else {
			var carrier contracts.PreparationRecord
			if _, sourceErr := n.DB.GetInWorkspace(ctx, "preparation", device.IosAgentControl.ControlPreparationID, workspace, &carrier); sourceErr != nil {
				out.CaptureErrorCode = sourceErr.Error()
			} else if _, sourceErr := adapter.VerifyNetworkCaptureSource(ctx, device, carrier, source); sourceErr != nil {
				out.CaptureErrorCode = sourceErr.Error()
			} else {
				out.CaptureAvailable = true
			}
		}
		out.RequestedScopes = []string{"connection"}
		out.Limitations = []string{
			"Vilox Agent sends IP packets through an authenticated tunnel to this computer; Wi-Fi proxy settings are not changed",
			"An unmanaged iPhone requires connection scope, including other Apps on the same VPN connection; packet traffic is not attributed to an App or UID",
			"The Agent VPN requires iOS 17.4 or later and signed Network Extension and App Group capabilities; system authorization is separate from product approval",
			"CA trust, actual App HTTPS acceptance and HTTP Mock coverage are independent; UDP/QUIC forwarding does not establish HTTP/3 decoding or Mock support",
		}
	case "harmony":
		if device.Kind == "simulator" {
			out.CaptureMode = "transparent-proxy"
			out.CaptureAvailable = out.HostRouteAvailable
			out.Limitations = []string{"This Harmony simulator does not support Agent VPN capture. Lab fixtures use an owned reverse service route; app traffic is captured through the signed host VM process by the macOS transparent capture. UDP/QUIC remain outside this carrier."}
			if _, setupErr := iossimcapture.Resolve(ctx); setupErr == nil {
				out.CaptureAvailable = true
				out.RequestedScopes = append(out.RequestedScopes, "apps")
			} else {
				out.CaptureErrorCode = setupErr.Error()
			}
			break
		}
		out.CaptureMode = "app-vpn"
		out.CaptureAvailable = n.HarmonyCapture != nil
		if out.CaptureAvailable {
			out.RequestedScopes = []string{"apps"}
		}
		out.Limitations = []string{"Public VPN Extension approval and an authenticated packet carrier are required", "The public API cannot query stored system VPN permission; unknown is not denial", "Bundle policy does not identify an individual HTTP flow's process"}
	default:
		return out, errors.New("NETWORK_CAPTURE_PLATFORM_UNAVAILABLE")
	}
	return out, nil
}

// CapturePreparationError carries the current Session preparation facts before
// a Run or device input is dispatched. The caller can present its one owning
// Session, rather than manufacturing a failed case for missing system rights.
type CapturePreparationError struct {
	Session Session
	Code    string
}

func (e *CapturePreparationError) Error() string { return e.Code }

func (n *Netplane) ValidateCaptureSelection(ctx context.Context, workspace, sessionID, deviceID, definitionHash, appID string) (Session, error) {
	return n.validateCaptureSelection(ctx, workspace, sessionID, deviceID, definitionHash, appID, true)
}

func (n *Netplane) ValidateCaptureReadiness(ctx context.Context, workspace, sessionID, deviceID, definitionHash, appID string) (Session, error) {
	return n.validateCaptureSelection(ctx, workspace, sessionID, deviceID, definitionHash, appID, appID != "")
}

func (n *Netplane) validateCaptureSelection(ctx context.Context, workspace, sessionID, deviceID, definitionHash, appID string, checkApp bool) (Session, error) {
	var s Session
	if _, err := n.DB.GetInWorkspace(ctx, "network_session", sessionID, workspace, &s); err != nil {
		return s, err
	}
	reject := func(code string) (Session, error) { return s, &CapturePreparationError{Session: s, Code: code} }
	if s.SessionID != sessionID || s.DeviceID != deviceID || s.State != "active" || s.Owner.Kind != "manual" || s.Capture.GrantedRunID != "" {
		return reject("NETWORK_CAPTURE_SESSION_NOT_READY")
	}
	c := s.Capture
	if c.State != "ready" || c.Grant.ScopeHash == "" || c.ScopeHash != captureHash(c.Scope) || c.Grant.ScopeHash != c.ScopeHash || captureHash(c.Grant.Scope) != c.ScopeHash || !capturePermissionAdmissible(c) {
		return reject("NETWORK_CAPTURE_RUN_AUTHORIZATION_REQUIRED")
	}
	if c.Scope.Authority.Kind != "definition" || c.Scope.Authority.DefinitionHash != definitionHash || c.Scope.WorkspaceID != workspace || c.Scope.SessionID != sessionID || c.Scope.DeviceID != deviceID || checkApp && c.Scope.Requested.Kind == "apps" && !slices.Contains(c.Scope.Requested.AppIDs, appID) {
		return reject("NETWORK_CAPTURE_DEFINITION_SCOPE_CHANGED")
	}
	if ca := NetworkTestCA(s); ca.State == "not_ready" {
		return reject(ca.Code)
	}
	var device contracts.Device
	if _, err := n.DB.Get(ctx, "device", deviceID, &device); err != nil {
		return s, err
	}
	if device.Kind == "simulator" && (device.Platform == "ios" || device.Platform == "harmony") && c.Scope.Requested.Kind != "host-route" && !isExplicitProxyCapture(s) && !isHostCapture(s) {
		return reject(iossimcapture.SetupRequired)
	}
	if device.Platform == "android" && c.Scope.Requested.Kind == "apps" {
		if _, err := n.androidCaptureSourceGuards(ctx, s, device); err != nil {
			return s, err
		}
	} else if isHostCapture(s) {
		if err := n.validateHostCaptureSource(ctx, s, device); err != nil {
			return s, err
		}
	} else if isIOSPacketCapture(s) {
		if !iosAgentScopeMatches(device, c.Scope) {
			return reject("NETWORK_CAPTURE_DEVICE_IDENTITY_CHANGED")
		}
	} else if device.PlatformIdentityRef != c.Scope.DeviceIdentity || device.BootIdentity != c.Scope.BootIdentity || device.ConnectionGeneration != boundConnectionGeneration(s) {
		return reject("NETWORK_CAPTURE_DEVICE_IDENTITY_CHANGED")
	}
	if isHostRouteCapture(s) {
		if err := n.hostRouteDefinitionAdmission(ctx, s); err != nil {
			return s, err
		}
	}
	if isExplicitProxyCapture(s) {
		if _, err := n.explicitProxyRoute(ctx, s, c.Scope); err != nil {
			return s, err
		}
	}
	return s, nil
}

// Global selection validation checks only the requested frozen scope. Current
// permission, connectivity and resource readiness belong to each device lane.
func (n *Netplane) ValidateCaptureScopeSelection(ctx context.Context, workspace, sessionID, deviceID, definitionHash, appID string) (Session, error) {
	var s Session
	if _, err := n.DB.GetInWorkspace(ctx, "network_session", sessionID, workspace, &s); err != nil {
		return s, err
	}
	if s.SessionID != sessionID || s.WorkspaceID != workspace || s.DeviceID != deviceID || deviceID == "" {
		return s, errors.New("NETWORK_SESSION_SELECTION_INVALID")
	}
	c := s.Capture
	if c.ScopeHash == "" {
		return s, nil
	}
	if c.ScopeHash != captureHash(c.Scope) || c.Scope.WorkspaceID != workspace || c.Scope.SessionID != sessionID || c.Scope.DeviceID != deviceID || c.Scope.Authority.Kind == "definition" && c.Scope.Authority.DefinitionHash != definitionHash || c.Scope.Requested.Kind == "apps" && !slices.Contains(c.Scope.Requested.AppIDs, appID) {
		return s, errors.New("NETWORK_CAPTURE_DEFINITION_SCOPE_CHANGED")
	}
	return s, nil
}

// Called under n.mu before a Run owns any binding. It consumes a grant for this
// frozen Run and approved source, never a nearby manual approval.
func (n *Netplane) captureRunAdmissionLocked(ctx context.Context, s Session, runID string) error {
	c := s.Capture
	if c.State != "ready" || c.Grant.ScopeHash == "" || c.ScopeHash != c.Grant.ScopeHash || c.ScopeHash != captureHash(c.Scope) || captureHash(c.Grant.Scope) != c.ScopeHash || c.Scope.Authority.Kind != "definition" || c.GrantedRunID != "" && c.GrantedRunID != runID || !capturePermissionAdmissible(c) {
		return errors.New("NETWORK_CAPTURE_RUN_AUTHORIZATION_REQUIRED")
	}
	if ca := NetworkTestCA(s); ca.State == "not_ready" {
		return errors.New(ca.Code)
	}
	var run contracts.Run
	if _, err := n.DB.GetInWorkspace(ctx, "run", runID, s.WorkspaceID, &run); err != nil {
		return err
	}
	var device contracts.Device
	if _, err := n.DB.Get(ctx, "device", s.DeviceID, &device); err != nil {
		return err
	}
	if run.DefinitionHash != c.Scope.Authority.DefinitionHash {
		return errors.New("NETWORK_CAPTURE_RUN_SCOPE_CHANGED")
	}
	if device.Platform == "android" && c.Scope.Requested.Kind == "apps" {
		if _, err := n.androidCaptureSourceGuards(ctx, s, device); err != nil {
			return err
		}
	} else if isHostCapture(s) {
		if err := n.validateHostCaptureSource(ctx, s, device); err != nil {
			return err
		}
	} else if isIOSPacketCapture(s) {
		if !iosAgentScopeMatches(device, c.Scope) {
			return errors.New("NETWORK_CAPTURE_RUN_SCOPE_CHANGED")
		}
	} else if device.PlatformIdentityRef != c.Scope.DeviceIdentity || device.BootIdentity != c.Scope.BootIdentity || device.ConnectionGeneration != boundConnectionGeneration(s) {
		return errors.New("NETWORK_CAPTURE_RUN_SCOPE_CHANGED")
	}
	if isExplicitProxyCapture(s) {
		if !explicitProxyGranted(s) {
			return errors.New("NETWORK_CAPTURE_RUN_AUTHORIZATION_REQUIRED")
		}
		_, err := n.explicitProxyGuardsLocked(ctx, s)
		return err
	}
	if isHostRouteCapture(s) {
		return n.hostRouteDefinitionAdmission(ctx, s)
	}
	return nil
}

// The active owner is singular. Handover records the manual resource owner for
// return, rather than retaining a second mutable principalId on Session.
func sessionPrincipal(s Session) string {
	if s.Owner.Kind == "manual" {
		return s.Owner.PrincipalID
	}
	return s.Handover.ManualOwner.PrincipalID
}

// Closing publishes only the exact platform closure proofs already obtained by
// the ordinary close path. A Session state alone never proves OS restoration.
func (n *Netplane) captureClosureFacts(ctx context.Context, s Session) (contracts.NetworkSessionCapture, error) {
	c := s.Capture
	if c.ScopeHash == "" {
		return c, nil
	}
	c.State = "closed"
	c.UpdatedAt = store.Now()
	c.Facts.ProxyVerified = false
	if isExplicitProxyCapture(s) {
		return n.explicitProxyClosureFacts(ctx, s)
	}
	if isHostRouteCapture(s) {
		if _, err := n.hostRouteProofLocked(ctx, s); err != nil {
			return c, err
		}
		r, _, err := n.hostRouteRecord(ctx, s)
		if err != nil {
			return c, err
		}
		c.Facts.ConfiguredScope = contracts.NetworkCaptureScope{}
		c.Facts.RestoreVerified = false
		c.Facts.TrafficVerified = false
		if !slices.Contains(c.Facts.EvidenceRefs, r.ProofRef) {
			c.Facts.EvidenceRefs = append(c.Facts.EvidenceRefs, r.ProofRef)
		}
		return c, nil
	}
	if isHostCapture(s) {
		if _, err := n.hostCaptureProofLocked(ctx, s); err != nil {
			return c, err
		}
		r, _, err := n.hostCaptureRecord(ctx, s)
		if err != nil {
			return c, err
		}
		c.Facts.ConfiguredScope = contracts.NetworkCaptureScope{}
		c.Facts.ProxyVerified = false
		c.Facts.RestoreVerified = true
		c.Facts.EvidenceRefs = append(c.Facts.EvidenceRefs, r.ProofRef)
		return c, nil
	}
	switch c.Facts.Platform {
	case "harmony":
		if c.Facts.NativeCaptureID == "" {
			return c, nil
		}
		if n.HarmonyCapture == nil {
			return c, errors.New("HARMONY_CAPTURE_CLEANUP_REQUIRED")
		}
		r, _, err := n.HarmonyCapture.record(ctx, s.WorkspaceID, c.Facts.NativeCaptureID)
		if err != nil {
			return c, err
		}
		if !r.Closed || r.ProofRef == "" {
			return c, errors.New("HARMONY_CAPTURE_STOP_UNCONFIRMED")
		}
		c.Facts.RestoreVerified = true
		c.Facts.ErrorCode = ""
		c.Facts.TrafficVerified = false
		c.Facts.AdmissionProof, c.Facts.SystemConsent = r.Result.AdmissionProof, r.Result.SystemConsent
		c.Facts.ConfiguredScope = contracts.NetworkCaptureScope{}
		c.Facts.EvidenceRefs = append(c.Facts.EvidenceRefs, r.ProofRef)
	case "android":
		if c.Facts.NativeCaptureID == "" {
			return c, nil
		}
		if n.AndroidCapture == nil {
			return c, errors.New("ANDROID_CAPTURE_CLEANUP_REQUIRED")
		}
		record, _, err := n.AndroidCapture.record(ctx, s.WorkspaceID, c.Facts.NativeCaptureID)
		if err != nil {
			return c, err
		}
		if _, err := n.androidCaptureProofLocked(ctx, s); err != nil {
			return c, err
		}
		// The exact capture/closure proof can also be committed by verified
		// executor retirement. It ends the resource without changing the old
		// native Stop receipt or certifying its unfinished traffic.
		c.Facts.RestoreVerified = record.Capture.State == "closed" || record.Capture.NativeResult.TunClosed && record.Capture.NativeResult.ProducersRetired
		c.Facts.ConfiguredScope = contracts.NetworkCaptureScope{}
		c.Facts.TrafficVerified = false
		c.Facts.EvidenceRefs = append(c.Facts.EvidenceRefs, record.Capture.ProofRef)
	case "ios":
		if isIOSPacketCapture(s) {
			return n.iosPacketSessionClosureFacts(ctx, s, c)
		}
		if c.Facts.IosPlanID == "" {
			return c, nil
		}
		if n.IOSPreparation == nil {
			return c, ErrIOSWriterUnavailable
		}
		d, _, err := n.IOSPreparation.document(ctx, s.WorkspaceID, c.Facts.IosPlanID)
		if err != nil {
			return c, err
		}
		if c.Facts.HostProxyConfiguration, err = hostProxyConfiguration(d.Record); err != nil {
			return c, err
		}
		if d.Claimed {
			var closure contracts.ResourceClosure
			if _, err = n.DB.GetInWorkspace(ctx, "closure", preparationResourceID(d.Record.Plan.ID), s.WorkspaceID, &closure); err != nil {
				return c, err
			}
			if closure.Status != "closed" || closure.ProofRef == "" {
				return c, errors.New("IOS_PREPARATION_CLOSURE_PUBLICATION_REQUIRED")
			}
			c.Facts.RestoreVerified = d.Record.RestoreVerified
			c.Facts.IosConfiguration = physicalConfigurationFacts(d.Record)
			c.Facts.EvidenceRefs = append(c.Facts.EvidenceRefs, closure.ProofRef)
		}
	}
	return c, nil
}
