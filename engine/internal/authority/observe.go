package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"time"
)

func (a *Authority) Observe(ctx context.Context, workspace, hold string) (contracts.Observation, error) {
	h, e := a.Hold(ctx, hold, workspace)
	if e != nil {
		return contracts.Observation{}, e
	}
	lock := a.lane(h.DeviceID)
	lock.Lock()
	d, e := a.Device(ctx, h.DeviceID)
	if e != nil {
		lock.Unlock()
		return contracts.Observation{}, e
	}
	if d.HoldID != hold || h.State == "released" {
		lock.Unlock()
		return contracts.Observation{}, errors.New("HOLD_NOT_ACTIVE")
	}
	before, e := a.Inputs(ctx, h.OwnerID)
	lock.Unlock()
	if e != nil {
		return contracts.Observation{}, e
	}
	p := a.providers[d.Platform]
	if p == nil {
		return contracts.Observation{}, errors.New("PROVIDER_UNAVAILABLE")
	}
	pc, e := a.Evidence.PrivacyContext(ctx, workspace)
	if e != nil {
		return contracts.Observation{}, e
	}
	var native providers.RawObservation
	var start, mono, confirmedAt string
	for attempt := 1; attempt <= contracts.ObservationCaptureAttempts; attempt++ {
		if e = ctx.Err(); e != nil {
			return contracts.Observation{}, &observationError{"OBSERVATION_NATIVE_CAPTURE_FAILED", e}
		}
		start = store.Now()
		mono = strconv.FormatInt(time.Since(a.start).Nanoseconds(), 10)
		native, e = p.Observe(ctx, d)
		if e == nil {
			e = ctx.Err()
		}
		if e == nil {
			confirmedAt = store.Now()
			break
		}
		// A native capture may prove that the UI changed across its screenshot.
		// Discard the entire capture. Only this typed, canonical fact permits
		// another read; transport, binding and invalid-data failures never do.
		code := providers.NativeReadFailureCode(e)
		if code != "NATIVE_OBSERVATION_CAPTURE_CHANGED" {
			return contracts.Observation{}, &observationError{"OBSERVATION_NATIVE_CAPTURE_FAILED", e}
		}
		if err := a.Store.BatchEvents(ctx, nil, "observation.capture_invalidated", hold, map[string]any{
			"holdId": hold, "deviceId": d.DeviceID, "code": code, "attempt": attempt,
			"maxAttempts": contracts.ObservationCaptureAttempts,
		}, []string{workspace}); err != nil {
			return contracts.Observation{}, err
		}
		if attempt == contracts.ObservationCaptureAttempts {
			// A changing native capture is unavailable for this read. Preserve
			// that fact separately from invalid geometry or conflicting data so
			// an author's bounded readiness wait can keep reading without input.
			return contracts.Observation{}, &observationError{"OBSERVATION_CAPTURE_CHANGED", e}
		}
	}
	if e = providers.ValidateObservation(native, d); e != nil {
		return contracts.Observation{}, &observationError{"OBSERVATION_NATIVE_VALIDATION_FAILED", e}
	}
	var bookends contracts.NativeCaptureEvidence
	if e = contracts.DecodeJSON(native.Capture, &bookends); e != nil {
		return contracts.Observation{}, &observationError{"OBSERVATION_NATIVE_VALIDATION_FAILED", e}
	}
	// The pinned producer supplied the other actual tree from the same native
	// before → PNG → after transaction. A screen-only capture has no peer and
	// cannot certify masking. Wright still obtains two independent observations.
	capture, e := pc.MaskCapture(native.Tree, bookends.PeerTree, native.Screenshot,
		bookends.Method != "screen-only-v1", d.Platform, native.AppContext, native.CaptureSeq)
	if e != nil {
		return contracts.Observation{}, &observationError{"OBSERVATION_CAPTURE_CONSISTENCY_FAILED", e}
	}
	raw, e := capture.Bytes("screenshot")
	if e != nil {
		return contracts.Observation{}, e
	}
	mask := capture.Mask()
	native.Tree = capture.Tree()
	tree, releaseTree, e := a.Evidence.PutCapturedPinned(ctx, workspace, "tree", capture)
	if e != nil {
		return contracts.Observation{}, e
	}
	defer releaseTree()
	shot, releaseShot, e := a.Evidence.PutCapturedPinned(ctx, workspace, "screenshot", capture)
	if e != nil {
		return contracts.Observation{}, e
	}
	defer releaseShot()
	for _, item := range []*contracts.EvidenceItem{&tree, &shot} {
		item.AppContext = native.AppContext
		item.CaptureSeq = native.CaptureSeq
		item.StudioStart = start
		item.StudioEnd = store.Now()
		if err := a.Store.Put(ctx, "evidence", item.EvidenceID, workspace, *item); err != nil {
			return contracts.Observation{}, err
		}
	}
	lock.Lock()
	var current contracts.Device
	revision, e := a.Store.Get(ctx, "device", h.DeviceID, &current)
	if e != nil {
		lock.Unlock()
		return contracts.Observation{}, e
	}
	inputs, e := a.Inputs(ctx, h.OwnerID)
	if e == nil && confirmControl(&current, d, confirmedAt, "validated capture returned on the pinned native connection") {
		e = a.saveDeviceFacts(ctx, current, &revision, "device.control_changed")
	}
	lock.Unlock()
	if e != nil {
		return contracts.Observation{}, e
	}
	settled := native.ProviderInstance == d.ProviderInstance && native.Epoch == d.Epoch &&
		sameControlConnection(current, d) && current.HoldID == hold && d.ActiveInputID == "" && current.ActiveInputID == "" &&
		sameObservedInputs(before, inputs, d.DeviceID)
	after := ""
	for _, i := range inputs {
		if i.DeviceID == d.DeviceID && pending(i) {
			settled = false
		}
		if i.DeviceID == d.DeviceID {
			after = i.InputID
		}
	}
	o := contracts.Observation{StudioInstanceID: a.studioInstance, ObsID: store.ID("obs"), CaptureSeq: native.CaptureSeq, DeviceID: d.DeviceID, Epoch: d.Epoch, ProviderInstance: native.ProviderInstance, AppContext: native.AppContext, Viewport: native.Viewport, StudioStart: start, StudioEnd: store.Now(), StudioMonotonicStart: mono, StudioMonotonicEnd: strconv.FormatInt(time.Since(a.start).Nanoseconds(), 10), AfterInput: after, AfterSettled: settled, ContentHash: privacy.Hash(raw), Mask: mask, Tree: native.Tree, TreeStructure: native.TreeStructure, TreeRef: tree.EvidenceID, ScreenshotRef: shot.EvidenceID}
	o.InputStateHash = observedInputHash(inputs, d.DeviceID)
	o.Origin = observationOrigin(d, hold)
	o.TreeComplete = native.TreeComplete
	o.PrivacyFingerprint = pc.Fingerprint()
	o.KeyboardVisible = native.KeyboardVisible
	redacted := pc.RedactValue(o)
	b, _ := json.Marshal(redacted)
	if e = json.Unmarshal(b, &o); e != nil {
		return contracts.Observation{}, e
	}
	return o, a.Store.Put(ctx, "observation", o.ObsID, workspace, o)
}

