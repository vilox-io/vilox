package api

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/netplane"
)

type routePreparationError struct {
	sessionID string
	route     contracts.ProxyRoute
	cause     error
}

func (e *routePreparationError) Error() string { return "PROXY_ROUTE_PREPARATION_FAILED" }
func (e *routePreparationError) Unwrap() error { return e.cause }

func (s *Server) networkOperation(ctx context.Context, p authz.Principal, r contracts.APIRequest) (any, error) {
	x := r.Params
	ws := r.WorkspaceID
	switch r.Method {
	case "network.androidCapture.prepare", "network.androidCapture.consent", "network.androidCapture.start", "network.androidCapture.stop", "network.androidCapture.status", "network.androidCapture.events":
		return s.androidCaptureOperation(ctx, p, r)
	case "network.iosPreparation.snapshot", "network.iosPreparation.plan", "network.iosPreparation.get", "network.iosPreparation.apply", "network.iosPreparation.verify", "network.iosPreparation.close", "network.iosPreparation.materials":
		return s.iosPreparationOperation(ctx, p, r)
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
		session, e := s.Net.Open(ctx, netplane.Session{WorkspaceID: ws, PrincipalID: p.ID, DeviceID: device.DeviceID, Address: str(x, "listenAddress"), SourceAddress: str(x, "sourceAddress"), Rules: rules})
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
		return map[string]any{"closed": true}, s.Net.CloseSession(ctx, ws, str(x, "sessionId"))
	case "network.resume":
		return s.Orchestrator.NetworkResume(ctx, ws, str(x, "sessionId"), str(x, "expectedGeneration"))
	case "network.ca":
		ca, e := netplane.ReadCA(s.Store, ws)
		if e != nil {
			return nil, e
		}
		return map[string]any{"pem": string(ca.PEM), "hash": digest.Hash(ca.PEM), "trustNotVerified": true}, nil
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
