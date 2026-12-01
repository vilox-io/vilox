package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/executiontrace"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/webview"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

type Error struct {
	Code        string
	InputID     string
	Settlement  string
	NotAdmitted bool
	Cause       error
}

func (e *Error) Error() string { return e.Code }
func (e *Error) Unwrap() error { return e.Cause }

type Authority struct {
	preparations       map[string]*preparationCall
	connections        map[string]*connectionCall
	live               map[string]map[string]*liveCall
	poisoned           atomic.Bool
	Store              *store.Store
	Evidence           *evidence.Store
	WebViews           *webview.Manager
	AppSources         AppSourceManager
	PreparationSources providers.PreparationSourceLifecycle
	providers          map[string]providers.Provider
	mu                 sync.Mutex
	discovery          deviceLock
	lanes              map[string]*deviceLane
	settle             time.Duration
	lifecycleSettle    time.Duration
	start              time.Time
	studioInstance     string
	// ConnectionChanged is told, after commit, that the same executor was
	// reattached on a new connection generation. It must not block.
	ConnectionChanged func(contracts.Device)
}

func New(s *store.Store, ev *evidence.Store, ps []providers.Provider) *Authority {
	m := map[string]providers.Provider{}
	for _, v := range ps {
		m[v.Platform()] = v
	}
	return &Authority{preparations: map[string]*preparationCall{}, connections: map[string]*connectionCall{}, Store: s, Evidence: ev, providers: m, discovery: deviceLock{token: make(chan struct{}, 1)}, lanes: map[string]*deviceLane{}, live: map[string]map[string]*liveCall{}, settle: 20 * time.Second, lifecycleSettle: 3 * time.Minute, start: time.Now(), studioInstance: store.ID("studio")}
}
func (a *Authority) SetSettleTimeoutForTest(t time.Duration) {
	a.settle = t
	a.lifecycleSettle = t
}
func (a *Authority) deviceLane(id string) *deviceLane {
	a.mu.Lock()
	defer a.mu.Unlock()
	m := a.lanes[id]
	if m == nil {
		m = &deviceLane{state: deviceLock{token: make(chan struct{}, 1)}, native: make(chan struct{}, 1)}
		a.lanes[id] = m
	}
	return m
}
func (a *Authority) lane(id string) *deviceLock { return &a.deviceLane(id).state }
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
	if e = a.Store.Put(ctx, "device", device, "", d); e != nil {
		return d, e
	}
	return d, a.Store.Put(ctx, "device_alias", device, "", map[string]string{"alias": alias})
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
	guards := []store.Doc{}
	if kind == "manual" && d.SessionID != "" {
		policy, revision, err := a.workspaceSnapshot(ctx, workspace)
		if err != nil {
			return contracts.Hold{}, err
		}
		if err = a.requirePreparedAppScope(ctx, d, policy); err != nil {
			return contracts.Hold{}, err
		}
		guards = append(guards, store.Doc{Kind: "workspace", ID: workspace, Workspace: workspace, Expected: &revision, ReadOnly: true})
	}
	h := contracts.Hold{HoldID: store.ID("hold"), DeviceID: device, WorkspaceID: workspace, OwnerID: owner, OwnerKind: kind, Epoch: d.Epoch, SessionID: d.SessionID, State: "active", RenewedAt: store.Now()}
	if kind == "manual" {
		h.PrincipalID = owner
		h.OwnerID = h.HoldID
	}
	if kind == "manual" {
		h.ExpiresAt = time.Now().Add(time.Minute).UTC().Format(time.RFC3339Nano)
	}
	d.HoldID = h.HoldID
	docs := append(guards, store.Doc{Kind: "hold", ID: h.HoldID, Workspace: workspace, Value: h}, store.Doc{Kind: "device", ID: device, Value: d})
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
	return r.InputID == i.InputID && r.PayloadHash == i.PayloadHash && r.Epoch == i.Epoch && r.SessionID == i.SessionID
}
func pending(i contracts.NativeInput) bool {
	return i.Settlement == "running"
}

// Ownership expiry does not quarantine a device. Keep quarantine and old-epoch
// rejection distinct, while preserving the finalizer's existing hold exception.
func inputOwnershipError(h contracts.Hold, d contracts.Device, id string, retiring bool) error {
	if !retiring && (d.Fenced || d.Epoch != h.Epoch) || retiring && d.HoldID != h.HoldID {
		return &Error{Code: "INPUT_FENCED", InputID: id, Settlement: "not_sent", NotAdmitted: true}
	}
	if !retiring && (h.State != "active" || d.HoldID != h.HoldID) {
		return &Error{Code: "HOLD_NOT_ACTIVE", InputID: id, Settlement: "not_sent", NotAdmitted: true}
	}
	return nil
}

