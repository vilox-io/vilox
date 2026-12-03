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
	case "PROXY_ROUTE_PREVIOUS_NOT_CLOSED",
		"PROXY_ROUTE_OWNER_REQUIRED", "PROXY_ROUTE_SESSION_NOT_AVAILABLE", "PROXY_ROUTE_ADAPTER_UNSUPPORTED", "PROXY_ROUTE_PLAN_INVALID",
		"PROXY_ROUTE_LISTENER_UNAVAILABLE", "PROXY_ROUTE_LISTENER_LOST_DURING_PREPARATION",
		"HARMONY_CAPTURE_CLEANUP_REQUIRED", "ANDROID_CAPTURE_CLEANUP_REQUIRED",
		"IOS_AGENT_CONTROL_DELIVERY_REQUIRED",
		"IOS_AGENT_CONTROL_INTERFACE_FACTS_INVALID", "IOS_AGENT_CONTROL_NOT_PREPARED", "IOS_AGENT_CONTROL_DEVICE_BUSY",
		"NETWORK_ROUTE_OPENING_SESSION_REQUIRED",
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
	case "network.environment.get":
		return s.networkEnvironmentGet(ctx, ws)
	case "network.environment.set":
		return s.networkEnvironmentSet(ctx, r)
	case "network.environment.clear":
		return s.networkEnvironmentClear(ctx, ws)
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
	case "network.flows":
		return s.Net.FlowPageWithText(ctx, ws, str(x, "sessionId"), str(x, "bindingId"), str(x, "cursor"), networkPageLimit(x), str(x, "text"))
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
		if str(x, "listenAddress") == "" {
			deviceID := str(x, "deviceId")
			sessionID, err := networkOpenSession(deviceID,
				func() (string, error) { return s.EnsureRunNetwork(ctx, ws, deviceID, "") },
				func() (string, error) { return s.ensureMacProxySession(ctx, ws) })
			if err != nil {
				return nil, err
			}
			var session contracts.NetworkSession
			_, err = s.Store.GetInWorkspace(ctx, "network_session", sessionID, ws, &session)
			return session, err
		}
		var device contracts.Device
		if id := str(x, "deviceId"); id != "" {
			device, e = s.Authority.Device(ctx, id)
			if e != nil {
				return nil, e
			}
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

// networkOpenSession selects the fixed session for an open request without an
// explicit listen address. Callers keep the explicit-address mode unchanged.
func networkOpenSession(deviceID string, device, mac func() (string, error)) (string, error) {
	if deviceID != "" {
		return device()
	}
	return mac()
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