// Settling during capture is insufficient: the screenshot must begin after the input settled.
func sameObservedInputs(before, after []contracts.NativeInput, device string) bool {
	selectDevice := func(inputs []contracts.NativeInput) ([]byte, bool) {
		filtered := []contracts.NativeInput{}
		for _, input := range inputs {
			if input.DeviceID == device {
				// A persisted planned/not_sent fact is provably without native
				// effects. The device lane serializes the dispatch commit, and
				// identical snapshots still prevent capturing across that commit.
				if pending(input) {
					return nil, false
				}
				filtered = append(filtered, input)
			}
		}
		raw, err := json.Marshal(filtered)
		return raw, err == nil
	}
	a, okA := selectDevice(before)
	b, okB := selectDevice(after)
	return okA && okB && string(a) == string(b)
}

// Bind admission to the complete input state, not wall-clock comparisons or
// the last item in an ID-sorted journal. The device lane guards the final check.
func observedInputHash(inputs []contracts.NativeInput, device string) string {
	filtered := []contracts.NativeInput{}
	for _, input := range inputs {
		if input.DeviceID == device {
			filtered = append(filtered, input)
		}
	}
	sort.Slice(filtered, func(i, j int) bool { return filtered[i].InputID < filtered[j].InputID })
	raw, _ := json.Marshal(filtered)
	return privacy.Hash(raw)
}

