// Package appsdk joins an authorized native scope, a managed device stream and
// a leased extension bridge. It does not expose transport addresses to authors.
package appsdk

import (
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/devicestream"
	"dev.vilox/engine/internal/extensions"
)

type ConnectRequest struct {
	PluginID            string `json:"pluginId"`
	PluginVersion       string `json:"pluginVersion"`
	BridgeID            string `json:"bridgeId"`
	App                 string `json:"app"`
	ExpectedSDKDeviceID string `json:"expectedSDKDeviceId,omitempty"`
}
type CallRequest struct {
	PluginID            string         `json:"pluginId"`
	PluginVersion       string         `json:"pluginVersion"`
	BridgeID            string         `json:"bridgeId"`
	Tool                string         `json:"tool"`
	Params              map[string]any `json:"params"`
	ExpectedSDKDeviceID string         `json:"expectedSDKDeviceId,omitempty"`
}
type Session struct {
	SessionID       string                  `json:"sessionId"`
	SDKSessionID    string                  `json:"sdkSessionId,omitempty"`
	WorkspaceID     string                  `json:"workspaceId"`
	HoldID          string                  `json:"holdId"`
	AttemptID       string                  `json:"attemptId,omitempty"`
	DeviceID        string                  `json:"deviceId"`
	NativeSessionID string                  `json:"nativeSessionId"`
	Epoch           string                  `json:"epoch"`
	OwnerKind       string                  `json:"ownerKind"`
	OwnerID         string                  `json:"ownerId"`
	ProcessOwner    *devicestream.HostOwner `json:"processOwner,omitempty"`
	StreamID        string                  `json:"streamId"`
	StreamAttempted bool                    `json:"streamAttempted"`
	ManifestHash    string                  `json:"manifestHash,omitempty"`
	ConnectRequest
	SDKDeviceID string                  `json:"sdkDeviceId,omitempty"`
	Identity    map[string]any          `json:"identity"`
	Tools       []extensions.DeviceTool `json:"tools"`
	State       string                  `json:"state"`
	CreatedAt   string                  `json:"createdAt"`
	ClosedAt    string                  `json:"closedAt,omitempty"`
}
type CallResult struct {
	// Recording pins the verified opaque identity from this exact core
	// session. These are internal facts, not author-supplied wire fields.
	CoreSessionID string                 `json:"-"`
	SDKDeviceID   string                 `json:"-"`
	Effect        string                 `json:"effect"`
	Dispatched    bool                   `json:"dispatched"`
	Settlement    string                 `json:"settlement"`
	Result        any                    `json:"result,omitempty"`
	ErrorCode     string                 `json:"errorCode,omitempty"`
	Input         *contracts.NativeInput `json:"input,omitempty"`
	SDKSessionID  string                 `json:"sdkSessionId"`
}

func (s Session) Wire() contracts.AppSDKSession {
	tools := make([]contracts.AppSDKTool, 0, len(s.Tools))
	for _, t := range s.Tools {
		tools = append(tools, contracts.AppSDKTool{ID: t.ID, Title: t.Title, Description: t.Description, Parameters: t.Parameters, Effect: t.Effect})
	}
	return contracts.AppSDKSession{SdkSessionID: s.SDKSessionID, StreamID: s.StreamID, PluginID: s.PluginID, PluginVersion: s.PluginVersion, ManifestHash: s.ManifestHash, BridgeID: s.BridgeID, App: s.App, DeviceID: s.DeviceID, HoldID: s.HoldID, NativeSessionID: s.NativeSessionID, Epoch: s.Epoch, AttemptID: s.AttemptID, State: s.State, Identity: s.Identity, Tools: tools}
}
func (r CallResult) Wire() contracts.AppSDKCallResult {
	value := contracts.AppSDKCallResult{SdkSessionID: r.SDKSessionID, Effect: r.Effect, Dispatched: r.Dispatched, Settlement: r.Settlement, Result: r.Result, ErrorCode: r.ErrorCode}
	if r.Input != nil {
		value.Input = *r.Input
	}
	return value
}
