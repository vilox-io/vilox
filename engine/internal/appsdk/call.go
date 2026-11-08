package appsdk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/extensions"
	"dev.vilox/engine/internal/store"
)

func sdkCallPayload(s Session, q CallRequest) map[string]any {
	return map[string]any{"sessionId": s.SessionID, "pluginId": s.PluginID, "pluginVersion": s.PluginVersion, "manifestHash": s.ManifestHash, "sdkSessionId": s.SDKSessionID, "bridgeId": s.BridgeID, "tool": q.Tool, "params": q.Params}
}

func sameSDKCall(input contracts.NativeInput, hold, attempt, app string, payload map[string]any) bool {
	if input.CertaintyMode != "app_sdk" || input.Operation != "app_sdk" || input.HoldID != hold || input.AttemptID != attempt || input.AuthoredRequestHash != "" {
		return false
	}
	actual, err := json.Marshal(input.Payload)
	if err != nil {
		return false
	}
	expected, err := json.Marshal(map[string]any{"app": app, "payload": payload})
	return err == nil && bytes.Equal(actual, expected)
}

func inputCallResult(s Session, effect string, input contracts.NativeInput, value any) CallResult {
	result := CallResult{CoreSessionID: s.SessionID, SDKDeviceID: s.SDKDeviceID, Effect: effect, Settlement: "not_dispatched", SDKSessionID: s.SDKSessionID, Result: value, ErrorCode: input.ErrorCode}
	if input.InputID == "" {
		return result
	}
	result.Input = &input
	result.Dispatched = input.Settlement != "not_sent"
	switch input.Settlement {
	case "settled_ok", "settled_error", "rejected_before_effect":
		result.Settlement = "completed"
	case "not_sent":
		result.Settlement = "not_dispatched"
	default:
		result.Settlement = "unknown"
	}
	return result
}

// A repeated mutation ID queries its original durable scope, even after that
// scope has closed or the current device is fenced. It never reconnects the SDK
// or asks an installed plugin to reconstruct the old request.
func (m *Manager) priorCall(ctx context.Context, workspace, hold, attempt, inputID, app string, q CallRequest) (CallResult, bool, error) {
	empty := CallResult{Effect: "unknown", Settlement: "not_dispatched"}
	var input contracts.NativeInput
	_, err := m.db.Get(ctx, "input", inputID, &input)
	if errors.Is(err, store.ErrNotFound) {
		return empty, false, nil
	}
	if err != nil {
		return empty, true, err
	}
	conflict := func() (CallResult, bool, error) { return empty, true, errors.New("INPUT_ID_CONFLICT") }
	if _, err = m.db.GetInWorkspace(ctx, "input", inputID, workspace, &input); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return conflict()
		}
		return empty, true, err
	}
	inputPayload, ok := input.Payload.(map[string]any)
	if !ok || input.CertaintyMode != "app_sdk" || input.Operation != "app_sdk" || input.HoldID != hold || input.AttemptID != attempt || inputPayload["app"] != app {
		return conflict()
	}
	payload, ok := inputPayload["payload"].(map[string]any)
	if !ok {
		return conflict()
	}
	sessionID, ok := payload["sessionId"].(string)
	if !ok || sessionID == "" {
		return conflict()
	}
	var s Session
	if _, err = m.db.GetInWorkspace(ctx, "app_sdk_session", sessionID, workspace, &s); err != nil {
		return empty, true, err
	}
	if s.SessionID != sessionID || s.WorkspaceID != workspace || s.HoldID != hold || s.AttemptID != attempt || s.App != app {
		return conflict()
	}
	if s.DeviceID != input.DeviceID || s.Epoch != input.Epoch || s.NativeSessionID != input.SessionID || s.OwnerID != input.OwnerID {
		return conflict()
	}
	if s.PluginID != q.PluginID || s.PluginVersion != q.PluginVersion || s.BridgeID != q.BridgeID || s.ManifestHash != payload["manifestHash"] || s.SDKSessionID == "" || s.SDKSessionID != payload["sdkSessionId"] || s.SDKDeviceID == "" {
		return conflict()
	}
	if q.ExpectedSDKDeviceID != "" && q.ExpectedSDKDeviceID != s.SDKDeviceID {
		return empty, true, errors.New("APP_SDK_REGISTRATION_IDENTITY_MISMATCH")
	}
	holder, err := m.authority.Hold(ctx, hold, workspace)
	if err != nil {
		return empty, true, err
	}
	if holder.HoldID != input.HoldID || holder.DeviceID != input.DeviceID || holder.Epoch != input.Epoch || holder.OwnerID != input.OwnerID || holder.OwnerKind != s.OwnerKind {
		return conflict()
	}
	effect := ""
	for _, tool := range s.Tools {
		if tool.ID == q.Tool {
			effect = tool.Effect
			break
		}
	}
	if effect != "write" && effect != "unknown" {
		return conflict()
	}
	request := sdkCallPayload(s, q)
	if !sameSDKCall(input, hold, attempt, app, request) {
		return conflict()
	}
	input, value, err := m.authority.SDKCall(ctx, workspace, hold, attempt, inputID, app, request, nil)
	if err != nil {
		var unknown *authority.Error
		if !errors.As(err, &unknown) || unknown.Code != "APP_SDK_UNCONFIRMED" {
			return empty, true, err
		}
	}
	return inputCallResult(s, effect, input, value), true, err
}