func (a *Authority) CurrentObservation(ctx context.Context, workspace, hold string, observation contracts.Observation) error {
	return a.validateCapture(ctx, workspace, hold, observation, 5*time.Second)
}

// ValidateCaptureRead admits a read-only derivation from an immutable capture.
// Recognition/model latency does not change the capture's timestamp or grant
// input authority: an eventual action still requires CurrentObservation/Input.
func (a *Authority) ValidateCaptureRead(ctx context.Context, workspace, hold string, observation contracts.Observation) error {
	return a.validateCapture(ctx, workspace, hold, observation, 0)
}

func (a *Authority) validateCapture(ctx context.Context, workspace, hold string, observation contracts.Observation, maxAge time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if observation.TreeStructure != "hierarchical" && observation.TreeStructure != "flat" {
		return errors.New("NATIVE_TREE_STRUCTURE_INVALID")
	}
	_, pc, revision, err := a.currentPrivacy(ctx, workspace)
	if err != nil {
		return err
	}
	if observation.PrivacyFingerprint != pc.Fingerprint() {
		return errors.New("OBSERVATION_PRIVACY_CHANGED")
	}
	h, err := a.Hold(ctx, hold, workspace)
	if err != nil {
		return err
	}
	expectedDevice := h.DeviceID
	lock := a.lane(expectedDevice)
	lock.Lock()
	defer lock.Unlock()
	h, err = a.Hold(ctx, hold, workspace)
	if err != nil {
		return err
	}
	if h.DeviceID != expectedDevice {
		return errors.New("STALE_OBSERVATION")
	}
	d, err := a.Device(ctx, expectedDevice)
	if err != nil {
		return err
	}
	end, err := strconv.ParseInt(observation.StudioMonotonicEnd, 10, 64)
	start, startErr := strconv.ParseInt(observation.StudioMonotonicStart, 10, 64)
	age := time.Since(a.start) - time.Duration(end)
	if err != nil || startErr != nil || start < 0 || end < start || age < 0 || maxAge > 0 && age > maxAge || observation.StudioInstanceID != a.studioInstance || observation.DeviceID != d.DeviceID || observation.ProviderInstance != d.ProviderInstance || observation.Epoch != d.Epoch || !matchesObservationOrigin(observation, d, hold) || !observation.AfterSettled || observation.Mask != "masked" || d.ActiveInputID != "" || d.Fenced || d.HoldID != h.HoldID || h.State != "active" {
		return errors.New("STALE_OBSERVATION")
	}
	inputs, err := a.Inputs(ctx, h.OwnerID)
	if err != nil {
		return err
	}
	if observation.InputStateHash == "" || observation.InputStateHash != observedInputHash(inputs, d.DeviceID) {
		return errors.New("STALE_OBSERVATION")
	}
	return a.Store.Batch(ctx, []store.Doc{{Kind: "workspace", ID: workspace, Workspace: workspace, Expected: &revision, ReadOnly: true}}, "", "", nil)
}

func Visible(node contracts.UINode) bool {
	return node.Visible != nil && *node.Visible && len(node.Bounds) == 4 && node.Bounds[2] > node.Bounds[0] && node.Bounds[3] > node.Bounds[1]
}