func (a *Authority) Input(ctx context.Context, workspace, hold, attempt, id, op string, params map[string]any, sourceID string) (contracts.NativeInput, error) {
	return a.input(ctx, workspace, hold, attempt, id, op, params, sourceID, "", nil, false)
}

// RetireRunApp admits only the finalizer's preclaimed termination of the
// frozen App after managed producers have closed. It keeps the original hold.
func (a *Authority) RetireRunApp(ctx context.Context, workspace, hold, id, app string) (contracts.NativeInput, error) {
	input, err := a.input(ctx, workspace, hold, "", id, "terminate", map[string]any{"app": app}, "", "", nil, true)
	if err == nil || !appRetirementCanUsePlatformManager(err) {
		return input, err
	}
	// An interrupted terminate may be provable through independent evidence:
	// the App's end state does not require the dead executor. Reconcile first;
	// it never dispatches another terminate and leaves an unprovable input
	// untouched for the platform-manager path below.
	if reconciled, ok, reconcileErr := a.retireRunAppReconciled(ctx, workspace, hold, id, app); reconcileErr == nil && ok {
		return reconciled, nil
	}
	managed, managedErr := a.retireRunAppWithPlatformManager(ctx, workspace, hold, id, app)
	if managedErr == nil {
		return managed, nil
	}
	return managed, errors.Join(err, managedErr)
}

