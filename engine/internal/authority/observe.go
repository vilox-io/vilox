package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"time"
)

func (a *Authority) Observe(ctx context.Context, workspace, hold string, projection contracts.ObservationProjection) (contracts.Observation, error) {
	h, e := a.Hold(ctx, hold, workspace)
	if e != nil {
		return contracts.Observation{}, e
	}
	releaseNative, e := a.nativeTurn(ctx, h.DeviceID)
	if e != nil {
		return contracts.Observation{}, e
	}
	defer releaseNative()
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
	before, e := a.Store.InputState(ctx, h.OwnerID, d.DeviceID)
	lock.Unlock()
	if e != nil {
		return contracts.Observation{}, e
	}
	p := a.providers[d.Platform]
	if p == nil {
		return contracts.Observation{}, errors.New("PROVIDER_UNAVAILABLE")
	}
	var native providers.RawObservation
	var start, mono, confirmedAt string
	for attempt := 1; attempt <= contracts.ObservationCaptureAttempts; attempt++ {
		if e = ctx.Err(); e != nil {
			return contracts.Observation{}, &observationError{"OBSERVATION_NATIVE_CAPTURE_FAILED", e}
		}
		start = store.Now()
		mono = strconv.FormatInt(time.Since(a.start).Nanoseconds(), 10)
		native, e = readConnected(ctx, a, workspace, d, func(ctx context.Context, device contracts.Device) (providers.RawObservation, error) {
			return p.Observe(ctx, device, projection)
		})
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
		if ObservationFailureCode(e) == "OBSERVATION_CONNECTION_INTERRUPTED" {
			return contracts.Observation{}, e
		}
		code := providers.NativeReadFailureCode(e)
		if code != "NATIVE_OBSERVATION_CAPTURE_CHANGED" {
			slog.WarnContext(ctx, "Native observation read failed", "deviceId", d.DeviceID, "method", "observe", "nativeCode", code, "error", e, "cause", errors.Unwrap(e))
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
	if native.Projection != projection {
		return contracts.Observation{}, &observationError{"OBSERVATION_NATIVE_VALIDATION_FAILED", errors.New("NATIVE_OBSERVATION_PROJECTION_MISMATCH")}
	}
	if e = providers.ValidateObservation(native, d); e != nil {
		return contracts.Observation{}, &observationError{"OBSERVATION_NATIVE_VALIDATION_FAILED", e}
	}
	capture := &evidence.Capture{Tree: native.Tree, Screenshot: native.Screenshot, Platform: d.Platform, AppContext: native.AppContext, CaptureSeq: native.CaptureSeq}
	var tree, shot contracts.EvidenceItem
	items := []*contracts.EvidenceItem{}
	for _, part := range []struct {
		requested bool
		kind      string
		item      *contracts.EvidenceItem
	}{
		{contracts.ObservationHasTree(projection), "tree", &tree},
		{contracts.ObservationHasPixels(projection), "screenshot", &shot},
	} {
		if !part.requested {
			continue
		}
		item, release, err := a.Evidence.PutCapturedPinned(ctx, workspace, part.kind, capture)
		if err != nil {
			return contracts.Observation{}, err
		}
		defer release()
		*part.item = item
		items = append(items, part.item)
	}
	for _, item := range items {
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
	inputs, e := a.Store.InputState(ctx, h.OwnerID, d.DeviceID)
	if e == nil && confirmControl(&current, d, confirmedAt, "validated capture returned on the pinned native connection") {
		e = a.saveDeviceFacts(ctx, current, &revision, "device.control_changed")
	}
	lock.Unlock()
	if e != nil {
		return contracts.Observation{}, e
	}
	settled := native.SessionID == d.SessionID &&
		sameControlConnection(current, d) && current.HoldID == hold && d.ActiveInputID == "" && current.ActiveInputID == "" &&
		before == inputs && !inputs.Pending
	o := contracts.Observation{StudioInstanceID: a.studioInstance, ObsID: store.ID("obs"), CaptureSeq: native.CaptureSeq, DeviceID: d.DeviceID, Epoch: d.Epoch, SessionID: native.SessionID, AppContext: native.AppContext, Viewport: native.Viewport, StudioStart: start, StudioEnd: store.Now(), StudioMonotonicStart: mono, StudioMonotonicEnd: strconv.FormatInt(time.Since(a.start).Nanoseconds(), 10), AfterInput: inputs.AfterInput, AfterSettled: settled, ContentHash: shot.Hash, Tree: native.Tree, TreeStructure: native.TreeStructure, TreeRef: tree.EvidenceID, ScreenshotRef: shot.EvidenceID, Projection: projection}
	o.InputStateHash = observedInputHash(h.OwnerID, d.DeviceID, inputs)
	o.Origin = observationOrigin(d, hold)
	o.TreeComplete = native.TreeComplete
	o.KeyboardVisible = native.KeyboardVisible
	// The observation and retention-reference revision commit before the
	// publication pins release. Its live hold now retains both captures until
	// the attempt receives the references or the manual session closes.
	return o, a.Store.Put(ctx, "observation", o.ObsID, workspace, o)
}

// The durable generation changes with every input document mutation in the
// same transaction. No old-history hash or wall-clock fallback is accepted.
// The device lane guards the final admission check.
func observedInputHash(owner, device string, state store.InputState) string {
	raw, _ := json.Marshal([]any{owner, device, state.Revision})
	return digest.Hash(raw)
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
	if contracts.ObservationHasTree(observation.Projection) {
		if observation.TreeStructure != "hierarchical" && observation.TreeStructure != "flat" {
			return errors.New("NATIVE_TREE_STRUCTURE_INVALID")
		}
	} else if observation.Projection != contracts.ObservePixels {
		return errors.New("NATIVE_OBSERVATION_PROJECTION_INVALID")
	} else if len(observation.Tree) != 0 || observation.TreeStructure != "" || observation.TreeComplete != nil || observation.KeyboardVisible != nil {
		return errors.New("NATIVE_UNREQUESTED_TREE")
	}
	_, revision, err := a.workspaceSnapshot(ctx, workspace)
	if err != nil {
		return err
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
	if err != nil || startErr != nil || start < 0 || end < start || age < 0 || maxAge > 0 && age > maxAge || observation.StudioInstanceID != a.studioInstance || observation.DeviceID != d.DeviceID || observation.SessionID != d.SessionID || observation.Epoch != d.Epoch || !matchesObservationOrigin(observation, d, hold) || !observation.AfterSettled || d.ActiveInputID != "" || d.Fenced || d.HoldID != h.HoldID || h.State != "active" {
		return errors.New("STALE_OBSERVATION")
	}
	inputs, err := a.Store.InputState(ctx, h.OwnerID, d.DeviceID)
	if err != nil {
		return err
	}
	if observation.InputStateHash == "" || observation.InputStateHash != observedInputHash(h.OwnerID, d.DeviceID, inputs) {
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
	rows, e := a.Store.ManualHoldsForSweep(ctx)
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
