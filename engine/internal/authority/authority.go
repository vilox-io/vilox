package authority

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

type Error struct {
	Code        string
	InputID     string
	Settlement  string
	NotAdmitted bool
}

func (e *Error) Error() string { return e.Code }

type Authority struct {
	preparations    map[string]*preparationCall
	live            map[string]map[string]*liveCall
	poisoned        atomic.Bool
	Store           *store.Store
	Evidence        *evidence.Store
	Privacy         *privacy.Privacy
	providers       map[string]providers.Provider
	mu              sync.Mutex
	discovery       sync.Mutex
	lanes           map[string]*sync.Mutex
	settle          time.Duration
	lifecycleSettle time.Duration
	start           time.Time
	studioInstance  string
}

func New(s *store.Store, ev *evidence.Store, p *privacy.Privacy, ps []providers.Provider) *Authority {
	m := map[string]providers.Provider{}
	for _, v := range ps {
		m[v.Platform()] = v
	}
	return &Authority{preparations: map[string]*preparationCall{}, Store: s, Evidence: ev, Privacy: p, providers: m, lanes: map[string]*sync.Mutex{}, live: map[string]map[string]*liveCall{}, settle: 20 * time.Second, lifecycleSettle: 3 * time.Minute, start: time.Now(), studioInstance: store.ID("studio")}
}
func (a *Authority) SetSettleTimeoutForTest(t time.Duration) {
	a.settle = t
	a.lifecycleSettle = t
}
func (a *Authority) lane(id string) *sync.Mutex {
	a.mu.Lock()
	defer a.mu.Unlock()
	m := a.lanes[id]
	if m == nil {
		m = &sync.Mutex{}
		a.lanes[id] = m
	}
	return m
}
func (a *Authority) Device(ctx context.Context, id string) (contracts.Device, error) {
	var d contracts.Device
	_, e := a.Store.Get(ctx, "device", id, &d)
	return d, e
}
func (a *Authority) SetAlias(ctx context.Context, device, alias string) (contracts.Device, error) {
	lock := a.lane(device)
	lock.Lock()
	defer lock.Unlock()
	d, e := a.Device(ctx, device)
	if e != nil {
		return d, e
	}
	d.Alias = alias
	return d, a.Store.Put(ctx, "device", device, "", d)
}
func (a *Authority) Acquire(ctx context.Context, workspace, device, owner, kind string) (contracts.Hold, error) {
	if a.poisoned.Load() || a.Store.DispatchError() != nil {
		return contracts.Hold{}, errors.New("STUDIO_DURABILITY_UNAVAILABLE")
	}
	m := a.lane(device)
	m.Lock()
	defer m.Unlock()
	d, e := a.Device(ctx, device)
	if e != nil {
		return contracts.Hold{}, e
	}
	if d.Fenced {
		return contracts.Hold{}, &Error{Code: "INPUT_FENCED", NotAdmitted: true}
	}
	if d.HoldID != "" {
		return contracts.Hold{}, errors.New("DEVICE_BUSY")
	}
	h := contracts.Hold{HoldID: store.ID("hold"), DeviceID: device, WorkspaceID: workspace, OwnerID: owner, OwnerKind: kind, Epoch: d.Epoch, State: "active", RenewedAt: store.Now()}
	if kind == "manual" {
		h.PrincipalID = owner
		h.OwnerID = h.HoldID
	}
	if kind == "manual" {
		h.ExpiresAt = time.Now().Add(time.Minute).UTC().Format(time.RFC3339Nano)
	}
	d.HoldID = h.HoldID
	docs := []store.Doc{{Kind: "hold", ID: h.HoldID, Workspace: workspace, Value: h}, {Kind: "device", ID: device, Value: d}}
	if kind == "run" {
		resource := lifecycle.DeviceExecutionResource(h)
		docs = append(docs, store.Doc{Kind: "closure", ID: resource.ResourceID, Workspace: workspace, Value: resource})
	}
	e = a.Store.Batch(ctx, docs, "hold.acquired", h.HoldID, nil)
	return h, e
}
func (a *Authority) Hold(ctx context.Context, id, workspace string) (contracts.Hold, error) {
	var h contracts.Hold
	_, e := a.Store.Get(ctx, "hold", id, &h)
	if e == nil && h.WorkspaceID != workspace {
		e = errors.New("FORBIDDEN")
	}
	return h, e
}
func terminal(r contracts.Receipt) bool {
	return !r.ActiveContact && r.TerminalBasis != "" && (r.Outcome == "rejected_before_effect" || r.Outcome == "native_settled_ok" || r.Outcome == "native_settled_error")
}
func matches(i contracts.NativeInput, r contracts.Receipt) bool {
	return r.InputID == i.InputID && r.PayloadHash == i.PayloadHash && r.Epoch == i.Epoch && r.ProviderInstance == i.ProviderInstance && r.JournalInstanceID == i.JournalInstanceID
}
func pending(i contracts.NativeInput) bool {
	return i.Settlement == "unknown_maybe_dispatched" || i.Settlement == "unknown_in_flight"
}
func (a *Authority) Input(ctx context.Context, workspace, hold, attempt, id, op string, params map[string]any, obsID string) (contracts.NativeInput, error) {
	if a.poisoned.Load() || a.Store.DispatchError() != nil {
		return contracts.NativeInput{}, errors.New("STUDIO_DURABILITY_UNAVAILABLE")
	}
	h, e := a.Hold(ctx, hold, workspace)
	if e != nil {
		return contracts.NativeInput{}, e
	}
	// A repeated ID is a query, including when the device or original hold is fenced.
	key, e := a.Privacy.WorkspaceKey(workspace)
	if e != nil {
		return contracts.NativeInput{}, e
	}
	b, e := json.Marshal(map[string]any{"operation": op, "params": params, "observationId": obsID})
	if e != nil {
		return contracts.NativeInput{}, e
	}
	digest := hmac.New(sha256.New, key)
	digest.Write(b)
	hash := hex.EncodeToString(digest.Sum(nil))
	queryLane := a.lane(h.DeviceID)
	queryLane.Lock()
	var prior contracts.NativeInput
	_, priorErr := a.Store.Get(ctx, "input", id, &prior)
	queryLane.Unlock()
	if priorErr == nil {
		if prior.PayloadHash != hash || prior.OwnerID != h.OwnerID || prior.DeviceID != h.DeviceID || prior.AttemptID != attempt {
			return prior, errors.New("INPUT_ID_CONFLICT")
		}
		if pending(prior) {
			return prior, &Error{Code: "INPUT_UNCERTAIN", InputID: id, Settlement: prior.Settlement}
		}
		return prior, nil
	}
	if !errors.Is(priorErr, store.ErrNotFound) {
		return prior, priorErr
	}
	if h.State != "active" {
		return contracts.NativeInput{}, &Error{Code: "INPUT_FENCED", NotAdmitted: true}
	}
	preview, e := a.Device(ctx, h.DeviceID)
	if e != nil {
		return contracts.NativeInput{}, e
	}
	if preview.Fenced || preview.HoldID != h.HoldID {
		return contracts.NativeInput{}, &Error{Code: "INPUT_FENCED", NotAdmitted: true}
	}
	if preview.Readiness["program"].Status != "ready" {
		return contracts.NativeInput{}, errors.New("NATIVE_TRANSPORT_NOT_REATTACHED")
	}
	if e = RequireControl(preview); e != nil {
		return contracts.NativeInput{}, e
	}
	scope, e := a.inputPolicy(ctx, workspace, attempt, h)
	if e != nil {
		return contracts.NativeInput{}, e
	}
	policy := scope.workspace
	app, _ := params["app"].(string)
	if app == "" || app != policy.Apps[preview.Platform] && !containsString(policy.AllowedApps[preview.Platform], app) {
		return contracts.NativeInput{}, errors.New("APP_CONTEXT_OUT_OF_SCOPE")
	}
	validated := params
	if preview.Platform == "fake" {
		validated = map[string]any{}
		for key, value := range params {
			if key != "fault" && key != "delayMs" {
				validated[key] = value
			}
		}
	}
	if err := contracts.Validate("input:"+op, validated); err != nil {
		return contracts.NativeInput{}, errors.New("INVALID_INPUT_PARAMETERS")
	}
	if (op == "swipe" || op == "gesture") && params["durationMs"] != nil && preview.Platform != "android" && preview.Platform != "fake" {
		return contracts.NativeInput{}, errors.New("OPERATION_PARAMETER_UNSUPPORTED")
	}
	wireParams := map[string]any{}
	for k, v := range params {
		wireParams[k] = v
	}
	if op == "type" {
		if ref, ok := params["text"].(map[string]any); ok {
			secretRef, _ := ref["$secret"].(string)
			if !allowsSecret(policy, secretRef) {
				return contracts.NativeInput{}, errors.New("SECRET_REF_NOT_ALLOWED")
			}
			secret, err := scope.privacy.Secret(secretRef)
			if err != nil {
				return contracts.NativeInput{}, err
			}
			wireParams["text"] = string(secret)
		}
	}

	settleBudget, err := a.inputBudget(ctx, h, attempt, op)
	if err != nil {
		return contracts.NativeInput{}, err
	}
	auditPayload := scope.privacy.RedactValue(params)
	m := a.lane(h.DeviceID)
	m.Lock()
	h, e = a.Hold(ctx, hold, workspace)
	if e != nil {
		m.Unlock()
		return contracts.NativeInput{}, e
	}
	d, e := a.Device(ctx, h.DeviceID)
	if e != nil {
		m.Unlock()
		return contracts.NativeInput{}, e
	}
	var old contracts.NativeInput
	_, e = a.Store.Get(ctx, "input", id, &old)
	if e == nil {
		m.Unlock()
		if old.PayloadHash != hash || old.OwnerID != h.OwnerID || old.DeviceID != d.DeviceID || old.AttemptID != attempt {
			return old, errors.New("INPUT_ID_CONFLICT")
		}
		if pending(old) {
			return old, &Error{Code: "INPUT_UNCERTAIN", InputID: id, Settlement: old.Settlement}
		}
		return old, nil
	}
	if !errors.Is(e, store.ErrNotFound) {
		m.Unlock()
		return old, e
	}
	if d.Fenced || h.State != "active" || d.HoldID != h.HoldID || d.Epoch != h.Epoch {
		m.Unlock()
		return old, &Error{Code: "INPUT_FENCED", NotAdmitted: true}
	}
	if d.ActiveInputID != "" {
		m.Unlock()
		return old, errors.New("DEVICE_BUSY")
	}
	if e = RequireControl(d); e != nil {
		m.Unlock()
		return old, e
	}
	capabilityOperation := op
	if op == "reset" {
		mode, _ := params["mode"].(string)
		capabilityOperation = "reset." + mode
	}
	cap, ok := d.Capabilities[capabilityOperation]
	if !ok || cap.Status != "available" || (cap.CertaintyMode != "device_journal" && cap.CertaintyMode != "verified_tool_receipt") {
		m.Unlock()
		return old, errors.New("CAPABILITY_UNAVAILABLE")
	}
	if op == "key" && len(cap.SupportedKeys) > 0 && !containsString(cap.SupportedKeys, fmt.Sprint(params["key"])) {
		m.Unlock()
		return old, errors.New("KEY_CAPABILITY_UNAVAILABLE")
	}
	var obs contracts.Observation
	if op == "tap" || op == "type" || op == "swipe" || op == "gesture" || op == "drag" || op == "pinch" || op == "key" {
		if obsID == "" {
			m.Unlock()
			return old, errors.New("OBSERVATION_REQUIRED")
		}
		if _, e = a.Store.Get(ctx, "observation", obsID, &obs); e != nil {
			m.Unlock()
			return old, e
		}
		end, e := strconv.ParseInt(obs.StudioMonotonicEnd, 10, 64)
		age := time.Since(a.start) - time.Duration(end)
		if e != nil || age < 0 || age > 5*time.Second || obs.StudioInstanceID != a.studioInstance || obs.DeviceID != d.DeviceID || obs.ProviderInstance != d.ProviderInstance || obs.Epoch != d.Epoch || !obs.AfterSettled {
			m.Unlock()
			return old, errors.New("STALE_OBSERVATION")
		}
	}
	if op == "type" {
		selector, _ := params["selector"].(map[string]any)
		for _, node := range Find(obs.Tree, selector) {
			if node.Sensitive {
				if audit, ok := auditPayload.(map[string]any); ok {
					audit["text"] = "[sensitive input]"
				}
			}
		}
	}
	i := contracts.NativeInput{InputID: id, CertaintyMode: cap.CertaintyMode, OwnerID: h.OwnerID, DeviceID: d.DeviceID, AttemptID: attempt, Epoch: d.Epoch, ProviderInstance: d.ProviderInstance, JournalInstanceID: func() string {
		if cap.CertaintyMode == "device_journal" {
			return d.JournalInstanceID
		}
		return ""
	}(), PayloadHash: hash, Operation: op, Payload: auditPayload, StudioState: "planned", Settlement: "not_sent", CreatedAt: store.Now()}
	guard := store.Doc{Kind: "workspace", ID: workspace, Workspace: workspace, Expected: &scope.revision, ReadOnly: true}
	if e = a.Store.Batch(ctx, []store.Doc{guard, {Kind: "input", ID: id, Workspace: workspace, Value: i, CreateOnly: true}}, "input.updated", id, nil); e != nil {
		if errors.Is(e, store.ErrConflict) {
			var raced contracts.NativeInput
			if _, readErr := a.Store.Get(ctx, "input", id, &raced); readErr == nil {
				m.Unlock()
				if raced.PayloadHash != hash || raced.OwnerID != h.OwnerID || raced.DeviceID != d.DeviceID || raced.AttemptID != attempt {
					return raced, errors.New("INPUT_ID_CONFLICT")
				}
				if pending(raced) {
					return raced, &Error{Code: "INPUT_UNCERTAIN", InputID: id, Settlement: raced.Settlement}
				}
				return raced, nil
			}
			m.Unlock()
			return i, &Error{Code: "INPUT_POLICY_CHANGED", InputID: id, Settlement: "not_sent", NotAdmitted: true}
		}
		a.poisoned.Store(true)
		m.Unlock()
		return i, e
	}
	if e = ctx.Err(); e != nil {
		m.Unlock()
		return i, e
	}
	dispatch := i
	dispatch.StudioState = "dispatching"
	dispatch.Settlement = "unknown_maybe_dispatched"
	nextDevice := d
	nextDevice.ActiveInputID = id
	if e = a.Store.Batch(ctx, []store.Doc{guard, {Kind: "input", ID: id, Workspace: workspace, Value: dispatch}, {Kind: "device", ID: d.DeviceID, Value: nextDevice}}, "input.dispatching", id, nil); e != nil {
		if errors.Is(e, store.ErrConflict) {
			m.Unlock()
			return i, &Error{Code: "INPUT_POLICY_CHANGED", InputID: id, Settlement: "not_sent", NotAdmitted: true}
		}
		a.poisoned.Store(true)
		m.Unlock()
		return dispatch, e
	}
	i = dispatch
	d = nextDevice
	command := contracts.NativeCommand{ProtocolVersion: contracts.ProtocolVersion, InputID: id, PayloadHash: hash, ControllerBinding: d.ControllerBinding, Epoch: d.Epoch, ProviderInstance: d.ProviderInstance, JournalInstanceID: i.JournalInstanceID, Operation: op, Params: wireParams, Observation: obs}
	provider := a.providers[d.Platform]
	nativeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), settleBudget)
	call := a.registerCall(d.DeviceID, id, cancel)
	m.Unlock()
	defer cancel()
	defer a.finishCall(d.DeviceID, id, call)
	if provider == nil {
		return a.uncertain(workspace, i, "provider_unavailable")
	}

	r, e := provider.Input(nativeCtx, d, command)
	m.Lock()
	defer m.Unlock()
	var recorded contracts.NativeInput
	if _, err := a.Store.Get(context.Background(), "input", id, &recorded); err != nil {
		return a.uncertainLocked(workspace, i)
	}
	if len(recorded.Reconciliations) > 0 || recorded.ReleaseProofRef != "" {
		if pending(recorded) {
			return recorded, &Error{Code: "INPUT_UNCERTAIN", InputID: id, Settlement: recorded.Settlement}
		}
		return recorded, nil
	}
	if e != nil || !matches(i, r) || !terminal(r) || r.Source != cap.CertaintyMode {
		if e == nil && matches(i, r) && r.Outcome == "in_flight" {
			i.Settlement = "unknown_in_flight"
		}
		return a.uncertainLocked(workspace, i)
	}
	i.Receipt = r
	i.Partial = r.Partial
	switch r.Outcome {
	case "rejected_before_effect":
		i.Settlement = "rejected_before_effect"
	case "native_settled_ok":
		i.Settlement = "settled_ok"
	case "native_settled_error":
		i.Settlement = "settled_error"
	}
	current, loadErr := a.Device(context.Background(), d.DeviceID)
	if loadErr != nil {
		a.poisoned.Store(true)
		return i, loadErr
	}
	if current.ActiveInputID == id {
		current.ActiveInputID = ""
	}
	if e = a.Store.Batch(context.Background(), []store.Doc{{Kind: "input", ID: id, Workspace: workspace, Value: i}, {Kind: "device", ID: d.DeviceID, Value: current}}, "input.settled", id, nil); e != nil {
		return a.uncertainLocked(workspace, i)
	}
	return i, nil
}
func (a *Authority) uncertain(workspace string, i contracts.NativeInput, reason string) (contracts.NativeInput, error) {
	m := a.lane(i.DeviceID)
	m.Lock()
	defer m.Unlock()
	return a.uncertainLocked(workspace, i)
}
func (a *Authority) uncertainLocked(workspace string, i contracts.NativeInput) (contracts.NativeInput, error) {
	if !pending(i) {
		i.Settlement = "unknown_maybe_dispatched"
	}
	d, e := a.Device(context.Background(), i.DeviceID)
	if e == nil {
		d.Fenced = true
		e = a.Store.Batch(context.Background(), []store.Doc{{Kind: "input", ID: i.InputID, Workspace: workspace, Value: i}, {Kind: "device", ID: d.DeviceID, Value: d}}, "input.uncertain", i.InputID, nil)
	}
	if e != nil {
		a.poisoned.Store(true)
		return i, fmt.Errorf("INPUT_UNCERTAIN: durable state unavailable; host must stop admission: %w", e)
	}
	return i, &Error{Code: "INPUT_UNCERTAIN", InputID: i.InputID, Settlement: i.Settlement}
}