func (m *Manager) Call(ctx context.Context, workspace, hold, attempt, inputID, app string, q CallRequest) (CallResult, error) {
	result := CallResult{Effect: "unknown", Settlement: "not_dispatched"}
	if inputID == "" || q.Tool == "" || q.Params == nil {
		return result, errors.New("APP_SDK_REQUEST_INVALID")
	}
	query := func() (CallResult, bool, error) {
		return m.priorCall(ctx, workspace, hold, attempt, inputID, app, q)
	}
	if prior, exists, err := query(); exists || err != nil {
		return prior, err
	}
	connect := ConnectRequest{PluginID: q.PluginID, PluginVersion: q.PluginVersion, BridgeID: q.BridgeID, App: app, ExpectedSDKDeviceID: q.ExpectedSDKDeviceID}
	s, err := m.Connect(ctx, workspace, hold, attempt, connect)
	if err != nil {
		// The same ID may have been admitted while Connect waited for its
		// session gate. A later scope failure cannot replace that original fact.
		if prior, exists, queryErr := query(); exists || queryErr != nil {
			return prior, queryErr
		}
		return result, err
	}
	result.SDKSessionID = s.SDKSessionID
	result.CoreSessionID, result.SDKDeviceID = s.SessionID, s.SDKDeviceID
	m.mu.Lock()
	e := m.byID[s.SessionID]
	m.mu.Unlock()
	if err = lock(ctx, e); err != nil {
		return result, err
	}
	defer unlock(e)
	if err = m.verify(ctx, e); err != nil {
		if prior, exists, queryErr := query(); exists || queryErr != nil {
			return prior, queryErr
		}
		return result, err
	}
	var tool *extensions.DeviceTool
	for i := range e.session.Tools {
		if e.session.Tools[i].ID == q.Tool {
			tool = &e.session.Tools[i]
			break
		}
	}
	if tool == nil {
		return result, errors.New("APP_SDK_TOOL_NOT_DISCOVERED")
	}
	raw, err := json.Marshal(q.Params)
	if err != nil {
		return result, err
	}
	var params map[string]any
	if err = contracts.DecodeJSON(raw, &params); err != nil {
		return result, err
	}
	if err = contracts.ValidateJSONSchema(tool.Parameters, params); err != nil {
		return result, errors.New("APP_SDK_PARAMETERS_INVALID")
	}
	result.Effect = "unknown"
	if tool.Effect == "read" || tool.Effect == "write" {
		result.Effect = tool.Effect
	}
	request := extensions.BridgeRequest{RequestID: inputID, SessionID: s.SDKSessionID, Operation: "call", Tool: q.Tool, Params: raw, ExpectedSDKDeviceID: s.SDKDeviceID}
	if result.Effect == "read" {
		reply, callErr := e.bridge.Call(ctx, request, nil)
		result.Dispatched, result.Settlement = reply.Dispatched, reply.Settlement
		if callErr != nil {
			return result, callErr
		}
		if reply.SessionID != s.SDKSessionID {
			result.Settlement = "unknown"
			return result, errors.New("APP_SDK_RESPONSE_SESSION_MISMATCH")
		}
		if reply.Error != nil {
			result.ErrorCode = reply.Error.Code
		}
		if len(reply.Result) > 0 {
			if err = contracts.DecodeJSON(reply.Result, &result.Result); err != nil {
				return result, err
			}
		}
		return result, nil
	}
	q.Params = params
	payload := sdkCallPayload(s, q)
	input, value, callErr := m.authority.SDKCall(ctx, workspace, hold, attempt, inputID, app, payload, func(callCtx context.Context, command authority.SDKCommand) (authority.SDKReply, error) {
		if err := m.verify(callCtx, e); err != nil {
			return authority.SDKReply{}, err
		}
		reply, err := e.bridge.Call(callCtx, request, nil)
		answer := authority.SDKReply{Written: reply.Dispatched}
		if err != nil {
			return answer, err
		}
		if reply.SessionID != s.SDKSessionID {
			return answer, errors.New("APP_SDK_RESPONSE_SESSION_MISMATCH")
		}
		if !reply.Dispatched {
			return answer, nil
		}
		if reply.Settlement != "completed" {
			return answer, errors.New("APP_SDK_UNCONFIRMED")
		}
		proof := authority.SDKProof{RequestID: command.RequestID, NativeSessionID: command.NativeSessionID, PluginID: s.PluginID, ManifestHash: s.ManifestHash, SDKSessionID: s.SDKSessionID, Tool: q.Tool, PayloadHash: command.PayloadHash, Status: "completed", Effect: "applied"}
		if reply.Error != nil {
			// A completed remote error proves the function returned, not that
			// no preceding mutation occurred. Preserve that possible effect.
			proof.Status, proof.Failure = "failed", reply.Error.Code
		}
		answer.Proof = proof
		if len(reply.Result) > 0 {
			if err = contracts.DecodeJSON(reply.Result, &answer.Result); err != nil {
				return answer, err
			}
		}
		return answer, nil
	})
	if input.InputID != "" && !sameSDKCall(input, hold, attempt, app, payload) {
		return CallResult{Effect: "unknown", Settlement: "not_dispatched"}, errors.New("INPUT_ID_CONFLICT")
	}
	return inputCallResult(s, result.Effect, input, value), callErr
}
