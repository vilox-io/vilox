package authority

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/errs"
	"github.com/vilox-io/vilox/engine/internal/occupy"
	"github.com/vilox-io/vilox/engine/internal/providers"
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
type DiscoveryFailureSummary struct {
	Platform    string `json:"platform"`
	DebugTarget string `json:"debugTarget,omitempty"`
	Source      string `json:"source"`
	Code        string `json:"code"`
	Message     string `json:"message"`
}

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

// Device is the compatibility accessor used by capture and the execution
// adapter. It has the same live-discovery semantics as LiveDevice.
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
// what observation is allowed beside and manual operation is not.
func (a *Authority) AcquireDevice(deviceID, owner string) (func(), error) {
	return a.occupancy.Acquire(deviceID, owner, occupy.Execute)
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
	platforms := make([]string, 0, len(a.providers))
	for platform := range a.providers {
		if onlyPlatform == "" || platform == onlyPlatform {
			platforms = append(platforms, platform)
		}
	}
	sort.Strings(platforms)
	type discoveryResult struct {
		report providers.Discovery
		err    error
	}
	results := make([]discoveryResult, len(platforms))
	var group sync.WaitGroup
	for i, platform := range platforms {
		group.Go(func() {
			results[i].report, results[i].err = a.providers[platform].Discover(ctx)
		})
	}
	group.Wait()

	var result []contracts.Device
	var failures []DiscoveryFailureSummary
	var resultErr error
	physical := make(map[string]int)
	for i, platform := range platforms {
		report, err := results[i].report, results[i].err
		if err != nil {
			if len(report.Failures) == 0 {
				failures = append(failures, discoveryErrorFailure(platform, err))
			}
			resultErr = errors.Join(resultErr, err)
		}
		for _, failure := range report.Failures {
			failures = append(failures, discoveryFailureSummary(platform, failure))
		}
		for _, device := range report.Devices {
			if device.PlatformIdentityRef == "" {
				continue
			}
			if device.DeviceID == "" {
				device.DeviceID = stableDeviceID(device.Platform, device.PlatformIdentityRef)
			}
			device.Presence.Status = "present"
			device.Presence.CheckedAt = time.Now().UTC().Format(time.RFC3339Nano)
			if device.Kind == "physical" {
				if index, found := physical[device.DeviceID]; found {
					a.mu.Lock()
					pinned := a.prepared[device.DeviceID].DebugTarget
					a.mu.Unlock()
					result[index] = mergePhysicalCarriers(result[index], device, pinned)
					continue
				}
				physical[device.DeviceID] = len(result)
			}
			result = append(result, device)
		}
	}
	if len(result) == 0 {
		return nil, failures, resultErr
	}
	return result, failures, nil
}

// Put the active carrier first for both the device list and run snapshots.
// Keep a live preparation on its target. For a new session prefer the
// connected wireless target so plugging in a charging cable is harmless.
func mergePhysicalCarriers(current, other contracts.Device, pinned string) contracts.Device {
	if other.DebugTarget == pinned || (current.DebugTarget != pinned && deviceConnection(other) == "network" && deviceConnection(current) != "network") {
		current, other = other, current
	}
	current.Presence.Carriers = append(current.Presence.Carriers, other.Presence.Carriers...)
	return current
}

func discoveryFailureSummary(platform string, failure providers.DiscoveryFailure) DiscoveryFailureSummary {
	message := failure.Message
	if message == "" {
		message = failure.Code
	}
	return DiscoveryFailureSummary{Platform: platform, DebugTarget: failure.DebugTarget, Source: failure.Source, Code: failure.Code, Message: message}
}

func discoveryErrorFailure(platform string, err error) DiscoveryFailureSummary {
	code := errs.CodeOf(err)
	if code == "" {
		code = "PLATFORM_DISCOVERY_UNAVAILABLE"
	}
	source := map[string]string{"android": "adb", "harmony": "hdc", "ios": "coredevice"}[platform]
	return DiscoveryFailureSummary{Platform: platform, Source: source, Code: code, Message: discoveryErrorMessage(err)}
}

// discoveryErrorMessage keeps the platform tool's own diagnostic for an
// inventory-wide failure, where no provider DiscoveryFailure exists. The
// code alone cannot distinguish a missing daemon from a refused connection.
func discoveryErrorMessage(err error) string {
	var failure *providers.CommandError
	if !errors.As(err, &failure) {
		return err.Error()
	}
	detail := strings.TrimSpace(string(failure.Stderr))
	if detail == "" {
		detail = strings.TrimSpace(string(failure.Stdout))
	}
	if detail == "" {
		return err.Error()
	}
	detail = strings.Join(strings.Fields(detail), " ")
	if runes := []rune(detail); len(runes) > 512 {
		detail = string(runes[:512]) + "…"
	}
	return detail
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

func deviceConnection(device contracts.Device) string {
	for _, carrier := range device.Presence.Carriers {
		if carrier.State != "available" {
			continue
		}
		switch carrier.Kind {
		case "usb":
			return "usb"
		case "network", "wifi":
			return "network"
		case "local":
			return "local"
		}
	}
	if strings.Contains(device.DebugTarget, ":") {
		return "network"
	}
	if device.Kind == "simulator" {
		return "local"
	}
	return "usb"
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
