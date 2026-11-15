package providers

import (
	"context"

	"dev.vilox/engine/internal/contracts"
)

// HostCaptureSource identifies one verified simulator host process. It supplies
// source selection facts, not evidence that a network provider observed a flow.
type HostCaptureSource struct {
	DeviceID                 string `json:"deviceId"`
	PlatformIdentityRef      string `json:"platformIdentityRef"`
	BootIdentity             string `json:"bootIdentity"`
	ConnectionGeneration     string `json:"connectionGeneration"`
	InstanceUUID             string `json:"instanceUUID"`
	InstancePath             string `json:"instancePath"`
	DebugTarget              string `json:"debugTarget"`
	HostBoot                 string `json:"hostBoot"`
	PID                      int    `json:"pid"`
	UID                      int    `json:"uid"`
	ProcessStartSeconds      uint64 `json:"processStartSeconds"`
	ProcessStartMicroseconds uint64 `json:"processStartMicroseconds"`
	ExecutablePath           string `json:"executablePath"`
}

// HostCaptureSourceProvider reads the canonical device and host process without
// opening or claiming any capture source.
type HostCaptureSourceProvider interface {
	HostCaptureSource(context.Context, contracts.Device) (HostCaptureSource, error)
}
