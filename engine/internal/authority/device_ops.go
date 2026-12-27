package authority

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/jpeg"
	"image/png"
	"log/slog"
	"time"

	mobile "github.com/vilox-io/vilox-device"
	"github.com/vilox-io/vilox-device/providers"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/occupy"
)

type Observation struct {
	Platform      string
	Screenshot    []byte
	Tree          []contracts.UINode
	TreeComplete  *bool
	Viewport      map[string]any
	AppID         string
	Source        string
	Stale         bool
	CapturedAt    string
	ObservationID string
	RunID         string
	CasePath      string
	CaseID        string
}

// RunObservation is the execution owner's latest validated frame available
// for honest read-only inspection while the device UI slot is busy.
type RunObservation struct {
	Screenshot    []byte
	Tree          []contracts.UINode
	TreeComplete  *bool
	Viewport      map[string]any
	AppID         string
	CapturedAt    string
	ObservationID string
	RunID         string
	CasePath      string
	CaseID        string
}

type ActRequest = mobile.ActRequest
type Point = mobile.Point
type ActResult = mobile.ActResult
type actOutcomeError = mobile.ActOutcomeError

// launcherDead reports whether the retained preparation's host launcher has
// exited. It reads the raw prepared record rather than the session merge:
// the exit is exactly what hides the session there.
func (a *Authority) launcherDead(deviceID string) bool {
	a.mu.Lock()
	prepared, ok := a.prepared[deviceID]
	a.mu.Unlock()
	return ok && prepared.launcherExit.Closed()
}

// runnerDeathEvidence decides whether one failed device operation proves the
// runner dead. Two facts qualify. The transport itself can prove death: a
// refused dial or a broken established session. Or the failure is a dead
// binding — the agent vanished from the registry, or the session hid itself
// — while the retained launcher exit confirms the process died underneath.
// A binding failure on a device nobody prepared, or any failure beside a
// live launcher, is not death evidence.
func (a *Authority) runnerDeathEvidence(device contracts.Device, err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if !providers.SupportsRunnerRecovery(device) {
		return false
	}
	if providers.RunnerDeathTransport(err) {
		return true
	}
	if errors.Is(err, errDeviceNotPrepared) || errors.Is(err, providers.ErrNativeBindingUnavailable) {
		return a.launcherDead(device.DeviceID)
	}
	return false
}

// recoverDeadRunner rebuilds the runner under the write lease the caller
// already holds. The operation that met the dead runner is never replayed:
// a rebuild success answers with the input-skipped sentinel so the caller can
// report that nothing executed, while a rebuild failure joins its cause onto
// the original error and leaves the operation as failed as it was. This is
// one deterministic lifecycle action, not a retry of the input.
func (a *Authority) recoverDeadRunner(ctx context.Context, device contracts.Device, err error) error {
	slog.WarnContext(ctx, "runner_death_detected", "deviceId", device.DeviceID, "preparationId", device.PreparationID, "stage", "operation", "causes", providers.FailureCauses(err))
	slog.InfoContext(ctx, "reprepare_started", "deviceId", device.DeviceID, "stage", "operation")
	rebuilt, repErr := a.ReprepareHeld(ctx, device)
	if repErr != nil {
		slog.WarnContext(ctx, "reprepare_failed", "deviceId", device.DeviceID, "stage", "operation", "causes", providers.FailureCauses(repErr))
		return fmt.Errorf("DEVICE_RUNNER_RECOVERY_FAILED: rebuild failed, runner remains dead: %w", errors.Join(err, repErr))
	}
	slog.InfoContext(ctx, "reprepare_succeeded", "deviceId", device.DeviceID, "preparationId", rebuilt.PreparationID, "stage", "operation")
	return fmt.Errorf("%w: runner rebuilt, input not executed (cause %v)", providers.ErrRunnerRecoveredInputSkipped, err)
}

func (a *Authority) ObserveDevice(ctx context.Context, id string, tree bool) (Observation, error) {
	projection := contracts.ObservePixels
	if tree {
		projection = contracts.ObserveCombined
	}
	return a.ObserveProjection(ctx, id, projection, nil)
}

