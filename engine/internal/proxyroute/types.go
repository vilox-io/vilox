// Package proxyroute owns only the phone-to-proxy route of a NetworkSession.
// Native control forwards and device input authority remain separate resources.
package proxyroute

import (
	"context"
	"dev.vilox/engine/internal/contracts"
)

type Route = contracts.ProxyRoute
type Request = contracts.ProxyRouteRequest

// PlanProxyRoute is read-only. OpenProxyRoute dispatches one planned
// operation; neither an uncertain dispatch nor engine recovery may replay it.
type Adapter interface {
	PlanProxyRoute(context.Context, contracts.Device, string, int64) (map[string]string, error)
	OpenProxyRoute(context.Context, Route) (string, error)
	CloseProxyRoute(context.Context, Route) (string, error)
	// ConfirmProxyRouteAbsent never changes the carrier. A later Studio may
	// settle a prior route only from absence on its original pinned identity.
	ConfirmProxyRouteAbsent(context.Context, Route) (string, error)
	VerifyProxyRoute(context.Context, Route) error
}

// ReverseAdapter also inventories the device's TCP namespace. Host listeners
// alone cannot establish that the same port is available on the phone.
type ReverseAdapter interface {
	Adapter
	ProxyPorts(context.Context, contracts.Device) (map[int]bool, error)
}

// Claim atomically links the network owner, route plan and closure before I/O.
// Netplane supplies this hook while retaining its listener/session ownership.
type Claim func(context.Context, contracts.NetworkSession, Route, contracts.ResourceClosure) error
type VerifyListener func(context.Context, string, string, string, string) error

type Error struct {
	Code         string
	BeforeEffect bool
	Cause        error
}

func (e *Error) Error() string { return e.Code }
func (e *Error) Unwrap() error { return e.Cause }
func Reject(code string) error { return &Error{Code: code, BeforeEffect: true} }

func Device(route Route) contracts.Device {
	return contracts.Device{DeviceID: route.DeviceID, Platform: route.Platform, Kind: route.RuntimeKind, PlatformIdentityRef: route.PlatformIdentityRef,
		DebugTarget: route.DebugTarget, BootIdentity: route.BootIdentity, ConnectionGeneration: route.ConnectionGeneration}
}