// StopManual binds a human request to the exact manual owner. A delayed old
// request cannot stop a new manual session, Run, or preparation on the device.
func (a *Authority) StopManual(ctx context.Context, workspace, device, expectedHold, principal string) error {
	if expectedHold == "" || principal == "" {
		return errors.New("MANUAL_STOP_OWNER_REQUIRED")
	}
	lane := a.lane(device)
	lane.Lock()
	d, err := a.Device(ctx, device)
	if err != nil {
		lane.Unlock()
		return err
	}
	if d.DeviceID != device || d.HoldID != expectedHold {
		lane.Unlock()
		return errors.New("MANUAL_STOP_OWNER_CHANGED")
	}
	h, err := a.Hold(ctx, expectedHold, workspace)
	if err != nil {
		lane.Unlock()
		return err
	}
	if h.HoldID != expectedHold || h.DeviceID != device || h.WorkspaceID != workspace || h.PrincipalID != principal || h.OwnerKind != "manual" || (h.State != "active" && h.State != "offline_hold" && h.State != "needs_attention") {
		lane.Unlock()
		return errors.New("MANUAL_STOP_FORBIDDEN")
	}
	d, err = a.beginStopLocked(ctx, d)
	lane.Unlock()
	if err != nil {
		return err
	}
	return a.finishStop(ctx, workspace, d)
}
func (a *Authority) Stop(ctx context.Context, workspace, device string) error {
	lane := a.lane(device)
	lane.Lock()
	d, err := a.Device(ctx, device)
	if err == nil {
		d, err = a.beginStopLocked(ctx, d)
	}
	lane.Unlock()
	if err != nil {
		return err
	}
	return a.finishStop(ctx, workspace, d)
}

