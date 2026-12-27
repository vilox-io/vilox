package authority

import (
	"context"
	"errors"
	"sort"
	"strconv"

	"github.com/vilox-io/vilox-device"
	"github.com/vilox-io/vilox-device/providers"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/occupy"
)

var ErrDeviceNotFound = errors.New("DEVICE_NOT_FOUND")

// errDeviceNotPrepared means no live native session is bound to the device.
// It is one sentinel so the recovery path can tell "never prepared" apart
// from "prepared and the launcher died underneath it" through the prepared
// record, which the string alone cannot carry.
var errDeviceNotPrepared = errors.New("DEVICE_NOT_PREPARED")

// DeviceSummary is the device.list projection. Platform and occupancy fields
// are read live; Proxy is the fixed capture plan when discovery carries none.
type DeviceSummary struct {
	DeviceID       string                `json:"deviceId"`
	Name           string                `json:"name"`
	Platform       string                `json:"platform"`
	Kind           string                `json:"kind"`
	Connection     string                `json:"connection"`
	OSVersion      string                `json:"osVersion"`
	State          string                `json:"state"`
	OccupiedBy     string                `json:"occupiedBy,omitempty"`
	OccupiedRun    string                `json:"occupiedRun,omitempty"`
	OccupiedCase   string                `json:"occupiedCase,omitempty"`
	Ready          bool                  `json:"ready,omitempty"`
	LauncherExited bool                  `json:"launcherExited,omitempty"`
	Proxy          contracts.DeviceProxy `json:"proxy,omitempty,omitzero"`
	CA             contracts.Readiness   `json:"ca,omitempty,omitzero"`
}

// DiscoveryFailureSummary is one live inventory or endpoint failure. It never
// suppresses the devices verified beside it.
type DiscoveryFailureSummary = device.DiscoveryFailureSummary

// DeviceList is the device.list result. Devices and failures are both read in
// the same live discovery pass.
type DeviceList struct {
	Devices  []DeviceSummary           `json:"devices"`
	Failures []DiscoveryFailureSummary `json:"failures,omitempty"`
}

