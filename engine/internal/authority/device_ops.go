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

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/occupy"
	"github.com/vilox-io/vilox/engine/internal/providers"
	uiselect "github.com/vilox-io/vilox/engine/internal/selector"
)

type Observation struct {
	Screenshot    []byte
	Tree          []contracts.UINode
	TreeComplete  bool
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
	AppID         string
	CapturedAt    string
	ObservationID string
	RunID         string
	CasePath      string
	CaseID        string
}

type ActRequest struct {
	ExpectedApp    string
	Action         string
	Direction      string
	Selector       any
	X, Y           *float64
	Text           string
	Replace        bool
	Key            string
	To             *Point
	Sensitive      bool
	TargetIdentity any
}

// ActResult is the manual native input settlement at the Engine boundary.
// Facts are derived only from the verified executor reply or the transport's
// written-bytes evidence; none of them are inferred from error strings.
type ActResult struct {
	Selector  any                            `json:"selector,omitempty"`
	Facts     map[string]any                 `json:"facts"`
	Execution contracts.NativeExecutionReply `json:"execution"`
}

type actOutcomeError struct {
	code      string
	cause     error
	facts     map[string]any
	execution contracts.NativeExecutionReply
}

func (e actOutcomeError) Error() string {
	if e.cause != nil && e.code == "" {
		return e.cause.Error()
	}
	return e.code
}

func (e actOutcomeError) Unwrap() error { return e.cause }

func (e actOutcomeError) OutcomeData() any {
	data := make(map[string]any, len(e.facts)+1)
	for key, value := range e.facts {
		data[key] = value
	}
	if e.execution.RequestID != "" {
		data["execution"] = e.execution
	}
	return data
}

func inputFactMap(outcome, status string, partial bool, effect, code string, written bool) map[string]any {
	return map[string]any{
		"outcome": outcome,
		"status":  status,
		"partial": partial,
		"effect":  effect,
		"code":    code,
		"written": written,
	}
}

func nativeActFacts(reply contracts.NativeExecutionReply) map[string]any {
	effect := ""
	if reply.Act != nil {
		effect = reply.Act.Effect
	}
	outcome := "unknown"
	switch {
	case effect == "applied" && !reply.Partial:
		outcome = "applied"
	case effect == "not_applied" && !reply.Partial && reply.Status != "completed":
		outcome = "rejected_before_effect"
	case effect == "" && reply.Status == "rejected" && !reply.Partial:
		outcome = "rejected_before_effect"
	}
	return inputFactMap(outcome, reply.Status, reply.Partial, effect, reply.Code, true)
}

func nativeTransportActFacts(err error) map[string]any {
	written := false
	var transport *providers.TransportError
	if errors.As(err, &transport) {
		written = transport.Written
	} else {
		var protocol *providers.ProtocolError
		if errors.As(err, &protocol) {
			written = true
		}
	}
	outcome := "rejected_before_effect"
	if written {
		outcome = "unknown"
	} else if transport == nil {
		outcome = "unknown"
	}
	return inputFactMap(outcome, "", false, "", "", written)
}

func actReplyError(reply contracts.NativeExecutionReply) error {
	code := reply.Code
	if code == "" {
		code = "DEVICE_ACTION_FAILED"
	}
	return actOutcomeError{code: code, facts: nativeActFacts(reply), execution: reply}
}

func actTransportError(err error) error {
	return actOutcomeError{cause: err, facts: nativeTransportActFacts(err)}
}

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

// transportUnwritten reports whether a transport-level failure provably never
// put a byte of the input on the wire. Binding and preparation refusals never
// reach the transport at all, so they are unwritten by construction.
func transportUnwritten(err error) bool {
	var transport *providers.TransportError
	if errors.As(err, &transport) {
		return !transport.Written
	}
	return true
}

// recoveredInputError reports a recovered runner death with the one fact the
// recovery itself proves: the input never executed. The generic transport
// facts cannot say this for binding-level failures (they stay unknown out of
// caution), but recovery only fires where execution never began.
func recoveredInputError(err error) error {
	return actOutcomeError{
		cause: err,
		facts: inputFactMap("rejected_before_effect", "", false, "", "", false),
	}
}