func equalGeometry(a, b map[string]any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}
func (a *Authority) Renew(ctx context.Context, workspace, hold, owner string) error {
	h, e := a.Hold(ctx, hold, workspace)
	if e != nil {
		return e
	}
	expectedDevice := h.DeviceID
	lock := a.lane(expectedDevice)
	lock.Lock()
	defer lock.Unlock()
	holdRevision, e := a.Store.Get(ctx, "hold", hold, &h)
	if e != nil {
		return e
	}
	if h.HoldID != hold || h.DeviceID != expectedDevice || h.WorkspaceID != workspace || h.OwnerKind != "manual" || h.PrincipalID != owner || (h.State != "active" && h.State != "offline_hold") {
		return errors.New("FORBIDDEN")
	}
	var current contracts.Device
	deviceRevision, e := a.Store.Get(ctx, "device", h.DeviceID, &current)
	if e != nil {
		return e
	}
	if current.HoldID != h.HoldID || current.Epoch != h.Epoch || current.Fenced {
		return errors.New("HOLD_OWNER_OR_EPOCH_CHANGED")
	}
	expires, e := time.Parse(time.RFC3339Nano, h.ExpiresAt)
	if e != nil {
		return errors.New("HOLD_EXPIRY_INVALID")
	}
	deadline := expires
	if h.State == "active" {
		deadline = expires.Add(5 * time.Minute)
	}
	now := time.Now()
	if !deadline.After(now) {
		return errors.New("HOLD_GRACE_EXPIRED")
	}
	h.RenewedAt = store.Now()
	h.ExpiresAt = now.Add(time.Minute).UTC().Format(time.RFC3339Nano)
	h.State = "active"
	return a.Store.Batch(ctx, []store.Doc{{Kind: "device", ID: current.DeviceID, Expected: &deviceRevision, ReadOnly: true}, {Kind: "hold", ID: hold, Workspace: workspace, Value: h, Expected: &holdRevision}}, "hold.updated", hold, nil)
}

func (a *Authority) SweepManual(ctx context.Context, now time.Time) error {
	rows, e := a.Store.List(ctx, "hold", "")
	if e != nil {
		return e
	}
	for _, r := range rows {
		var h contracts.Hold
		if e = json.Unmarshal(r, &h); e != nil {
			return e
		}
		if h.OwnerKind != "manual" || h.State == "released" || h.State == "needs_attention" {
			continue
		}
		expiry, e := time.Parse(time.RFC3339Nano, h.ExpiresAt)
		if e != nil {
			return e
		}
		if expiry.After(now) {
			continue
		}
		if h.State == "active" {
			lock := a.lane(h.DeviceID)
			lock.Lock()
			fresh, err := a.Hold(ctx, h.HoldID, h.WorkspaceID)
			if err != nil {
				lock.Unlock()
				return err
			}
			freshExpiry, err := time.Parse(time.RFC3339Nano, fresh.ExpiresAt)
			if err != nil {
				lock.Unlock()
				return err
			}
			if fresh.State == "active" && !freshExpiry.After(now) {
				fresh.State = "offline_hold"
				fresh.ExpiresAt = freshExpiry.Add(5 * time.Minute).UTC().Format(time.RFC3339Nano)
				err = a.Store.Put(ctx, "hold", fresh.HoldID, fresh.WorkspaceID, fresh)
			}
			lock.Unlock()
			if err != nil {
				return err
			}
		} else {
			if e = a.ReleaseExpired(ctx, h.WorkspaceID, h.HoldID, now); e != nil && e.Error() != "CRITICAL_RESOURCE_UNRESOLVED" {
				return e
			}
		}
	}
	return nil
}
func (a *Authority) Reset(ctx context.Context, workspace, hold, mode, artifact, app string) (string, error) {
	input, e := a.Input(ctx, workspace, hold, "", store.ID("reset"), "reset", map[string]any{"mode": mode, "artifact": artifact, "app": app}, "")
	if e != nil {
		return "", e
	}
	if input.Settlement != "settled_ok" {
		return "", errors.New("RESET_NOT_COMPLETED")
	}
	return input.InputID, nil
}