// Devices performs a complete live discovery. Offline devices are absent
// because nothing is retained between calls.
func (a *Authority) Devices(ctx context.Context) (DeviceList, error) {
	// device.list is the inventory surface: discovery errors are facts in its
	// result, not a reason to discard the verified devices beside them. The
	// single-device accessors still receive discoverLive's error directly.
	devices, failures, _ := a.discoverLive(ctx, "")
	out := make([]DeviceSummary, 0, len(devices))
	occupied := a.occupancy.WriteOwners()
	a.mu.Lock()
	caProbe := a.caReadiness
	a.mu.Unlock()
	for _, device := range devices {
		owner := occupied[device.DeviceID]
		proxy := device.Proxy
		if proxy.Address == "" {
			if planned, ok := a.captureProxyPlan(device); ok {
				proxy = planned
			}
		}
		if caProbe != nil {
			if device.Readiness == nil {
				device.Readiness = map[string]contracts.Readiness{}
			}
			device.Readiness["ca"] = caProbe(ctx, device)
		}
		a.mu.Lock()
		prepared, found := a.prepared[device.DeviceID]
		a.mu.Unlock()
		matches := found && prepared.matches(device)
		launcherExited := matches && prepared.launcherExit.Closed()
		out = append(out, DeviceSummary{
			DeviceID:       device.DeviceID,
			Name:           a.deviceName(device),
			Platform:       device.Platform,
			Kind:           device.Kind,
			Connection:     deviceConnection(device),
			OSVersion:      device.OSVersion,
			State:          deviceState(device, owner.Owner, launcherExited || matches && prepared.SessionID == ""),
			OccupiedBy:     owner.Owner,
			OccupiedRun:    owner.Run,
			OccupiedCase:   owner.CasePath,
			Ready:          matches && !launcherExited && prepared.SessionID != "",
			LauncherExited: launcherExited,
			Proxy:          proxy,
			CA:             device.Readiness["ca"],
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Platform != out[j].Platform {
			return out[i].Platform < out[j].Platform
		}
		return out[i].Name < out[j].Name
	})
	return DeviceList{Devices: out, Failures: failures}, nil
}

func (a *Authority) captureProxyPlan(device contracts.Device) (contracts.DeviceProxy, bool) {
	a.mu.Lock()
	plan := a.proxyPlanner
	a.mu.Unlock()
	if plan == nil {
		return contracts.DeviceProxy{}, false
	}
	return plan(device)
}

// Keep the original preparation input even after its execution session ends.
func (a *Authority) activePreparedLocked(id string) (preparedSession, bool) {
	prepared, ok := a.prepared[id]
	return prepared, ok && prepared.SessionID != "" && !prepared.launcherExit.Closed()
}

// Invalidate only the probed session. Retain its preparation for cleanup
// and never let a delayed failure clear a newer session on the same phone.
func (a *Authority) InvalidateSession(device contracts.Device) {
	a.mu.Lock()
	defer a.mu.Unlock()
	prepared, ok := a.prepared[device.DeviceID]
	if ok && prepared.PreparationID == device.PreparationID && prepared.SessionID == device.SessionID {
		prepared.SessionID = ""
		a.prepared[device.DeviceID] = prepared
	}
}

// ADB and HDC forwards belong to the particular target used by prepare.
func (prepared preparedSession) matches(device contracts.Device) bool {
	return prepared.PlatformIdentityRef == device.PlatformIdentityRef && prepared.DebugTarget == device.DebugTarget
}

// ExitedRunPreparation identifies a terminated launcher only between attempts
// of a run that still holds this device. LiveDevice keeps the old session hidden.
func (a *Authority) ExitedRunPreparation(device contracts.Device) string {
	owner := a.occupancy.WriteOwner(device.DeviceID)
	if owner.Run == "" || owner.CaseID != "" {
		return ""
	}
	a.mu.Lock()
	prepared, ok := a.prepared[device.DeviceID]
	a.mu.Unlock()
	if !ok || !prepared.matches(device) || !prepared.launcherExit.Closed() {
		return ""
	}
	return prepared.PreparationID
}

// LiveDevice resolves one device from the current discovery result and merges
// the execution connection prepared in this Engine process.
func (a *Authority) LiveDevice(ctx context.Context, id string) (contracts.Device, error) {
	// A prepared connection identifies the platform. Discover its current
	// carriers and read the latest session only after the platform call.
	a.mu.Lock()
	platform := a.prepared[id].Platform
	a.mu.Unlock()
	devices, _, err := a.discoverLive(ctx, platform)
	if err != nil {
		return contracts.Device{}, err
	}
	for _, device := range devices {
		if device.DeviceID != id {
			continue
		}
		a.mu.Lock()
		prepared, ok := a.activePreparedLocked(id)
		a.mu.Unlock()
		if ok && prepared.matches(device) {
			device.SessionID = prepared.SessionID
			device.PreparationID = prepared.PreparationID
			device.BootIdentity = prepared.BootIdentity
			device.Capabilities = prepared.Capabilities
			device.Readiness = prepared.Readiness
			device.Control = prepared.Control
			device.NativeSequence = prepared.NativeSequence
		}
		return device, nil
	}
	// A cancelled identity probe can leave a partial inventory. Absence in
	// that result does not establish that the device disconnected.
	if err := ctx.Err(); err != nil {
		return contracts.Device{}, err
	}
	return contracts.Device{}, ErrDeviceNotFound
}

// Device supplies live discovery to the device log stream.
func (a *Authority) Device(ctx context.Context, id string) (contracts.Device, error) {
	return a.LiveDevice(ctx, id)
}

func (a *Authority) RenameDevice(ctx context.Context, id, name string) (contracts.Device, error) {
	device, err := a.LiveDevice(ctx, id)
	if err != nil {
		return contracts.Device{}, err
	}
	if name == "" {
		return contracts.Device{}, errors.New("DEVICE_NAME_REQUIRED")
	}
	if a.SaveAlias != nil {
		if err = a.SaveAlias(ctx, id, name); err != nil {
			return contracts.Device{}, err
		}
	}
	a.mu.Lock()
	a.aliases[id] = name
	a.mu.Unlock()
	device.Alias = name
	return device, nil
}

// AcquireDevice takes the executing write hold of a run or recording. It is
// exclusive with native UI reads and manual actions. Live media is independent.
func (a *Authority) AcquireDevice(deviceID, owner string) (func(), error) {
	return a.occupancy.Acquire(deviceID, owner, occupy.Execute)
}

// A nil release with no error means the current local holder will perform
// finish before returning its lease.
func (a *Authority) AcquireDeviceCleanup(deviceID, owner string, finish func()) (func(), error) {
	return a.occupancy.AcquireCleanup(deviceID, owner, finish)
}

// DescribeDeviceRun annotates the currently held run acquisition with the
// case now in flight. Empty case means the run owns the device between cells.
func (a *Authority) DescribeDeviceRun(deviceID, owner, casePath, caseID string) {
	a.occupancy.DescribeWrite(deviceID, owner, owner, casePath, caseID)
}

func (a *Authority) OccupiedBy(deviceID string) string {
	return a.occupancy.Owner(deviceID)
}

// AnySessionHeld is the update loop's idle fact: a device session of any
// shape — a run, a preparation, a manual gesture, a watching screen — means
// a handover defers. Device state lives in this process and cannot migrate,
// so restarting into a held device would cut it off mid-flight.
func (a *Authority) AnySessionHeld() bool {
	return a.occupancy.Held()
}

// ReplacePreparedSession relinks a recovered execution session into the
// prepared device state. Recovery replaces only the native execution session:
// the hardware carrier, preparation identity, boot identity and debug target
// must still match the prepared device. The native sequence counter resets
// with the new session because runners only require increasing sequences
// within one session.
func (a *Authority) ReplacePreparedSession(device contracts.Device, hello contracts.NativeHello) (contracts.Device, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	prepared, ok := a.activePreparedLocked(device.DeviceID)
	if !ok {
		return contracts.Device{}, errDeviceNotPrepared
	}
	if prepared.PreparationID != device.PreparationID || prepared.PlatformIdentityRef != device.PlatformIdentityRef ||
		prepared.Platform != hello.Platform || hello.Session.SessionID == "" || hello.Session.State != "idle" {
		return contracts.Device{}, errors.New("NATIVE_SESSION_RECOVERY_INVALID")
	}
	prepared.SessionID = hello.Session.SessionID
	prepared.Capabilities = providers.RuntimeCapabilities(hello.Platform, hello.Capabilities)
	prepared.NativeSequence = 0
	a.prepared[device.DeviceID] = prepared
	return prepared.Device, nil
}

// NextNativeSequence allocates the next dispatch sequence for the prepared
// native session. The executor rejects sequences that do not increase within
// a session, so the counter belongs to the device connection rather than to
// one attempt.
func (a *Authority) NextNativeSequence(deviceID string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	device, ok := a.activePreparedLocked(deviceID)
	if !ok {
		return "", errDeviceNotPrepared
	}
	device.NativeSequence++
	a.prepared[deviceID] = device
	return strconv.FormatInt(device.NativeSequence, 10), nil
}

func (a *Authority) discoverLive(ctx context.Context, onlyPlatform string) ([]contracts.Device, []DiscoveryFailureSummary, error) {
	// The merge reads the prepared debug target so a physical device's active
	// carrier stays first; the prepared map never leaves this process.
	return device.Discover(ctx, a.providers, onlyPlatform, a.pinnedDebugTarget)
}

func (a *Authority) pinnedDebugTarget(deviceID string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.prepared[deviceID].DebugTarget
}

func (a *Authority) deviceName(device contracts.Device) string {
	a.mu.Lock()
	alias := a.aliases[device.DeviceID]
	a.mu.Unlock()
	if alias != "" {
		return alias
	}
	if device.Alias != "" {
		return device.Alias
	}
	if device.Model != "" {
		return device.Model
	}
	return device.DebugTarget
}

func deviceConnection(d contracts.Device) string {
	return device.Connection(d)
}

func deviceState(device contracts.Device, owner string, needsPrepare bool) string {
	if owner != "" {
		return "running"
	}
	if needsPrepare || device.Readiness["debug"].Status == "needs_setup" {
		return "needsPrepare"
	}
	return "idle"
}