func (a *Authority) input(ctx context.Context, workspace, hold, attempt, id, op string, params map[string]any, sourceID, requestHash string, settledState *store.InputState, retiring bool) (contracts.NativeInput, error) {
	if a.poisoned.Load() || a.Store.DispatchError() != nil {
		return contracts.NativeInput{}, errors.New("STUDIO_DURABILITY_UNAVAILABLE")
	}
	h, e := a.Hold(ctx, hold, workspace)
	if e != nil {
		return contracts.NativeInput{}, e
	}
	ctx = executiontrace.BindInput(executiontrace.Bind(ctx, attempt, h.DeviceID), id)
	var settleBudget time.Duration
	var actBudgetErr error
	if op == "act" {
		settleBudget, actBudgetErr = actInputBudget(params)
		if actBudgetErr == nil {
			bounded, cancel := context.WithTimeout(ctx, settleBudget)
			defer cancel()
			ctx = bounded
		}
	}
	// A repeated ID is a query, including when the device or original hold is fenced.
	identity := map[string]any{"operation": op, "params": params}
	if webview.IsInput(op) {
		identity["anchorId"] = sourceID
	} else {
		identity["observationId"] = sourceID
	}
	b, e := json.Marshal(identity)
	if e != nil {
		return contracts.NativeInput{}, e
	}
	hash := digest.Hash(b)
	var prior contracts.NativeInput
	priorErr := func() error {
		queryLane := a.lane(h.DeviceID)
		if err := queryLane.LockContext(ctx); err != nil {
			return err
		}
		defer queryLane.Unlock()
		_, err := a.Store.Get(ctx, "input", id, &prior)
		return err
	}()
	if priorErr == nil {
		if !sameInputRequest(prior, h, attempt, hash, requestHash) {
			return prior, errors.New("INPUT_ID_CONFLICT")
		}
		if pending(prior) || prior.Settlement == "interrupted" {
			return prior, &Error{Code: "NATIVE_EXECUTION_INTERRUPTED", InputID: id, Settlement: prior.Settlement}
		}
		return prior, nil
	}
	if !errors.Is(priorErr, store.ErrNotFound) {
		return prior, priorErr
	}
	if actBudgetErr != nil {
		return contracts.NativeInput{}, actBudgetErr
	}
	preview, e := a.Device(ctx, h.DeviceID)
	if e != nil {
		return contracts.NativeInput{}, e
	}
	if e = inputOwnershipError(h, preview, id, retiring); e != nil {
		return contracts.NativeInput{}, e
	}
	if preview.Readiness["program"].Status != "ready" {
		return contracts.NativeInput{}, errors.New("NATIVE_TRANSPORT_NOT_REATTACHED")
	}
	if preview.ActiveInputID != "" {
		return contracts.NativeInput{}, &Error{Code: "DEVICE_BUSY", InputID: id, NotAdmitted: true, Settlement: "not_sent"}
	}
	if retiring && preview.Fenced {
		e = RequireControl(preview)
	} else {
		preview, e = a.ConfirmControl(ctx, preview)
	}
	if e != nil {
		return contracts.NativeInput{}, e
	}
	releaseNative, e := a.nativeTurn(ctx, h.DeviceID)
	if e != nil {
		return contracts.NativeInput{}, e
	}
	defer releaseNative()
	var scope inputScope
	if retiring {
		scope, e = a.appRetirementPolicy(ctx, workspace, attempt, id, op, sourceID, params, h, preview)
	} else {
		scope, e = a.inputPolicy(ctx, workspace, attempt, h)
	}
	if e != nil {
		return contracts.NativeInput{}, e
	}
	policy := scope.workspace
	app, _ := params["app"].(string)
	configuration, configurationErr := a.iosProxyInput(ctx, workspace, attempt, id, op, app, h, &scope)
	if configurationErr != nil {
		return contracts.NativeInput{}, configurationErr
	}
	if h.OwnerKind == "management" && !configuration {
		management, revision, managementErr := a.managementAppInputPolicy(ctx, workspace, id, op, app, h, preview)
		if managementErr != nil {
			return contracts.NativeInput{}, managementErr
		}
		scope.management = management
		scope.guards = append(scope.guards, store.Doc{Kind: "app_operation", ID: management.OperationID, Workspace: workspace, Expected: &revision, ReadOnly: true})
	}
	if op == "activate" && scope.management == nil && !configuration {
		return contracts.NativeInput{}, errors.New("APP_NATIVE_MANAGEMENT_SCOPE_REQUIRED")
	}

	if scope.management != nil || configuration {
		if e = authorizeManagementApp(policy, preview.Platform, app); e != nil {
			return contracts.NativeInput{}, e
		}
	} else if !inputUsesCapturedApp(op) {
		if app, e = authorizeInputAppScope(policy, preview.Platform, op, app, ""); e != nil {
			return contracts.NativeInput{}, e
		}
	}
	if op != "act" {
		if err := contracts.Validate("input:"+op, params); err != nil {
			return contracts.NativeInput{}, errors.New("INVALID_INPUT_PARAMETERS")
		}
	}
	provider := a.providers[preview.Platform]
	if provider == nil {
		return contracts.NativeInput{}, &Error{Code: "PROVIDER_UNAVAILABLE", NotAdmitted: true, Settlement: "not_sent"}
	}
	if op == "install" || op == "reset" && params["mode"] == "reinstall" {
		artifact, _ := params["artifact"].(string)
		if err := provider.ValidateInstallArtifact(ctx, preview, app, artifact); err != nil {
			return contracts.NativeInput{}, &Error{Code: err.Error(), NotAdmitted: true}
		}
	}
	wireParams := map[string]any{}
	for k, v := range params {
		wireParams[k] = v
	}

	if op != "act" {
		settleBudget, e = a.inputBudget(ctx, h, attempt, op)
		if e != nil {
			return contracts.NativeInput{}, e
		}
	}
	auditPayload := make(map[string]any, len(params))
	for key, value := range params {
		auditPayload[key] = value
	}
	admission := &inputAdmission{authority: a, workspace: workspace, attempt: attempt, id: id, operation: op, sourceID: sourceID, requestHash: requestHash, payloadHash: hash, holder: h, preview: preview, scope: scope, params: params, wireParams: wireParams, auditPayload: auditPayload, app: app, provider: provider, budget: settleBudget, retiring: retiring}
	dispatch, prior, err := admission.admit(ctx)
	if err != nil || dispatch == nil {
		return prior, err
	}
	if dispatch.lifecycle != nil {
		return a.inputLifecycleSource(ctx, workspace, dispatch.holder, dispatch.device, dispatch.input, dispatch.command, dispatch.lifecycle, &admission.scope, settleBudget, settledState)
	}
	defer dispatch.cancel()
	defer a.finishCall(dispatch.device.DeviceID, id, dispatch.call)
	return dispatch.execute(ctx, settledState)
}

// Native screen inputs require a native Observation. DOM inputs instead bind
// their own App-context anchor; both use the same ownership/input ledger.
func RequiresObservation(operation string) bool { return contracts.InputRequiresObservation[operation] }