// A live frame handler may answer a system dialog. Hold Operate from the
// first lookup through the answer. Run evidence is always read-only.
type LiveFrameAction func(contracts.Device, providers.Provider, providers.RawObservation)

func (a *Authority) ObserveProjection(ctx context.Context, id string, projection contracts.ObservationProjection, action LiveFrameAction) (Observation, error) {
	// A run owns both the device screen and the executor's single UI read
	// slot; reading beside it would either race the executor or return a
	// frame the run is about to replace. The run's validated evidence is the
	// honest answer instead, and it needs no hold of its own.
	if a.occupancy.WriteOwner(id).Run != "" {
		return a.runEvidence(id)
	}
	native, device, err := a.nativeObserve(ctx, id, projection, action)
	if err == nil {
		return liveObservation(native, device.Platform), nil
	}
	// A run may have acquired between the first ownership check and the read
	// acquisition inside nativeObserve. Its evidence is still the right answer;
	// any other holder is DEVICE_BUSY.
	if errors.Is(err, occupy.ErrBusy) && a.occupancy.WriteOwner(id).Run != "" {
		return a.runEvidence(id)
	}
	// Death evidence is the same as the input paths: the transport fingerprint
	// covers a refused listener, and the binding-level refusal counts once the
	// launcher exit confirms the runner died underneath. Reads share the input
	// criterion exactly; a second, narrower test here would leave observe-first
	// deaths unrecovered while the next act rebuilds the same runner.
	if !a.runnerDeathEvidence(device, err) {
		return Observation{}, err
	}
	// The first read has already proven the runner dead and released the
	// executor observation slot. Recovery is owned here because the registry
	// cannot take this device's Execute hold while Authority still holds that
	// slot. The second read repeats the same acquisition path for the rebuilt
	// session rather than weakening the read/write rule.
	slog.WarnContext(ctx, "runner_death_detected", "deviceId", device.DeviceID, "preparationId", device.PreparationID, "stage", "observe", "causes", providers.FailureCauses(err))
	slog.InfoContext(ctx, "reprepare_started", "deviceId", device.DeviceID, "stage", "observe")
	if _, reprepareErr := a.ReprepareDevice(ctx, id); reprepareErr != nil {
		slog.WarnContext(ctx, "reprepare_failed", "deviceId", device.DeviceID, "stage", "observe", "causes", providers.FailureCauses(reprepareErr))
		return Observation{}, errors.Join(err, reprepareErr)
	}
	slog.InfoContext(ctx, "reprepare_succeeded", "deviceId", device.DeviceID, "stage", "observe")
	native, device, retryErr := a.nativeObserve(ctx, id, projection, action)
	if retryErr != nil {
		return Observation{}, errors.Join(err, retryErr)
	}
	return liveObservation(native, device.Platform), nil
}

// nativeObserve performs one live device read while owning the executor's
// observation slot for the entire sequence. LiveDevice stays inside the hold
// so a recovery retry cannot use a session snapshot replaced by preparation.
func (a *Authority) nativeObserve(ctx context.Context, id string, projection contracts.ObservationProjection, action LiveFrameAction) (providers.RawObservation, contracts.Device, error) {
	var release func()
	var err error
	if action != nil {
		release, err = a.AcquireOperation(id, "agent")
	} else {
		release, err = a.occupancy.AcquireNativeRead(id)
	}
	if err != nil {
		return providers.RawObservation{}, contracts.Device{}, err
	}
	defer release()
	device, err := a.LiveDevice(ctx, id)
	if err != nil {
		return providers.RawObservation{}, contracts.Device{}, err
	}
	options := providers.CaptureOptions{Keyboard: true, FollowForeground: device.Platform == "ios", ExternalRecovery: true}
	provider := a.providers[device.Platform]
	native, err := providers.ObserveStable(ctx, provider, device, projection, options)
	if err == nil && action != nil && ctx.Err() == nil {
		action(device, provider, native)
	}
	return native, device, err
}

