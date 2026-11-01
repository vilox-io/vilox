// Package devicehostroute owns device-to-host service routes. Carrier receipts
// describe only the exact transport mapping, never an application connection.
package devicehostroute

import (
	"context"
	"crypto/sha256"
	"encoding/hex"

	"dev.vilox/engine/internal/contracts"
)

// Binding contains only carrier facts. Proxy sessions and external services
// retain their distinct owners and project their real bindings into this port.
type Binding struct {
	RouteID, DeviceID, Platform, RuntimeKind               string
	PlatformIdentityRef, DebugTarget, BootIdentity         string
	ConnectionGeneration, Kind, HostAddress, DeviceAddress string
	Metadata                                               map[string]string
}

type Adapter interface {
	PlanHostRoute(context.Context, contracts.Device, string, int64) (map[string]string, error)
	OpenHostRoute(context.Context, Binding) (string, error)
	CloseHostRoute(context.Context, Binding) (string, error)
	ConfirmHostRouteAbsent(context.Context, Binding) (string, error)
	VerifyHostRoute(context.Context, Binding) error
}

type ReverseAdapter interface {
	Adapter
	HostRoutePorts(context.Context, contracts.Device) (map[int]bool, error)
}

type Error struct {
	Code         string
	BeforeEffect bool
	Cause        error
}

func (e *Error) Error() string { return e.Code }
func (e *Error) Unwrap() error { return e.Cause }
func Reject(code string) error { return &Error{Code: code, BeforeEffect: true} }

func Device(route Binding) contracts.Device {
	return contracts.Device{DeviceID: route.DeviceID, Platform: route.Platform, Kind: route.RuntimeKind,
		PlatformIdentityRef: route.PlatformIdentityRef, DebugTarget: route.DebugTarget,
		BootIdentity: route.BootIdentity, ConnectionGeneration: route.ConnectionGeneration}
}

func Proof(kind string, route Binding) string {
	hash := sha256.Sum256([]byte(route.RouteID + "\x00" + route.PlatformIdentityRef + "\x00" + route.DebugTarget + "\x00" + route.BootIdentity + "\x00" + route.HostAddress + "\x00" + route.DeviceAddress))
	return kind + ":" + hex.EncodeToString(hash[:])
}
