// Package toolchain exposes the same SDK selection as the device runtime.
package toolchain

import device "github.com/vilox-io/vilox-device/toolchain"

var (
	ManagedADBPath         = device.ManagedADBPath
	ManagedHDCPath         = device.ManagedHDCPath
	ValidateADB            = device.ValidateADB
	ValidateOpenHarmonyHDC = device.ValidateOpenHarmonyHDC
	ToolsRoot              = device.ToolsRoot
)