// Called only while the device lane is held. It never performs native I/O.
func (a *Authority) beginStopLocked(ctx context.Context, d contracts.Device) (contracts.Device, error) {
	epoch, err := strconv.ParseUint(d.Epoch, 10, 64)
	if err != nil || epoch == math.MaxUint64 {
		return d, errors.New("epoch exhausted")
	}
	d.Epoch = strconv.FormatUint(epoch+1, 10)
	d.Fenced = true
	docs, err := a.interruptPreparation(ctx, d)
	if err != nil {
		return d, err
	}
	docs = append(docs, store.Doc{Kind: "device", ID: d.DeviceID, Value: d})
	if err = a.Store.Batch(ctx, docs, "device.stopped", d.DeviceID, nil); err != nil {
		a.poisoned.Store(true)
	}
	return d, err
}
func sameStopGeneration(expected, current contracts.Device) bool {
	return current.Fenced && expected.DeviceID == current.DeviceID && expected.Platform == current.Platform && expected.PlatformIdentityRef == current.PlatformIdentityRef && expected.BootIdentity == current.BootIdentity && expected.HoldID == current.HoldID && expected.Epoch == current.Epoch && expected.ProviderInstance == current.ProviderInstance && expected.JournalInstanceID == current.JournalInstanceID && expected.ControllerBinding == current.ControllerBinding && expected.ConnectionGeneration == current.ConnectionGeneration && expected.PreparationID == current.PreparationID
}
func (a *Authority) finishStop(ctx context.Context, workspace string, d contracts.Device) error {
	provider := a.providers[d.Platform]
	if provider == nil {
		return errors.New("PROVIDER_UNAVAILABLE")
	}
	lane := a.lane(d.DeviceID)
	// A phone-local stop may already have advanced the native epoch. Queries can
	// finish late; neither their result nor their fence receipt may change a new owner.
	if observed, queryErr := provider.Journal(ctx, d); queryErr == nil && observed.ProviderInstance == d.ProviderInstance && observed.JournalInstanceID == d.JournalInstanceID {
		identity := d
		identity.Epoch = observed.FenceEpoch
		if err := contracts.ValidateJournal(observed, identity); err != nil {
			return err
		}
		remote, err := strconv.ParseUint(observed.FenceEpoch, 10, 64)
		if err != nil || remote == math.MaxUint64 {
			return errors.New("invalid remote fence epoch")
		}
		lane.Lock()
		latest, err := a.Device(ctx, d.DeviceID)
		if err != nil {
			lane.Unlock()
			return err
		}
		if !sameStopGeneration(d, latest) {
			lane.Unlock()
			return errors.New("STOP_OWNER_OR_GENERATION_CHANGED")
		}
		local, err := strconv.ParseUint(latest.Epoch, 10, 64)
		if err != nil {
			lane.Unlock()
			return err
		}
		if remote >= local {
			latest.Epoch = strconv.FormatUint(remote+1, 10)
		}
		if err = a.Store.Put(ctx, "device", latest.DeviceID, "", latest); err != nil {
			a.poisoned.Store(true)
			lane.Unlock()
			return err
		}
		d = latest
		lane.Unlock()
	}
	lane.Lock()
	current, err := a.Device(ctx, d.DeviceID)
	if err == nil && !sameStopGeneration(d, current) {
		err = errors.New("STOP_OWNER_OR_GENERATION_CHANGED")
	}
	lane.Unlock()
	if err != nil {
		return err
	}
	proof, err := provider.Fence(ctx, d, d.Epoch)
	if err != nil {
		return err
	}
	if err = contracts.ValidateJournal(proof, d); err != nil {
		return err
	}
	lane.Lock()
	defer lane.Unlock()
	current, err = a.Device(ctx, d.DeviceID)
	if err != nil {
		return err
	}
	if !sameStopGeneration(d, current) {
		return errors.New("STOP_OWNER_OR_GENERATION_CHANGED")
	}
	if err = a.Store.Put(ctx, "fence", d.DeviceID, workspace, proof); err != nil {
		a.poisoned.Store(true)
	}
	return err
}