// Store preserves a successful Commit even when the caller is then cancelled;
// cancelled admission errors describe failed effect-free transactions. A real
// store fault remains fatal even if cancellation happened in the same interval.
func (a *Authority) cancelledAdmission(err error) bool {
	return (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) && a.Store.DispatchError() == nil
}

// Called under the device lane, only before entering any external producer.
func (a *Authority) settleUnsentAdmission(ctx context.Context, workspace string, input contracts.NativeInput, device contracts.Device, cause error) (contracts.NativeInput, error) {
	unsent := input
	unsent.Settlement, unsent.ErrorCode, unsent.FinishedAt = "not_sent", "NATIVE_REQUEST_NOT_SENT", store.Now()
	unsent.Diagnostic = contracts.NativeInputDiagnostic{Stage: "dispatch", Causes: providers.FailureCodes(cause)}
	device.ActiveInputID = ""
	cleanup, done := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer done()
	if err := a.Store.Batch(cleanup, []store.Doc{{Kind: "input", ID: input.InputID, Workspace: workspace, Value: unsent}, {Kind: "device", ID: device.DeviceID, Value: device}}, "input.not_sent", input.InputID, nil); err != nil {
		// Keep the last confirmed dispatch marker query-only until recovery;
		// inability to persist this result never authorizes a replay.
		a.poisoned.Store(true)
		return input, err
	}
	return unsent, &Error{Code: unsent.ErrorCode, InputID: input.InputID, Settlement: unsent.Settlement, NotAdmitted: true, Cause: cause}
}

func (a *Authority) uncertainLocked(workspace string, i contracts.NativeInput) (contracts.NativeInput, error) {
	i = actInputMetadata(i)
	i.Settlement = "interrupted"
	i.FinishedAt = store.Now()
	if i.ErrorCode == "" {
		i.ErrorCode = "NATIVE_EXECUTION_INTERRUPTED"
	}
	d, e := a.Device(context.Background(), i.DeviceID)
	if e == nil {
		d.Fenced = true
		e = a.Store.Batch(context.Background(), []store.Doc{{Kind: "input", ID: i.InputID, Workspace: workspace, Value: i}, {Kind: "device", ID: d.DeviceID, Value: d}}, "input.uncertain", i.InputID, nil)
	}
	if e != nil {
		a.poisoned.Store(true)
		return i, fmt.Errorf("NATIVE_EXECUTION_INTERRUPTED: durable state unavailable; host must stop admission: %w", e)
	}
	return i, &Error{Code: "NATIVE_EXECUTION_INTERRUPTED", InputID: i.InputID, Settlement: i.Settlement}
}

// StopManual binds a human request to the exact manual owner. A delayed old
// request cannot stop a new manual session, Run, or preparation on the device.
func (a *Authority) StopManual(ctx context.Context, workspace, device, expectedHold, principal string) error {
	if expectedHold == "" || principal == "" {
		return errors.New("MANUAL_STOP_OWNER_REQUIRED")
	}
	h, err := a.Hold(ctx, expectedHold, workspace)
	if err != nil {
		return err
	}
	if h.HoldID != expectedHold || h.DeviceID != device || h.WorkspaceID != workspace || h.PrincipalID != principal || h.OwnerKind != "manual" || (h.State != "active" && h.State != "offline_hold" && h.State != "needs_attention") {
		return errors.New("MANUAL_STOP_FORBIDDEN")
	}
	return a.StopOwned(ctx, workspace, h)
}

// StopOwned admits a delayed execution stop only while its exact original
// holder still owns the lane. The caller's earlier reads are not a grant.
func (a *Authority) StopOwned(ctx context.Context, workspace string, expected contracts.Hold) error {
	return a.stopOwned(ctx, workspace, expected, false)
}

// A canceled managed-network client needs its original idle generation for the
// run's final terminate. This check shares the input admission lane: an active
// or unknown native input still takes the original immediate stop/fence path.
func (a *Authority) StopCancelledNetworkOwner(ctx context.Context, workspace string, expected contracts.Hold) error {
	return a.stopOwned(ctx, workspace, expected, true)
}

