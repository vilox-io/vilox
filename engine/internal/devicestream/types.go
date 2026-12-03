// Package devicestream owns the host relay for one plugin-declared device
// bridge port. Streams live only for this Engine process.
package devicestream

import (
	"context"

	"dev.vilox/engine/internal/contracts"
)

type Request struct {
	StreamID      string `json:"streamId"`
	DeviceID      string `json:"deviceId"`
	PluginID      string `json:"pluginId"`
	PluginVersion string `json:"pluginVersion"`
	BridgeID      string `json:"bridgeId"`
	AppID         string `json:"appId"`
}

// Resolver reads the installed extension contribution that declares a bridge.
type Resolver func(context.Context, string, string, string, string) (Declaration, error)
type Declaration struct {
	DevicePort int `json:"devicePort"`
}

type DeviceResolver func(context.Context, string) (contracts.Device, error)

type Plan struct {
	Kind     string            `json:"kind"` // socket or forward
	Metadata map[string]string `json:"metadata"`
}

type Record struct {
	Request
	WorkspaceID         string            `json:"workspaceId"`
	Platform            string            `json:"platform"`
	RuntimeKind         string            `json:"runtimeKind"`
	PlatformIdentityRef string            `json:"platformIdentityRef"`
	DebugTarget         string            `json:"debugTarget"`
	BootIdentity        string            `json:"bootIdentity,omitempty"`
	DevicePort          int               `json:"devicePort"`
	HostAddress         string            `json:"hostAddress"`
	Kind                string            `json:"kind"`
	State               string            `json:"state"`
	Metadata            map[string]string `json:"metadata"`
	ErrorCode           string            `json:"errorCode,omitempty"`
	CreatedAt           string            `json:"createdAt"`
	UpdatedAt           string            `json:"updatedAt"`
}

// Plan is read-only. Socket carriers hand their connection to this manager's
// loopback relay; forward carriers own the device-side mapping.
type Carrier interface {
	Plan(context.Context, contracts.Device, int, string) (Plan, error)
	Verify(context.Context, Record) error
}

type ForwardCarrier interface {
	Carrier
	Open(context.Context, Record) error
	Close(context.Context, Record) error
}

type Error struct {
	Code         string
	BeforeEffect bool
	Cause        error
}

func (e *Error) Error() string { return e.Code }
func (e *Error) Unwrap() error { return e.Cause }
func Reject(code string) error { return &Error{Code: code, BeforeEffect: true} }

func Device(r Record) contracts.Device {
	return contracts.Device{DeviceID: r.DeviceID, Platform: r.Platform, Kind: r.RuntimeKind,
		PlatformIdentityRef: r.PlatformIdentityRef, DebugTarget: r.DebugTarget,
		BootIdentity: r.BootIdentity}
}