func (a *Authority) Inputs(ctx context.Context, owner string) ([]contracts.NativeInput, error) {
	rows, e := a.Store.List(ctx, "input", "")
	out := []contracts.NativeInput{}
	for _, r := range rows {
		var i contracts.NativeInput
		if err := json.Unmarshal(r, &i); err != nil {
			return nil, err
		}
		if i.OwnerID == owner {
			out = append(out, i)
		}
	}
	return out, e
}
func (a *Authority) ClosuresClear(ctx context.Context, owner string) (bool, error) {
	return a.ClosuresClearDevice(ctx, owner, "")
}
func (a *Authority) ClosuresClearDevice(ctx context.Context, owner, device string) (bool, error) {
	owners := map[string]string{owner: ""}
	var run contracts.Run
	if _, err := a.Store.Get(ctx, "run", owner, &run); err == nil {
		for _, id := range run.AttemptIDs {
			var attempt contracts.Attempt
			if _, err = a.Store.Get(ctx, "attempt", id, &attempt); err != nil {
				return false, err
			}
			owners[id] = attempt.DeviceID
		}
	} else if !errors.Is(err, store.ErrNotFound) {
		return false, err
	}
	rows, e := a.Store.List(ctx, "closure", "")
	if e != nil {
		return false, e
	}
	for _, r := range rows {
		var c contracts.ResourceClosure
		if e = json.Unmarshal(r, &c); e != nil {
			return false, e
		}
		if c.Kind == "device_hold" {
			continue
		}
		ownerDevice, related := owners[c.OwnerID]
		if !related {
			continue
		}
		closureDevice := c.DeviceID
		if closureDevice == "" {
			closureDevice = ownerDevice
		}
		if device != "" && closureDevice != "" && closureDevice != device {
			continue
		}
		if c.Critical && c.Status != "closed" && (c.Status != "superseded" || c.ProofRef == "") {
			return false, nil
		}
	}
	return true, nil
}
func (a *Authority) Release(ctx context.Context, workspace, hold string) error {
	h, e := a.Hold(ctx, hold, workspace)
	if e != nil {
		return e
	}
	if h.State == "released" {
		return nil
	}
	m := a.lane(h.DeviceID)
	m.Lock()
	defer m.Unlock()
	h, e = a.Hold(ctx, hold, workspace)
	if e != nil {
		return e
	}
	if h.State == "released" {
		return nil
	}

	d, e := a.Device(ctx, h.DeviceID)
	if e != nil {
		return e
	}
	inputs, e := a.Inputs(ctx, h.OwnerID)
	if e != nil {
		return e
	}
	unknown := false
	for _, i := range inputs {
		if i.DeviceID == h.DeviceID && !a.releaseResolved(ctx, i) {
			unknown = true
		}
	}
	clear, e := a.ClosuresClearDevice(ctx, h.OwnerID, h.DeviceID)
	if e != nil {
		return e
	}
	if unknown || !clear || d.Fenced {
		h.State = "needs_attention"
		if e = a.Store.Put(ctx, "hold", hold, workspace, h); e != nil {
			return e
		}
		return errors.New("CRITICAL_RESOURCE_UNRESOLVED")
	}
	h.State = "released"
	h.ReleaseProof = store.ID("release")
	if d.HoldID == hold {
		d.HoldID = ""
	}
	return a.Store.Batch(ctx, []store.Doc{{Kind: "closure", ID: hold, Workspace: workspace, Value: contracts.ResourceClosure{ResourceID: hold, Kind: "device_hold", OwnerScope: h.OwnerKind, OwnerID: h.OwnerID, DeviceID: h.DeviceID, Critical: true, RequiredForVerdict: true, Status: "closed", ProofRef: h.ReleaseProof}}, {Kind: "hold", ID: hold, Workspace: workspace, Value: h}, {Kind: "device", ID: d.DeviceID, Value: d}}, "hold.released", hold, map[string]any{"proof": h.ReleaseProof})
}
func (a *Authority) Reconcile(ctx context.Context, workspace, device string) error {
	d, e := a.Device(ctx, device)
	if e != nil {
		return e
	}
	if e = a.preparationBindingReady(ctx, d); e != nil {
		return e
	}
	p := a.providers[d.Platform]
	if p == nil {
		return errors.New("PROVIDER_UNAVAILABLE")
	}
	proof, e := p.Journal(ctx, d)
	if e != nil {
		return e
	}
	if err := contracts.ValidateJournal(proof, d); err != nil {
		return err
	}
	m := a.lane(device)
	m.Lock()
	defer m.Unlock()
	d2, e := a.Device(ctx, device)
	if e != nil {
		return e
	}
	if d2.Epoch != proof.FenceEpoch || d2.HoldID != d.HoldID || !d2.Fenced || d2.ProviderInstance != proof.ProviderInstance || d2.JournalInstanceID != proof.JournalInstanceID || d2.ControllerBinding != d.ControllerBinding {
		return errors.New("RECOVERY_STATE_CHANGED")
	}
	if e = a.preparationBindingReady(ctx, d2); e != nil {
		return e
	}
	d = d2
	rows, e := a.Store.List(ctx, "input", workspace)
	if e != nil {
		return e
	}
	byID := map[string]contracts.Receipt{}
	for _, r := range proof.Entries {
		byID[r.InputID] = r
		if !terminal(r) {
			return errors.New("NATIVE_STILL_IN_FLIGHT")
		}
	}
	var fence contracts.JournalProof
	if _, e = a.Store.Get(ctx, "fence", device, &fence); e != nil || fence.FenceEpoch != d.Epoch || fence.JournalInstanceID != proof.JournalInstanceID || fence.ProviderInstance != proof.ProviderInstance {
		return errors.New("PERSISTED_FENCE_REQUIRED")
	}
	docs := []store.Doc{}
	for _, raw := range rows {
		var i contracts.NativeInput
		if e = json.Unmarshal(raw, &i); e != nil {
			return e
		}
		if i.DeviceID != device || !pending(i) {
			continue
		}
		if i.ReleaseProofRef != "" && a.releaseResolved(ctx, i) {
			continue
		}
		if i.CertaintyMode != "" && i.CertaintyMode != "device_journal" {
			return errors.New("TOOL_INPUT_REQUIRES_SEPARATE_RECOVERY_PROOF")
		}
		if i.ProviderInstance != proof.ProviderInstance || i.JournalInstanceID != proof.JournalInstanceID {
			return errors.New("INPUT_INSTANCE_PROOF_MISMATCH")
		}
		r, ok := byID[i.InputID]
		if !ok {
			r = contracts.Receipt{InputID: i.InputID, PayloadHash: i.PayloadHash, Epoch: i.Epoch, ProviderInstance: i.ProviderInstance, JournalInstanceID: i.JournalInstanceID, Outcome: "rejected_before_effect", TerminalBasis: "complete same-instance journal behind atomic persisted fence", Source: "device_journal", At: store.Now()}
		}
		if !matches(i, r) || !terminal(r) || r.Source != "device_journal" {
			return errors.New("RECEIPT_MISMATCH")
		}
		i.Reconciliations = append(i.Reconciliations, r)
		i.Receipt = r
		switch r.Outcome {
		case "native_settled_ok":
			i.Settlement = "settled_ok"
		case "native_settled_error":
			i.Settlement = "settled_error"
		default:
			i.Settlement = "rejected_before_effect"
		}
		docs = append(docs, store.Doc{Kind: "input", ID: i.InputID, Workspace: workspace, Value: i})
	}
	if d.HoldID != "" {
		h, e := a.Hold(ctx, d.HoldID, workspace)
		if e != nil {
			return e
		}
		clear, e := a.ClosuresClearDevice(ctx, h.OwnerID, h.DeviceID)
		if e != nil {
			return e
		}
		if !clear {
			// Settlement knowledge is useful even while the original execution
			// source still owns the device. Retain its fence and lease.
			d.ActiveInputID = ""
			h.State = "needs_attention"
			docs = append(docs, store.Doc{Kind: "hold", ID: h.HoldID, Workspace: workspace, Value: h}, store.Doc{Kind: "device", ID: device, Value: d})
			if e = a.Store.Batch(ctx, docs, "device.settlement_reconciled", device, map[string]any{"route": "P-a", "ownershipRetained": true}); e != nil {
				return e
			}
			return errors.New("CRITICAL_RESOURCE_UNRESOLVED")
		}
		h.State = "released"
		h.ReleaseProof = "P-a:" + store.ID("proof")
		docs = append(docs, store.Doc{Kind: "hold", ID: h.HoldID, Workspace: workspace, Value: h}, store.Doc{Kind: "closure", ID: h.HoldID, Workspace: workspace, Value: contracts.ResourceClosure{ResourceID: h.HoldID, Kind: "device_hold", OwnerScope: h.OwnerKind, OwnerID: h.OwnerID, DeviceID: h.DeviceID, Critical: true, RequiredForVerdict: true, Status: "closed", ProofRef: h.ReleaseProof}})
		d.HoldID = ""
	}
	d.Fenced = false
	d.ActiveInputID = ""
	docs = append(docs, store.Doc{Kind: "device", ID: device, Value: d})
	return a.Store.Batch(ctx, docs, "device.reconciled", device, map[string]any{"route": "P-a"})
}
func (a *Authority) Attest(ctx context.Context, workspace, device, who, note string, choices []string) (contracts.Attestation, error) {
	_, pc, revision, e := a.currentPrivacy(ctx, workspace)
	if e != nil {
		return contracts.Attestation{}, e
	}
	redactedChoices := make([]string, len(choices))
	for index, choice := range choices {
		redactedChoices[index] = pc.RedactText(choice)
	}
	redactedNote := pc.RedactText(note)
	lane := a.lane(device)
	lane.Lock()
	defer lane.Unlock()
	var d contracts.Device
	deviceRevision, e := a.Store.Get(ctx, "device", device, &d)
	if e != nil {
		return contracts.Attestation{}, e
	}
	if !d.Fenced {
		return contracts.Attestation{}, errors.New("DEVICE_NOT_FENCED")
	}
	if d.DeviceID != device {
		return contracts.Attestation{}, errors.New("DEVICE_IDENTITY_MISMATCH")
	}
	r := contracts.Attestation{AttestationID: store.ID("attest"), DeviceID: device, Who: who, At: store.Now(), Choices: redactedChoices, Note: redactedNote}
	return r, a.Store.Batch(ctx, []store.Doc{{Kind: "workspace", ID: workspace, Workspace: workspace, Expected: &revision, ReadOnly: true}, {Kind: "device", ID: device, Expected: &deviceRevision, ReadOnly: true}, {Kind: "attestation", ID: r.AttestationID, Workspace: workspace, Value: r, CreateOnly: true}}, "attestation.updated", r.AttestationID, nil)
}
func (a *Authority) Recover(ctx context.Context) error {

	rows, e := a.Store.List(ctx, "input", "")
	if e != nil {
		return e
	}
	for _, raw := range rows {
		var i contracts.NativeInput
		if e = json.Unmarshal(raw, &i); e != nil {
			return e
		}
		if i.StudioState == "dispatching" && pending(i) {
			d, e := a.Device(ctx, i.DeviceID)
			if e != nil {
				return e
			}
			d.Fenced = true
			if e = a.Store.Put(ctx, "device", d.DeviceID, "", d); e != nil {
				return e
			}
		}
	}
	devices, e := a.Store.List(ctx, "device", "")
	if e != nil {
		return e
	}
	for _, raw := range devices {
		var device contracts.Device
		if e = json.Unmarshal(raw, &device); e != nil {
			return e
		}
		if device.Platform == "fake" && device.PreparationID == "" {
			continue
		}

		device.Fenced = device.Fenced || device.PreparationID != ""
		docs, setupErr := a.interruptPreparation(ctx, device)
		if setupErr != nil {
			return setupErr
		}
		device.Readiness["program"] = contracts.Readiness{Status: "needs_setup", Basis: "native transport must be reattached explicitly after Studio restart"}
		device.Control = contracts.DeviceControl{Status: "unprepared", CheckedAt: store.Now(), Basis: "native executor must be reattached after Studio restart"}
		docs = append(docs, store.Doc{Kind: "device", ID: device.DeviceID, Value: device})
		if e = a.Store.Batch(ctx, docs, "device.restart_isolated", device.DeviceID, nil); e != nil {
			return e
		}
	}
	return nil
}
