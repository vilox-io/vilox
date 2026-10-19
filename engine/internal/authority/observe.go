package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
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
	start := store.Now()
	mono := strconv.FormatInt(time.Since(a.start).Nanoseconds(), 10)
	first, e := p.Observe(ctx, d)
	if e != nil {
		return contracts.Observation{}, e
	}
	second, e := p.Observe(ctx, d)
	if e != nil {
		return contracts.Observation{}, e
	}
	if e = providers.ValidateObservation(first, d); e != nil {
		return contracts.Observation{}, e
	}
	if e = providers.ValidateObservation(second, d); e != nil {
		return contracts.Observation{}, e
	}
	seqFirst, _ := strconv.ParseUint(first.CaptureSeq, 10, 64)
	seqSecond, _ := strconv.ParseUint(second.CaptureSeq, 10, 64)
	if seqSecond <= seqFirst {
		return contracts.Observation{}, errors.New("NATIVE_CAPTURE_SEQUENCE_NOT_ADVANCING")
	}
	capture, e := pc.MaskCapture(first.Tree, second.Tree, first.Screenshot, first.AppContext == second.AppContext && equalGeometry(first.Viewport, second.Viewport), d.Platform, first.AppContext, first.CaptureSeq)
	if e != nil {
		return contracts.Observation{}, e
	}
	raw, e := capture.Bytes("screenshot")
	if e != nil {
		return contracts.Observation{}, e
	}
	mask := capture.Mask()
	first.Tree = capture.Tree()
	tree, e := a.Evidence.PutCaptured(ctx, workspace, "tree", capture)
	if e != nil {
		return contracts.Observation{}, e
	}
	shot, e := a.Evidence.PutCaptured(ctx, workspace, "screenshot", capture)
	if e != nil {
		return contracts.Observation{}, e
	}
	for _, item := range []*contracts.EvidenceItem{&tree, &shot} {
		item.AppContext = first.AppContext
		item.CaptureSeq = first.CaptureSeq
		item.StudioStart = start
		item.StudioEnd = store.Now()
		if err := a.Store.Put(ctx, "evidence", item.EvidenceID, workspace, *item); err != nil {
			return contracts.Observation{}, err
		}
	}
	lock.Lock()
	current, e := a.Device(ctx, h.DeviceID)
	if e != nil {
		lock.Unlock()
		return contracts.Observation{}, e
	}
	inputs, e := a.Inputs(ctx, h.OwnerID)
	lock.Unlock()
	if e != nil {
		return contracts.Observation{}, e
	}
	settled := first.AppContext == second.AppContext && equalGeometry(first.Viewport, second.Viewport) && first.ProviderInstance == d.ProviderInstance && second.ProviderInstance == d.ProviderInstance && first.Epoch == d.Epoch && second.Epoch == d.Epoch &&
		current.Epoch == d.Epoch && current.HoldID == d.HoldID && current.ProviderInstance == d.ProviderInstance && d.ActiveInputID == "" && current.ActiveInputID == "" &&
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
	o := contracts.Observation{StudioInstanceID: a.studioInstance, ObsID: store.ID("obs"), CaptureSeq: first.CaptureSeq, DeviceID: d.DeviceID, Epoch: d.Epoch, ProviderInstance: first.ProviderInstance, AppContext: first.AppContext, Viewport: first.Viewport, StudioStart: start, StudioEnd: store.Now(), StudioMonotonicStart: mono, StudioMonotonicEnd: strconv.FormatInt(time.Since(a.start).Nanoseconds(), 10), AfterInput: after, AfterSettled: settled, ContentHash: privacy.Hash(raw), Mask: mask, Tree: first.Tree, TreeRef: tree.EvidenceID, ScreenshotRef: shot.EvidenceID}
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
				if pending(input) || input.Settlement == "not_sent" {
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
func equalGeometry(a, b map[string]any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}
func Find(nodes []contracts.UINode, selector map[string]any) []contracts.UINode {
	out := []contracts.UINode{}
	for _, n := range nodes {
		match := len(selector) > 0
		for k, v := range selector {
			switch k {
			case "id":
				match = match && n.ID == v
			case "text":
				match = match && n.Text == v
			case "nodeId":
				match = match && n.NodeID == v
			default:
				match = false
			}
		}
		if match {
			out = append(out, n)
		}
		out = append(out, Find(n.Children, selector)...)
	}
	return out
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
