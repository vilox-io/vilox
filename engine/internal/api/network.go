package api

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"time"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/errs"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/store"
)

type routePreparationError struct {
	sessionID string
	route     contracts.ProxyRoute
	cause     error
}

func (e *routePreparationError) Error() string { return "PROXY_ROUTE_PREPARATION_FAILED" }
func (e *routePreparationError) Unwrap() error { return e.cause }

// Only known domain codes may leave this wrapper. Persistence and validation
// errors can contain SQL or document values and must never become diagnostics.
func (e *routePreparationError) causeCode() string {
	if errors.Is(e.cause, store.ErrDeviceRoutePortBusy) {
		return "DEVICE_ROUTE_PORT_BUSY"
	}
	if errors.Is(e.cause, store.ErrConflict) {
		return "REVISION_CONFLICT"
	}
	if errors.Is(e.cause, store.ErrNotFound) {
		return "NOT_FOUND"
	}
	code := errs.CodeOf(e.cause)
	switch code {
	case "PROXY_ROUTE_SESSION_CHANGED", "PROXY_ROUTE_PORT_OWNER_UNRESOLVED", "PROXY_ROUTE_PORT_CLOSURE_UNCONFIRMED",
		"PROXY_ROUTE_PREVIOUS_NOT_CLOSED", "PROXY_ROUTE_PREVIOUS_CLOSURE_UNCONFIRMED",
		"PROXY_ROUTE_OWNER_REQUIRED", "PROXY_ROUTE_SESSION_NOT_AVAILABLE", "PROXY_ROUTE_ADAPTER_UNSUPPORTED", "PROXY_ROUTE_PLAN_INVALID",
		"PROXY_ROUTE_LISTENER_UNAVAILABLE", "PROXY_ROUTE_LISTENER_LOST_DURING_PREPARATION", "PROXY_ROUTE_OPEN_UNCONFIRMED", "PROXY_ROUTE_READY_NOT_PUBLISHED",
		"PROXY_ROUTE_RECEIPT_OWNER_CHANGED", "PROXY_ROUTE_RESOURCE_OWNER_MISMATCH", "PROXY_ENDPOINT_OWNER_CHANGED", "PROXY_CARRIER_OWNER_CHANGED",
		"HARMONY_CAPTURE_CLEANUP_REQUIRED", "ANDROID_CAPTURE_DEVICE_OWNER_CHANGED", "ANDROID_CAPTURE_CLEANUP_REQUIRED",
		"ANDROID_PROXY_REVERSE_BOOT_CHANGED", "ANDROID_PROXY_REVERSE_BOOT_UNCONFIRMED",
		"IOS_AGENT_CONTROL_ORIGINAL_SOURCE_STILL_OWNED", "IOS_AGENT_CONTROL_DELIVERY_REQUIRED", "IOS_AGENT_CONTROL_PREPARATION_UNCONFIRMED",
		"IOS_AGENT_CONTROL_INTERFACE_FACTS_INVALID", "IOS_AGENT_CONTROL_NOT_PREPARED", "IOS_AGENT_CONTROL_DEVICE_BUSY",
		"NETWORK_ROUTE_OPENING_SESSION_REQUIRED", "NETWORK_AUTOMATIC_OPEN_INTENT_CHANGED", "NETWORK_ROUTE_DEVICE_CHANGED",
		"NETWORK_ROUTE_INTERFACE_FACTS_INVALID", "NETWORK_ROUTE_MULTIPLE_LOCAL_NETWORKS", "NETWORK_ROUTE_NO_SHARED_NETWORK", "NATIVE_NETWORK_INTERFACES_UNAVAILABLE":
		return code
	default:
		return "OPERATION_FAILED"
	}
}

