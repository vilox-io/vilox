package api

import (
	"context"
	"dev.vilox/engine/internal/appsdk"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"errors"
	"strings"
)

func (s *Server) appSDKOperation(ctx context.Context, p authz.Principal, r contracts.APIRequest) (any, error) {
	if s.SDK == nil {
		return nil, errors.New("APP_SDK_UNAVAILABLE")
	}
	if r.Method == "device.app.sdk.reconcile" {
		return s.SDK.Reconcile(ctx, r.WorkspaceID, p.ID, str(r.Params, "inputId"))
	}
	hold := str(r.Params, "holdId")
	h, err := s.Authority.Hold(ctx, hold, r.WorkspaceID)
	if err != nil {
		return nil, err
	}
	if h.OwnerKind != "manual" || h.PrincipalID != p.ID {
		return nil, errors.New("FORBIDDEN")
	}
	if strings.HasSuffix(r.Method, ".close") {
		err := s.SDK.CloseHold(ctx, r.WorkspaceID, hold)
		return map[string]any{"closed": err == nil}, err
	}
	app := str(r.Params, "app")
	if strings.HasSuffix(r.Method, ".connect") {
		q, err := decodeParams[contracts.AppSDKConnectParams](r.Params["request"])
		if err != nil {
			return nil, err
		}
		if q.App != "" && q.App != app {
			return nil, errors.New("INVALID_METHOD_PARAMETERS")
		}
		session, err := s.SDK.Connect(ctx, r.WorkspaceID, hold, "", appsdk.ConnectRequest{PluginID: q.PluginID, PluginVersion: q.PluginVersion, BridgeID: q.BridgeID, App: app, ExpectedSDKDeviceID: q.ExpectedSDKDeviceID})
		if err != nil {
			return nil, err
		}
		return session.Wire(), nil
	}
	q, err := decodeParams[contracts.AppSDKCallParams](r.Params["request"])
	if err != nil {
		return nil, err
	}
	if q.App != "" && q.App != app {
		return nil, errors.New("INVALID_METHOD_PARAMETERS")
	}
	result, err := s.SDK.Call(ctx, r.WorkspaceID, hold, "", q.InputID, app, appsdk.CallRequest{PluginID: q.PluginID, PluginVersion: q.PluginVersion, BridgeID: q.BridgeID, Tool: q.Tool, Params: q.Params, ExpectedSDKDeviceID: q.ExpectedSDKDeviceID})
	if err != nil && result.Input == nil {
		return nil, err
	}
	return result.Wire(), nil
}