type Point struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

func (a *Authority) ObserveDevice(ctx context.Context, id string, tree bool) (Observation, error) {
	projection := contracts.ObservePixels
	if tree {
		projection = contracts.ObserveCombined
	}
	return a.ObserveProjection(ctx, id, projection)
}

// ObserveProjection shares the device read lease and recovery policy with Studio.
func (a *Authority) ObserveProjection(ctx context.Context, id string, projection contracts.ObservationProjection) (Observation, error) {
	// A run owns both the device screen and the executor's single UI read
	// slot; reading beside it would either race the executor or return a
	// frame the run is about to replace. The run's validated evidence is the
	// honest answer instead, and it needs no hold of its own.
	if a.occupancy.WriteOwner(id).Run != "" {
		return a.runEvidence(id)
	}
	native, device, err := a.nativeObserve(ctx, id, projection)
	if err == nil {
		return liveObservation(native), nil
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
	native, _, retryErr := a.nativeObserve(ctx, id, projection)
	if retryErr != nil {
		return Observation{}, errors.Join(err, retryErr)
	}
	return liveObservation(native), nil
}

// nativeObserve performs one live device read while owning the executor's
// observation slot for the entire sequence. LiveDevice stays inside the hold
// so a recovery retry cannot use a session snapshot replaced by preparation.
func (a *Authority) nativeObserve(ctx context.Context, id string, projection contracts.ObservationProjection) (providers.RawObservation, contracts.Device, error) {
	release, err := a.occupancy.AcquireNativeRead(id, "studio")
	if err != nil {
		return providers.RawObservation{}, contracts.Device{}, err
	}
	defer release()
	device, err := a.LiveDevice(ctx, id)
	if err != nil {
		return providers.RawObservation{}, contracts.Device{}, err
	}
	options := providers.CaptureOptions{Keyboard: true, FollowForeground: device.Platform == "ios", ExternalRecovery: true}
	deadline := time.Now().Add(providers.ObserveSettleWindow)
	for {
		native, err := a.providers[device.Platform].Observe(ctx, device, projection, options)
		if err == nil {
			return native, device, nil
		}
		if err = providers.SettleObservationConflict(ctx, deadline, err); err != nil {
			return providers.RawObservation{}, device, err
		}
	}
}

func liveObservation(native providers.RawObservation) Observation {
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
		Screenshot: screenshot, Tree: native.Tree, AppID: native.AppContext,
		TreeComplete: native.TreeComplete != nil && *native.TreeComplete,
		Source:       "live", Stale: false, CapturedAt: time.Now().UTC().Format(time.RFC3339Nano),
	}
}

// runEvidence returns the latest validated execution frame for a device that a
// run currently occupies. A frame may carry only pixels or only a tree; both
// are usable evidence. Only a missing frame is DEVICE_OBSERVATION_EXECUTING.
func (a *Authority) runEvidence(deviceID string) (Observation, error) {
	frame, ok := a.runObservation(deviceID)
	if !ok || (len(frame.Screenshot) == 0 && len(frame.Tree) == 0) {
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
		Source: "run-evidence", Stale: true, CapturedAt: capturedAt,
		ObservationID: frame.ObservationID, RunID: frame.RunID, CasePath: frame.CasePath, CaseID: frame.CaseID,
	}, nil
}

