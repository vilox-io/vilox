package appsdk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/extensions"
)

// Reconcile reads the original bridge's durable receipt, including after its
// native scope has closed. It does not reconnect the App or invoke its tool.
func (m *Manager) Reconcile(ctx context.Context, workspace, principalID, inputID string) (contracts.AppSDKReconciliation, error) {
	return m.authority.ReconcileSDK(ctx, workspace, principalID, inputID, func(ctx context.Context, command authority.SDKCommand) (authority.SDKReply, error) {
		return m.lookupOriginalReceipt(ctx, workspace, command)
	})
}

func (m *Manager) lookupOriginalReceipt(ctx context.Context, workspace string, command authority.SDKCommand) (answer authority.SDKReply, err error) {
	invalid := errors.New("APP_SDK_RECONCILIATION_IDENTITY_MISMATCH")
	sessionID, ok := command.Payload["sessionId"].(string)
	if !ok || sessionID == "" || command.RequestID == "" || command.DeviceID == "" || command.NativeSessionID == "" || command.App == "" {
		return answer, invalid
	}
	var s Session
	if _, err = m.db.GetInWorkspace(ctx, "app_sdk_session", sessionID, workspace, &s); err != nil {
		return answer, err
	}
	if s.SessionID != sessionID || s.WorkspaceID != workspace || s.DeviceID != command.DeviceID || s.NativeSessionID != command.NativeSessionID || s.App != command.App || s.SDKSessionID == "" || s.SDKDeviceID == "" || s.ManifestHash == "" || s.PluginID == "" || s.PluginVersion == "" || s.BridgeID == "" {
		return answer, invalid
	}
	var input contracts.NativeInput
	if _, err = m.db.GetInWorkspace(ctx, "input", command.RequestID, workspace, &input); err != nil {
		return answer, err
	}
	if input.InputID != command.RequestID || input.CertaintyMode != "app_sdk" || input.Operation != "app_sdk" || input.AuthoredRequestHash != "" || input.DeviceID != s.DeviceID || input.SessionID != s.NativeSessionID || input.HoldID != s.HoldID || input.AttemptID != s.AttemptID || input.Epoch != s.Epoch || input.OwnerID != s.OwnerID || input.PayloadHash != command.PayloadHash {
		return answer, invalid
	}
	toolID, ok := command.Payload["tool"].(string)
	if !ok || toolID == "" {
		return answer, invalid
	}
	params, ok := command.Payload["params"].(map[string]any)
	if !ok || params == nil {
		return answer, invalid
	}
	payload := sdkCallPayload(s, CallRequest{Tool: toolID, Params: params})
	rawPayload, err := json.Marshal(command.Payload)
	if err != nil {
		return answer, err
	}
	expectedPayload, err := json.Marshal(payload)
	if err != nil {
		return answer, err
	}
	identity, err := json.Marshal(map[string]any{"operation": "app_sdk", "app": command.App, "payload": payload})
	if err != nil {
		return answer, err
	}
	if !bytes.Equal(rawPayload, expectedPayload) || digest.Hash(identity) != command.PayloadHash || !sameSDKCall(input, s.HoldID, s.AttemptID, s.App, payload) || s.ExpectedSDKDeviceID != "" && s.ExpectedSDKDeviceID != s.SDKDeviceID {
		return answer, invalid
	}
	var tool *extensions.DeviceTool
	for i := range s.Tools {
		if s.Tools[i].ID == toolID {
			tool = &s.Tools[i]
			break
		}
	}
	if tool == nil || tool.Effect != "write" && tool.Effect != "unknown" || tool.Parameters == nil || contracts.ValidateJSONSchema(tool.Parameters, params) != nil {
		return answer, invalid
	}
	rawParams, err := json.Marshal(params)
	if err != nil {
		return answer, err
	}
	// The fresh package lease reads only the saved journal. The former bridge
	// and device stream remain owned by their original session lifecycle.
	bridge, err := m.plugins.OpenBridge(ctx, s.PluginID, s.PluginVersion, s.BridgeID)
	if err != nil {
		return answer, err
	}
	defer func() { err = errors.Join(err, bridge.Close()) }()
	manifest, err := os.ReadFile(filepath.Join(bridge.Plugin.Directory, "vilox-plugin.json"))
	if err != nil {
		return answer, err
	}
	if digest.Hash(manifest) != s.ManifestHash {
		return answer, errors.New("APP_SDK_MANIFEST_MISMATCH")
	}
	reply, err := bridge.Call(ctx, extensions.BridgeRequest{RequestID: command.RequestID, Operation: "lookup", SessionID: s.SDKSessionID, Tool: toolID, Params: rawParams, ExpectedSDKDeviceID: s.SDKDeviceID}, nil)
	answer.Written = true
	if err != nil {
		return answer, err
	}
	if reply.Settlement == "unknown" {
		if reply.Error != nil {
			return answer, errors.New(reply.Error.Code)
		}
		return answer, nil
	}
	if reply.SessionID != s.SDKSessionID || reply.Identity["deviceId"] != s.SDKDeviceID || reply.Identity["manifestHash"] != s.ManifestHash {
		return answer, errors.New("APP_SDK_RESPONSE_IDENTITY_MISMATCH")
	}
	proof := authority.SDKProof{RequestID: command.RequestID, NativeSessionID: command.NativeSessionID, PluginID: s.PluginID, ManifestHash: s.ManifestHash, SDKSessionID: s.SDKSessionID, Tool: toolID, PayloadHash: command.PayloadHash}
	switch {
	case reply.Settlement == "completed" && reply.Dispatched:
		proof.Status, proof.Effect = "completed", "applied"
		if reply.Error != nil {
			// A returned remote error can follow a mutation. Keep its applied
			// effect, matching the original SDK call's terminal proof semantics.
			proof.Status, proof.Failure = "failed", reply.Error.Code
		}
	case reply.Settlement == "not_dispatched" && !reply.Dispatched && reply.Error != nil && reply.Error.Code != "":
		// The saved receipt proves the admitted host bridge sent no App
		// bytes. Receipt absence never establishes this rejection.
		proof.Status, proof.Effect, proof.Failure = "rejected", "not_applied", reply.Error.Code
	default:
		return answer, errors.New("APP_SDK_UNCONFIRMED")
	}
	answer.Proof = proof
	if len(reply.Result) > 0 {
		if err = contracts.DecodeJSON(reply.Result, &answer.Result); err != nil {
			return answer, err
		}
	}
	return answer, nil
}