func (a *Authority) stopOwned(ctx context.Context, workspace string, expected contracts.Hold, cancelledNetwork bool) error {
	if expected.HoldID == "" || expected.DeviceID == "" || expected.OwnerID == "" || expected.WorkspaceID != workspace ||
		(expected.OwnerKind != "run" && expected.OwnerKind != "manual") {
		return errors.New("STOP_OWNER_REQUIRED")
	}
	lane := a.lane(expected.DeviceID)
	lane.Lock()
	d, err := a.Device(ctx, expected.DeviceID)
	if err == nil {
		var hold contracts.Hold
		hold, err = a.Hold(ctx, expected.HoldID, workspace)
		if err == nil && (d.DeviceID != expected.DeviceID || d.HoldID != expected.HoldID || hold.HoldID != expected.HoldID || hold.DeviceID != expected.DeviceID ||
			hold.WorkspaceID != expected.WorkspaceID || hold.OwnerID != expected.OwnerID || hold.OwnerKind != expected.OwnerKind ||
			hold.PrincipalID != expected.PrincipalID || hold.Epoch != expected.Epoch ||
			(hold.State != "active" && hold.State != "offline_hold" && hold.State != "needs_attention")) {
			err = errors.New("STOP_OWNER_CHANGED")
		}
		if err == nil && cancelledNetwork {
			var run contracts.Run
			_, err = a.Store.GetInWorkspace(ctx, "run", expected.OwnerID, workspace, &run)
			if err == nil && expected.OwnerKind != "run" {
				err = errors.New("STOP_OWNER_REQUIRED")
			}
			cancelled := run.CancelRequested || containsString(run.CancelledDeviceIDs, expected.DeviceID)
			if err == nil && cancelled && !d.Fenced && d.ActiveInputID == "" {
				var inputs []contracts.NativeInput
				inputs, err = a.Inputs(ctx, expected.OwnerID)
				unknown := false
				for _, input := range inputs {
					if input.DeviceID == d.DeviceID && pending(input) && !a.releaseResolved(ctx, input) {
						unknown = true
					}
				}
				if err == nil && !unknown {
					lane.Unlock()
					return nil
				}
			}
		}
		if err == nil {
			d, err = a.beginStopLocked(ctx, workspace, d)
		}
	}
	lane.Unlock()
	if err != nil {
		return err
	}
	_, err = a.finishStop(ctx, workspace, d)
	return err
}

func (a *Authority) Inputs(ctx context.Context, owner string) ([]contracts.NativeInput, error) {
	rows, e := a.Store.ListOwned(ctx, "input", "", owner)
	out := []contracts.NativeInput{}
	for _, r := range rows {
		var i contracts.NativeInput
		if err := contracts.DecodeJSON(r, &i); err != nil {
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
	for closureOwner := range owners {
		rows, e := a.Store.ListOwned(ctx, "closure", "", closureOwner)
		if e != nil {
			return false, e
		}
		for _, r := range rows {
			var c contracts.ResourceClosure
			if e = contracts.DecodeJSON(r, &c); e != nil {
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
		if h.OwnerKind == "manual" && sdkUnresolved(i) {
			retired, retireErr := a.retireUnknownSDKInputLocked(ctx, workspace, h, d, i)
			if retireErr != nil {
				return retireErr
			}
			if retired {
				continue
			}
		}
		if i.DeviceID == h.DeviceID && !a.releaseResolved(ctx, i) {
			unknown = true
		}
	}
	clear, e := a.ClosuresClearDevice(ctx, h.OwnerID, h.DeviceID)
	if e != nil {
		return e
	}
	// Releasing an owner requires resolved inputs and closed producers. Fencing
	// controls admission to the native connection, not ownership of a finished
	// task. Keep that fence for explicit preparation/reset after releasing the
	// hold; its presence alone must not create a Release/Prepare deadlock.
	if unknown || !clear {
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
		d.ActiveInputID = ""
		d.Fenced = false
	}
	return a.Store.Batch(ctx, []store.Doc{{Kind: "closure", ID: hold, Workspace: workspace, Value: contracts.ResourceClosure{ResourceID: hold, Kind: "device_hold", OwnerScope: h.OwnerKind, OwnerID: h.OwnerID, DeviceID: h.DeviceID, Critical: true, RequiredForVerdict: true, Status: "closed", ProofRef: h.ReleaseProof}}, {Kind: "hold", ID: hold, Workspace: workspace, Value: h}, {Kind: "device", ID: d.DeviceID, Value: d}}, "hold.released", hold, map[string]any{"proof": h.ReleaseProof})
}

var ErrOwnerResourcesUnresolved = errors.New("CRITICAL_RESOURCE_UNRESOLVED")
