package orchestrator

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/appsdk"
	"dev.vilox/engine/internal/contracts"
)

func (o *Orchestrator) appSDKOperation(ctx context.Context, w contracts.Workspace, a contracts.Attempt, operation string, params map[string]any) (any, error) {
	if o.SDK == nil {
		return nil, errors.New("APP_SDK_UNAVAILABLE")
	}
	d, err := o.Authority.Device(ctx, a.DeviceID)
	if err != nil {
		return nil, err
	}
	app := contracts.AppID(w.Apps, d.Platform, d.Kind)
	switch operation {
	case "app.sdk.connect":
		var q contracts.AppSDKConnectParams
		if err = decodeOperationParams(params, &q); err != nil {
			return nil, err
		}
		if q.App != "" {
			app = q.App
		}
		session, err := o.SDK.Connect(ctx, w.WorkspaceID, a.HoldID, a.AttemptID, appsdk.ConnectRequest{PluginID: q.PluginID, PluginVersion: q.PluginVersion, BridgeID: q.BridgeID, App: app, ExpectedSDKDeviceID: q.ExpectedSDKDeviceID})
		if err != nil {
			return nil, err
		}
		return session.Wire(), nil
	case "app.sdk.call":
		var q contracts.AppSDKCallParams
		if err = decodeOperationParams(params, &q); err != nil {
			return nil, err
		}
		if q.App != "" {
			app = q.App
		}
		result, err := o.SDK.Call(ctx, w.WorkspaceID, a.HoldID, a.AttemptID, q.InputID, app, appsdk.CallRequest{PluginID: q.PluginID, PluginVersion: q.PluginVersion, BridgeID: q.BridgeID, ExpectedSDKDeviceID: q.ExpectedSDKDeviceID, Tool: q.Tool, Params: q.Params})
		if err != nil && result.Input == nil {
			return nil, err
		}
		return result.Wire(), nil
	}
	return nil, errors.New("APP_SDK_OPERATION_INVALID")
}