func (a *Authority) ActDevice(ctx context.Context, id string, request ActRequest) (ActResult, error) {
	release, err := a.holdDevice(id, "studio")
	if err != nil {
		return ActResult{}, err
	}
	defer release()
	device, err := a.LiveDevice(ctx, id)
	if err != nil {
		return ActResult{}, err
	}
	provider := a.providers[device.Platform]
	app, err := provider.AppContext(ctx, device)
	if device.Platform == "ios" {
		if scoped, ok := provider.(interface {
			FollowForegroundAppContext(context.Context, contracts.Device) (string, error)
		}); ok {
			app, err = scoped.FollowForegroundAppContext(ctx, device)
		}
	}
	if err != nil {
		if a.runnerDeathEvidence(device, err) {
			return ActResult{}, recoveredInputError(a.recoverDeadRunner(ctx, device, err))
		}
		return ActResult{}, err
	}
	if request.ExpectedApp != "" && request.ExpectedApp != app {
		return ActResult{}, errors.New("AGENT_APP_CHANGED")
	}
	params := map[string]any{"app": app, "timeoutMs": int64(30000)}
	if device.Platform == "ios" {
		params["followForeground"] = true
	}
	if request.Action == "type" && request.Sensitive && request.TargetIdentity != nil {
		params["targetIdentity"] = request.TargetIdentity
	}
	target := map[string]any{}
	var canonicalSelector any
	if request.Selector != nil {
		selector, err := uiselect.Canonicalize(request.Selector)
		if err != nil {
			return ActResult{}, err
		}
		canonicalSelector = selector
		target["selector"] = selector
	} else if request.X != nil && request.Y != nil {
		target["point"] = []float64{*request.X, *request.Y}
	}
	action := map[string]any{}
	switch request.Action {
	case "tap":
		action["kind"] = "tap"
	case "longPress":
		action["kind"] = "longPress"
		action["durationMs"] = int64(1500)
	case "type":
		action["kind"] = "type"
		action["text"] = request.Text
		action["mode"] = "append"
		if request.Replace {
			action["mode"] = "replace"
		}
	case "key":
		action["kind"] = "key"
		action["key"] = request.Key
	case "back":
		action["kind"] = "key"
		action["key"] = "Back"
	case "home":
		action["kind"] = "key"
		action["key"] = "Home"
	case "scroll":
		if canonicalSelector == nil {
			return ActResult{}, errors.New("SCROLL_CONTAINER_REQUIRED")
		}
		switch request.Direction {
		case "up", "down", "left", "right":
			action["kind"] = "swipe"
			action["direction"] = request.Direction
		default:
			return ActResult{}, errors.New("SCROLL_DIRECTION_INVALID")
		}
	case "swipe":
		action["kind"] = "swipe"
		action["direction"] = "up"
		if request.To != nil {
			action["kind"] = "drag"
			// A drag is directed by its endpoints, not a cardinal direction, and
			// the native contract rejects direction on drags outright.
			delete(action, "direction")
			action["durationMs"] = int64(800)
			action["to"] = map[string]any{"point": []float64{request.To.X, request.To.Y}}
		}
	default:
		return ActResult{}, errors.New("DEVICE_ACTION_UNSUPPORTED")
	}
	if len(target) != 0 {
		params["target"] = target
	}
	params["action"] = action
	sequence, err := a.NextNativeSequence(device.DeviceID)
	if err != nil {
		if a.runnerDeathEvidence(device, err) {
			return ActResult{}, recoveredInputError(a.recoverDeadRunner(ctx, device, err))
		}
		return ActResult{}, err
	}
	command := contracts.NativeCommand{
		ProtocolVersion: contracts.NativeProtocolVersion,
		RequestID:       "act-" + sequence,
		SessionID:       device.SessionID,
		Sequence:        sequence,
		Operation:       "act",
		Params:          params,
		TimeoutMs:       30000,
	}
	reply, err := provider.Execute(ctx, device, command)
	if err != nil {
		if a.runnerDeathEvidence(device, err) && transportUnwritten(err) {
			return ActResult{}, recoveredInputError(a.recoverDeadRunner(ctx, device, err))
		}
		return ActResult{}, actTransportError(err)
	}
	result := ActResult{Selector: canonicalSelector, Facts: nativeActFacts(reply), Execution: reply}
	if reply.Status != "completed" || reply.Partial || reply.Code != "" || result.Facts["outcome"] != "applied" {
		return result, actReplyError(reply)
	}
	return result, nil
}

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

func (a *Authority) holdDevice(deviceID, owner string) (func(), error) {
	return a.occupancy.Acquire(deviceID, owner, occupy.Operate)
}

// holdDeviceExecute is the write hold of preparation: nothing else may write
// or operate the device while its executor is being installed, but a viewer
// already attached keeps its frames.
func (a *Authority) holdDeviceExecute(deviceID, owner string) (func(), error) {
	return a.occupancy.Acquire(deviceID, owner, occupy.Execute)
}