func liveObservation(native providers.RawObservation, platform string) Observation {
	screenshot := native.Screenshot
	if len(screenshot) != 0 {
		if image, decodeErr := png.Decode(bytes.NewReader(screenshot)); decodeErr == nil {
			var encoded bytes.Buffer
			if encodeErr := jpeg.Encode(&encoded, image, &jpeg.Options{Quality: 82}); encodeErr == nil {
				screenshot = encoded.Bytes()
			}
		}
	}
	return Observation{
		Platform: platform, Screenshot: screenshot, Tree: native.Tree, AppID: native.AppContext,
		TreeComplete: native.TreeComplete, Viewport: native.Viewport,
		Source: "live", Stale: false, CapturedAt: time.Now().UTC().Format(time.RFC3339Nano),
	}
}

// runEvidence returns the latest validated execution frame for a device that a
// run currently occupies. A frame may carry only pixels or only a tree; both
// are usable evidence. Only a missing frame is DEVICE_OBSERVATION_EXECUTING.
func (a *Authority) runEvidence(deviceID string) (Observation, error) {
	frame, ok := a.runObservation(deviceID)
	if !ok || (len(frame.Screenshot) == 0 && frame.Tree == nil) {
		return Observation{}, errors.New("DEVICE_OBSERVATION_EXECUTING: device is executing a run and no observation evidence is available yet")
	}
	capturedAt := frame.CapturedAt
	if capturedAt == "" {
		capturedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	screenshot := frame.Screenshot
	if len(screenshot) != 0 {
		if image, decodeErr := png.Decode(bytes.NewReader(screenshot)); decodeErr == nil {
			var encoded bytes.Buffer
			if encodeErr := jpeg.Encode(&encoded, image, &jpeg.Options{Quality: 82}); encodeErr == nil {
				screenshot = encoded.Bytes()
			}
		}
	}
	return Observation{
		Screenshot: screenshot, Tree: frame.Tree, AppID: frame.AppID,
		TreeComplete: frame.TreeComplete, Viewport: frame.Viewport,
		Source: "run-evidence", Stale: true, CapturedAt: capturedAt,
		ObservationID: frame.ObservationID, RunID: frame.RunID, CasePath: frame.CasePath, CaseID: frame.CaseID,
	}, nil
}

func (a *Authority) ActDevice(ctx context.Context, id string, request ActRequest) (ActResult, error) {
	release, err := a.AcquireOperation(id, "studio")
	if err != nil {
		return ActResult{}, err
	}
	defer release()
	device, err := a.LiveDevice(ctx, id)
	if err != nil {
		return ActResult{}, err
	}
	provider := a.providers[device.Platform]
	return mobile.ExecuteAction(ctx, provider, device, request,
		func() (string, error) { return a.NextNativeSequence(device.DeviceID) },
		func(err error) bool { return a.runnerDeathEvidence(device, err) },
		func(err error) error { return a.recoverDeadRunner(ctx, device, err) })
}

func (a *Authority) DiscoverWirelessDevices(ctx context.Context, platform string) (providers.WirelessDiscovery, error) {
	provider := a.providers[platform]
	if provider == nil {
		return providers.WirelessDiscovery{}, errors.New("PLATFORM_UNSUPPORTED")
	}
	debugger, ok := provider.(providers.WirelessDebugger)
	if !ok {
		return providers.WirelessDiscovery{}, errors.New("WIRELESS_PLATFORM_UNSUPPORTED")
	}
	discovery, err := debugger.DiscoverWireless(ctx)
	if err != nil {
		return providers.WirelessDiscovery{}, err
	}
	if discovery.Candidates == nil {
		discovery.Candidates = []contracts.WirelessCandidate{}
	}
	return discovery, nil
}

func (a *Authority) ConnectDevice(ctx context.Context, platform, address, pairingAddress, pairingCode string) (contracts.Device, error) {
	if a.providers[platform] == nil {
		return contracts.Device{}, errors.New("PLATFORM_UNSUPPORTED")
	}
	if address == "" && platform != "ios" {
		return contracts.Device{}, errors.New("DEVICE_ADDRESS_REQUIRED")
	}
	debugger, ok := a.providers[platform].(providers.WirelessDebugger)
	if !ok {
		return contracts.Device{}, errors.New("WIRELESS_PLATFORM_UNSUPPORTED")
	}
	if pairingCode != "" {
		if platform != "android" {
			return contracts.Device{}, errors.New("WIRELESS_PAIRING_UNSUPPORTED")
		}
		if pairingAddress == "" {
			return contracts.Device{}, errors.New("DEVICE_PAIRING_ADDRESS_REQUIRED")
		}
	}
	if pairingAddress != "" && platform != "android" {
		return contracts.Device{}, errors.New("WIRELESS_PAIRING_UNSUPPORTED")
	}
	if platform == "android" && !providers.WirelessNetworkAddress(address) {
		return contracts.Device{}, errors.New("EXPLICIT_DEVICE_NETWORK_ADDRESS_REQUIRED")
	}
	target := address
	switch platform {
	case "android":
		if pairingCode != "" {
			pairer, ok := a.providers[platform].(providers.WirelessPairer)
			if !ok {
				return contracts.Device{}, errors.New("WIRELESS_PAIRING_UNSUPPORTED")
			}
			if _, err := pairer.PairWireless(ctx, pairingAddress, pairingCode); err != nil {
				return contracts.Device{}, err
			}
		}
	case "harmony":
		if !providers.WirelessNetworkAddress(address) {
			return contracts.Device{}, errors.New("EXPLICIT_REMOTE_NETWORK_ENDPOINT_REQUIRED")
		}
	case "ios":
		if target == "" {
			discovery, err := debugger.DiscoverWireless(ctx)
			if err != nil {
				return contracts.Device{}, err
			}
			candidates := []contracts.WirelessCandidate{}
			for _, candidate := range discovery.Candidates {
				if candidate.Kind == "device" && candidate.Transport == "network" && candidate.PairingState == "paired" && candidate.ConnectionState == "connected" {
					candidates = append(candidates, candidate)
				}
			}
			switch len(candidates) {
			case 0:
				return contracts.Device{}, errors.New("IOS_WIRELESS_NOT_CONNECTED")
			case 1:
				target = candidates[0].Target
			default:
				return contracts.Device{}, errors.New("IOS_EXPLICIT_COREDEVICE_TARGET_REQUIRED")
			}
		}
	default:
		return contracts.Device{}, errors.New("PLATFORM_UNSUPPORTED")
	}
	connection, err := debugger.ConnectWirelessDebug(ctx, target)
	if err != nil {
		return contracts.Device{}, err
	}
	matchTarget := target
	if platform == "ios" {
		matchTarget = ""
	}
	device, ok := wirelessNetworkDevice(connection, matchTarget)
	if !ok {
		return contracts.Device{}, ErrDeviceNotFound
	}
	return device, nil
}

func (a *Authority) AcquireOperation(deviceID, owner string) (func(), error) {
	return a.occupancy.Acquire(deviceID, owner, occupy.Operate)
}

// holdDeviceExecute is the write hold of preparation: nothing else may write
// or operate the device while its executor is being installed, but a viewer
// already attached keeps its frames.
func (a *Authority) holdDeviceExecute(deviceID, owner string) (func(), error) {
	return a.occupancy.Acquire(deviceID, owner, occupy.Execute)
}

var transportUnwritten = mobile.TransportUnwritten

func wirelessNetworkDevice(connection providers.WirelessDebugConnection, target string) (contracts.Device, bool) {
	for _, device := range connection.Discovery.Devices {
		if device.PlatformIdentityRef != connection.Identity || device.Kind == "simulator" {
			continue
		}
		if device.DeviceID == "" {
			device.DeviceID = stableDeviceID(device.Platform, device.PlatformIdentityRef)
		}
		for _, carrier := range device.Presence.Carriers {
			if target != "" && carrier.DebugTarget != target {
				continue
			}
			if carrier.State == "available" && (carrier.Kind == "network" || carrier.Kind == "wifi") {
				return device, true
			}
		}
	}
	return contracts.Device{}, false
}