func (s *Server) networkOperation(ctx context.Context, p authz.Principal, r contracts.APIRequest) (any, error) {
	x := r.Params
	ws := r.WorkspaceID
	switch r.Method {
	case "network.prepare":
		params, err := decodeParams[contracts.NetworkCapturePrepareParams](x)
		if err != nil {
			return nil, err
		}
		if err = s.requireIOSConfigurationControl(ctx, p, ws, params.SessionID, params.CaptureScope.Kind); err != nil {
			return nil, err
		}
		return s.Net.PrepareCapture(ctx, p, ws, params)
	case "network.authorize":
		params, err := decodeParams[contracts.NetworkCaptureAuthorizeParams](x)
		if err != nil {
			return nil, err
		}
		if err = s.requireIOSConfigurationControl(ctx, p, ws, params.SessionID, ""); err != nil {
			return nil, err
		}
		return s.Net.AuthorizeCapture(ctx, p, ws, r.RequestID, params)
	case "network.verify", "network.materials", "network.environment":
		params, err := decodeParams[contracts.NetworkCaptureSessionParams](x)
		if err != nil {
			return nil, err
		}
		switch r.Method {
		case "network.verify":
			if err = s.requireIOSConfigurationControl(ctx, p, ws, params.SessionID, ""); err != nil {
				return nil, err
			}
			return s.Net.VerifyCapture(ctx, p, ws, params)
		case "network.materials":
			return s.Net.CaptureMaterials(ctx, p, ws, params)
		default:
			return s.Net.CaptureEnvironment(ctx, p, ws, params)
		}
	case "network.decoder.context.delete":
		return s.deleteDecoderContext(ctx, r.WorkspaceID, str(r.Params, "contextId"))
	case "network.decoder.context.create":
		return s.createDecoderContext(ctx, r)
	case "network.decoder.context.list":
		return s.listDecoderContexts(ctx, r.WorkspaceID)

	case "network.recording.export":
		return s.exportNetworkRecording(ctx, ws, str(x, "recordingId"))
	case "network.decoders":
		return s.DecoderCatalog(ctx)
	case "network.decodeFlow":
		return s.decodeNetworkFlow(ctx, p, r)
	case "network.decodeStream.open", "network.decodeStream.read", "network.decodeStream.close":
		return s.decodeNetworkStream(ctx, p, r)
	case "network.status":
		sessions, err := s.Net.Sessions(ctx, ws)
		if err != nil {
			return nil, err
		}
		return sessions, nil
	case "network.testSessions":
		return s.networkTestSessions(ctx, ws, x)
	case "network.testSession.start":
		params, err := decodeParams[networkTestSessionStartParams](x)
		if err != nil {
			return nil, err
		}
		return s.startNetworkTestSession(ctx, p, ws, r.RequestID, params)
	case "network.testSession.rebind":
		params, err := decodeParams[networkTestSessionRebindParams](x)
		if err != nil {
			return nil, err
		}
		return s.rebindNetworkTestSession(ctx, p, ws, params)
	case "network.testSession.stop":
		params, err := decodeParams[networkTestSessionStopParams](x)
		if err != nil {
			return nil, err
		}
		return s.stopNetworkTestSession(ctx, p, ws, params)
	case "network.flows":
		return s.Net.FlowPage(ctx, ws, str(x, "sessionId"), str(x, "bindingId"), str(x, "cursor"), networkPageLimit(x))
	case "network.decodeProto":
		params, err := decodeParams[contracts.ProtoDecodeParams](x)
		if err != nil {
			return nil, err
		}
		return s.Net.DecodeProto(ctx, ws, p.ID, params)
	case "network.open":
		rules, e := decodeParams[[]netplane.Rule](x["rules"])
		if e != nil {
			return nil, e
		}
		var device contracts.Device
		if id := str(x, "deviceId"); id != "" {
			device, e = s.Authority.Device(ctx, id)
			if e != nil {
				return nil, e
			}
		}
		if x["automatic"] == true {
			return s.openAutomaticNetwork(ctx, p, ws, device, rules)
		}
		var routeRequest contracts.ProxyRouteRequest
		if x["route"] != nil {
			if device.DeviceID == "" {
				return nil, errors.New("NETWORK_DEVICE_ASSOCIATION_REQUIRED")
			}
			if s.Net.Routes == nil {
				return nil, errors.New("PROXY_ROUTE_MANAGER_UNAVAILABLE")
			}
			routeRequest, e = decodeParams[contracts.ProxyRouteRequest](x["route"])
			if e != nil {
				return nil, e
			}
			if e = s.Net.Routes.Preflight(device, str(x, "listenAddress"), str(x, "sourceAddress"), routeRequest); e != nil {
				return nil, e
			}
		}
		session, e := s.Net.Open(ctx, netplane.Session{WorkspaceID: ws, Owner: contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: p.ID}, DeviceID: device.DeviceID, Address: str(x, "listenAddress"), SourceAddress: str(x, "sourceAddress"), Rules: rules})
		if e != nil || x["route"] == nil {
			return session, e
		}
		route, e := s.Net.PrepareProxyRoute(ctx, ws, session.SessionID, device, routeRequest)
		if e != nil {
			return nil, &routePreparationError{sessionID: session.SessionID, route: route, cause: e}
		}
		_, e = s.Store.GetInWorkspace(ctx, "network_session", session.SessionID, ws, &session)
		return session, e
	case "network.prepareRoute":
		var session netplane.Session
		if _, e := s.Store.GetInWorkspace(ctx, "network_session", str(x, "sessionId"), ws, &session); e != nil {
			return nil, e
		}
		if session.DeviceID == "" {
			return nil, errors.New("NETWORK_DEVICE_ASSOCIATION_REQUIRED")
		}
		device, e := s.Authority.Device(ctx, session.DeviceID)
		if e != nil {
			return nil, e
		}
		request, e := decodeParams[contracts.ProxyRouteRequest](x["route"])
		if e != nil {
			return nil, e
		}
		return s.Net.PrepareProxyRoute(ctx, ws, session.SessionID, device, request)
	case "network.route":
		if s.Net.Routes == nil {
			return nil, errors.New("PROXY_ROUTE_MANAGER_UNAVAILABLE")
		}
		return s.Net.Routes.Get(ctx, ws, str(x, "routeId"))
	case "network.review":
		rules, e := decodeParams[[]netplane.Rule](x["rules"])
		if e != nil {
			return nil, e
		}
		flows := stringsParam(x, "flowIds")
		return s.Net.Review(ctx, ws, p.ID, rules, flows)
	case "network.rules.save":
		rules, e := decodeParams[[]netplane.Rule](x["rules"])
		if e != nil {
			return nil, e
		}
		return s.Net.SaveRules(ctx, ws, rules)
	case "network.apply":
		generations, e := decodeParams[map[string]string](x["expectedGenerations"])
		if e != nil {
			return nil, e
		}
		selections, e := decodeParams[[]contracts.NetworkMockStateSelection](x["stateSelections"])
		if e != nil {
			return nil, e
		}
		return s.Net.ApplyRevision(ctx, ws, str(x, "revision"), stringsParam(x, "sessionIds"), generations, selections...)
	case "network.mockState.get":
		return s.Net.MockState(ctx, ws, str(x, "stateRef"), str(x, "generation"))
	case "network.mockState.reset":
		return s.Net.ResetMockState(ctx, ws, str(x, "stateRef"), str(x, "expectedGeneration"))
	case "network.close":
		if err := s.requireIOSConfigurationControl(ctx, p, ws, str(x, "sessionId"), ""); err != nil {
			return nil, err
		}
		sessionID := str(x, "sessionId")
		// Presence is replaceable discovery state, not capture ownership.
		// Refresh the exact device before either close path so a stale absent
		// marker cannot turn a reachable close into an indefinite wait. The
		// close remains the authority when a bounded refresh is unavailable.
		var session contracts.NetworkSession
		if _, loadErr := s.Store.GetInWorkspace(ctx, "network_session", sessionID, ws, &session); loadErr == nil && session.DeviceID != "" && s.Authority != nil {
			refreshCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			_, _ = s.Authority.List(refreshCtx, true, session.DeviceID)
			cancel()
		}
		if x["sourceTermination"] != nil {
			if err := p.Require("network.manual", ws, true); err != nil {
				return nil, err
			}
			selection, err := decodeParams[contracts.NetworkCaptureSourceTerminationRequest](x["sourceTermination"])
			if err != nil {
				return nil, err
			}
			if err := s.Net.CloseSessionSource(ctx, p, ws, sessionID, r.RequestID, selection); err != nil {
				return nil, err
			}
		} else if err := s.Net.CloseSession(ctx, ws, sessionID); err != nil {
			return nil, err
		}
		// Closing a Run-owned capture source can succeed before its owning Run
		// restores and releases the Session. Report the Session's final state.
		if _, err := s.Store.GetInWorkspace(ctx, "network_session", sessionID, ws, &session); err != nil {
			return nil, err
		}
		return map[string]any{"closed": session.State == "ended"}, nil
	case "network.ca":
		ca, e := netplane.ReadHostCA(s.Store)
		if e != nil {
			return nil, e
		}
		return map[string]any{"pem": string(ca.PEM), "hash": fmt.Sprintf("%x", sha256.Sum256(ca.Cert.Raw)), "trustNotVerified": true}, nil
	case "network.labCertificate":
		if !p.IsOperator() {
			return nil, errors.New("OPERATOR_SOCKET_REQUIRED")
		}
		csr, err := base64.StdEncoding.Strict().DecodeString(str(x, "csrDer"))
		if err != nil {
			return nil, errors.New("LAB_CERTIFICATE_CSR_INVALID")
		}
		var addresses []string
		items, ok := x["addresses"].([]any)
		if !ok {
			return nil, errors.New("LAB_CERTIFICATE_ADDRESSES_INVALID")
		}
		for _, item := range items {
			address, ok := item.(string)
			if !ok {
				return nil, errors.New("LAB_CERTIFICATE_ADDRESSES_INVALID")
			}
			addresses = append(addresses, address)
		}
		ca, err := netplane.ReadHostCA(s.Store)
		if err != nil {
			return nil, err
		}
		certificate, notAfter, err := ca.IssueLabServer(csr, addresses)
		if err != nil {
			return nil, err
		}
		der, _ := pem.Decode(certificate)
		if der == nil {
			return nil, errors.New("LAB_CERTIFICATE_ISSUE_FAILED")
		}
		leafHash := sha256.Sum256(der.Bytes)
		return map[string]any{
			"certificatePem": string(certificate), "caPem": string(ca.PEM),
			"caDerBase64": base64.StdEncoding.EncodeToString(ca.Cert.Raw),
			"caSha256":    fmt.Sprintf("%x", sha256.Sum256(ca.Cert.Raw)),
			"leafSha256":  hex.EncodeToString(leafHash[:]),
			"notAfter":    notAfter.UTC().Format(time.RFC3339)}, nil
	case "network.snapshot":
		snapshot, err := s.Net.CaptureSnapshot(ctx, ws, str(x, "sessionId"))
		if err != nil {
			return nil, err
		}
		return s.Net.SnapshotSummary(ctx, ws, snapshot.SnapshotID)
	case "network.snapshots":
		return s.Net.SnapshotPage(ctx, ws, str(x, "sessionId"), str(x, "cursor"), networkPageLimit(x))
	case "network.snapshotInfo":
		return s.Net.SnapshotSummary(ctx, ws, str(x, "snapshotId"))
	case "network.snapshotFlows":
		return s.Net.SnapshotFlowPage(ctx, ws, str(x, "snapshotId"), str(x, "cursor"), networkPageLimit(x))
	case "network.streamChunks":
		return s.Net.StreamPage(ctx, ws, str(x, "flowId"), str(x, "snapshotId"), str(x, "cursor"), networkPageLimit(x))
	case "network.flowRead":
		return s.Net.FlowRead(ctx, ws, str(x, "flowId"), str(x, "snapshotId"), str(x, "cursor"))
	default:
		return nil, errors.New("UNKNOWN_METHOD")
	}
}

// Physical Settings preparation includes native navigation and configuration;
// network permission alone does not authorize controlling the phone.
func (s *Server) requireIOSConfigurationControl(ctx context.Context, p authz.Principal, workspace, sessionID, requestedKind string) error {
	var session netplane.Session
	if _, err := s.Store.GetInWorkspace(ctx, "network_session", sessionID, workspace, &session); err != nil {
		return err
	}
	if session.DeviceID == "" {
		return nil
	}
	if requestedKind == "" {
		if session.Capture.Facts.IosPlanID == "" {
			return nil
		}
		requestedKind = session.Capture.Scope.Requested.Kind
	}
	if requestedKind == "explicit-proxy" || requestedKind == "host-route" {
		return nil
	}
	device, err := s.Authority.Device(ctx, session.DeviceID)
	if err != nil {
		return err
	}
	if device.Platform == "ios" && device.Kind == "physical" {
		return p.Require("control.manual", workspace, true)
	}
	return nil
}

func networkPageLimit(params map[string]any) int {
	if params["limit"] == nil {
		return 0
	}
	value, valid := contracts.JSONInteger(params["limit"])
	if !valid || value < 1 || value > 100 {
		return -1
	}
	return int(value)
}
