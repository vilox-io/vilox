package authority

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"reflect"
	"sort"
	"strconv"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/proxyroute/iospreparation"
	uiselect "dev.vilox/engine/internal/selector"
	"dev.vilox/engine/internal/store"
)

const iosProxySettingsApp = "com.apple.Preferences"
const iosProxyPhaseKind = "ios_proxy_configuration_phase"
const iosProxyActiveKind = "ios_proxy_configuration_active"

// This policy exists only after the private phase/journal/owner admission.
// Never mutate the workspace or its frozen Run definition to configure iOS.
func iosProxyPolicy(policy contracts.Workspace) contracts.Workspace {
	allowed := make(map[string][]string, len(policy.AllowedApps)+1)
	for platform, apps := range policy.AllowedApps {
		allowed[platform] = append([]string{}, apps...)
	}
	for _, app := range providers.SystemConfigurationApps("ios") {
		if app != policy.Apps["ios"] && !containsString(allowed["ios"], app) {
			allowed["ios"] = append(allowed["ios"], app)
		}
	}
	policy.AllowedApps = allowed
	return policy
}

func iosProxyFailure(code string) error { return &Error{Code: code} }

type iosProxyPhaseKey struct{}
type iosProxyPhaseContext struct{ ID string }

// A retained action query has no execution authority. Bind this private read
// to the exact original input record across both reconciliation CAS barriers.
type iosProxyReconciliationKey struct{}
type iosProxyReconciliationContext struct {
	PhaseID, InputID, OriginalHash, Sequence string
}

type iosProxyStep struct {
	ID       string          `json:"id"`
	Kind     string          `json:"kind"`
	Request  json.RawMessage `json:"request"`
	InputID  string          `json:"inputId"`
	Finished bool            `json:"finished"`
}
type iosProxyPhase struct {
	Request            iospreparation.PhysicalPhaseRequest `json:"request"`
	Native             contracts.Device                    `json:"native"`
	HoldID             string                              `json:"holdId"`
	OwnHold            bool                                `json:"ownHold"`
	StartedAt          string                              `json:"startedAt"`
	FinishedAt         string                              `json:"finishedAt,omitempty"`
	Steps              []iosProxyStep                      `json:"steps"`
	ObservationRefs    []string                            `json:"observationRefs"`
	Result             *iospreparation.PhysicalPhaseResult `json:"result,omitempty"`
	Quiescent          bool                                `json:"quiescent"`
	InputRefs          []string                            `json:"inputRefs"`
	SavedWritePossible bool                                `json:"savedWritePossible"`
}
type iosProxyActive struct {
	PhaseID     string `json:"phaseId"`
	WorkspaceID string `json:"workspaceId"`
	Active      bool   `json:"active"`
}
type iosProxyPreparation struct {
	Record  iospreparation.Record `json:"record"`
	Claimed bool                  `json:"claimed"`
}
type iosProxyPlatform struct{ authority *Authority }

// IOSProxyConfigurationPlatform uses the same retained observations, Act
// children and native input journal as other Authority callers. It owns no SDK
// transport and grants no workspace or Settings permission itself.
func (a *Authority) IOSProxyConfigurationPlatform() iospreparation.PhysicalPlatform {
	return &iosProxyPlatform{a}
}

func (a *Authority) iosProxyPreparationGuard(ctx context.Context, request iospreparation.PhysicalPhaseRequest) (store.Doc, error) {
	var document iosProxyPreparation
	revision, err := a.Store.GetInWorkspace(ctx, "ios_capture_preparation", request.PlanID, request.Binding.WorkspaceID, &document)
	if err != nil {
		return store.Doc{}, err
	}
	record := document.Record
	if record.Plan.ID != request.PlanID || record.Plan.Scope != iospreparation.PhysicalSettingsScope ||
		record.Plan.Hash != request.PlanHash || record.Plan.Hash != iospreparation.PlanHash(record.Plan) ||
		record.Plan.Binding != request.Binding || record.Plan.BindingHash != iospreparation.BindingHash(request.Binding) ||
		record.PhysicalPhase == nil || !reflect.DeepEqual(record.PhysicalPhase.Request, request) || record.PhysicalPhase.Result != nil ||
		request.Kind != "inspect" && !document.Claimed {
		return store.Doc{}, iosProxyFailure("IOS_PROXY_CONFIGURATION_PHASE_OWNER_CHANGED")
	}
	return store.Doc{Kind: "ios_capture_preparation", ID: request.PlanID, Workspace: request.Binding.WorkspaceID, Expected: &revision, ReadOnly: true}, nil
}

func iosProxyBoundDevice(d contracts.Device, b iospreparation.Binding) bool {
	return d.DeviceID == b.DeviceID && d.Platform == "ios" && d.Kind == "physical" && d.PlatformIdentityRef == b.PlatformIdentity &&
		d.DebugTarget == b.DebugTarget && d.BootIdentity == b.BootIdentity && d.ConnectionGeneration == b.ConnectionGeneration &&
		d.SessionID != "" && d.PreparationID != "" && d.Readiness["program"].Status == "ready" && !d.Fenced
}

// Every Settings child is still bound to the explicit capture grant and,
// for a Run phase, the original attempt/endpoint/hold. Cancellation permits
// only restoring that endpoint, never another switch or business input.
func (a *Authority) iosProxyOwnerGuards(ctx context.Context, request iospreparation.PhysicalPhaseRequest, h *contracts.Hold) ([]store.Doc, error) {
	b := request.Binding
	guards := []store.Doc{}
	if request.Kind != "inspect" {
		var session contracts.NetworkSession
		sr, err := a.Store.GetInWorkspace(ctx, "network_session", b.SessionID, b.WorkspaceID, &session)
		if err != nil {
			return nil, err
		}
		key := "ios-wifi-proxy-plan:" + request.PlanID + ":" + request.PlanHash
		capture := session.Capture
		if session.SessionID != b.SessionID || session.DeviceID != b.DeviceID || session.WorkspaceID != b.WorkspaceID || capture.ScopeHash == "" || capture.Grant.ScopeHash != capture.ScopeHash || !reflect.DeepEqual(capture.Scope, capture.Grant.Scope) || !containsString(capture.Grant.Scope.ResourceKeys, key) {
			return nil, iosProxyFailure("IOS_PROXY_CONFIGURATION_PLAN_GRANT_REQUIRED")
		}
		guards = append(guards, store.Doc{Kind: "network_session", ID: b.SessionID, Workspace: b.WorkspaceID, Expected: &sr, ReadOnly: true})
	}
	if request.AttemptID == "" {
		if request.EndpointID != "" {
			return nil, iosProxyFailure("IOS_PROXY_CONFIGURATION_ENDPOINT_OWNER_CHANGED")
		}
		return guards, nil
	}
	if request.EndpointID == "" {
		return nil, iosProxyFailure("IOS_PROXY_CONFIGURATION_ENDPOINT_OWNER_CHANGED")
	}
	var attempt contracts.Attempt
	ar, err := a.Store.GetInWorkspace(ctx, "attempt", request.AttemptID, b.WorkspaceID, &attempt)
	if err != nil {
		return nil, err
	}
	var run contracts.Run
	rr, err := a.Store.GetInWorkspace(ctx, "run", attempt.RunID, b.WorkspaceID, &run)
	if err != nil {
		return nil, err
	}
	cleanup := request.Kind == "detach" || request.Kind == "restore"
	if attempt.SealedAt != "" || attempt.DeviceID != b.DeviceID || run.WorkspaceID != b.WorkspaceID || run.SealedAt != "" || !cleanup && (run.CancelRequested || containsString(run.CancelledDeviceIDs, b.DeviceID)) || h != nil && (h.HoldID != attempt.HoldID || h.OwnerKind != "run" || h.OwnerID != run.RunID) {
		return nil, iosProxyFailure("IOS_PROXY_CONFIGURATION_ATTEMPT_OWNER_CHANGED")
	}
	var endpoint contracts.NetworkAttemptEndpoint
	er, err := a.Store.GetInWorkspace(ctx, "network_endpoint", request.EndpointID, b.WorkspaceID, &endpoint)
	if err != nil {
		return nil, err
	}
	if endpoint.EndpointID != request.EndpointID || endpoint.SessionID != b.SessionID || endpoint.DeviceID != b.DeviceID || endpoint.AttemptID != attempt.AttemptID || endpoint.RunID != run.RunID || endpoint.BindingID != attempt.BindingID || endpoint.PlatformIdentityRef != b.PlatformIdentity || endpoint.State != "active" && !(cleanup && endpoint.State == "closing") {
		return nil, iosProxyFailure("IOS_PROXY_CONFIGURATION_ENDPOINT_OWNER_CHANGED")
	}
	if desired := request.Desired; (request.Kind == "apply" || request.Kind == "switch") && desired != nil && desired.Proxy.Mode == "manual" {
		if desired.Proxy.Server == nil || desired.Proxy.Port == nil || net.JoinHostPort(*desired.Proxy.Server, *desired.Proxy.Port) != endpoint.ProxyAddress {
			return nil, iosProxyFailure("IOS_PROXY_ENDPOINT_MISMATCH")
		}
	}
	guards = append(guards, store.Doc{Kind: "attempt", ID: attempt.AttemptID, Workspace: b.WorkspaceID, Expected: &ar, ReadOnly: true}, store.Doc{Kind: "run", ID: run.RunID, Workspace: b.WorkspaceID, Expected: &rr, ReadOnly: true}, store.Doc{Kind: "network_endpoint", ID: endpoint.EndpointID, Workspace: b.WorkspaceID, Expected: &er, ReadOnly: true})
	return guards, nil
}

// Called by inputPolicy and again at both original FULL barriers. The marker
// excludes other producers even when configuration temporarily shares an
// exact Run hold; a business input cannot interleave with a Settings editor.
func (a *Authority) iosProxyScope(ctx context.Context, workspace string, h contracts.Hold) ([]store.Doc, bool, error) {
	var active iosProxyActive
	ar, err := a.Store.Get(ctx, iosProxyActiveKind, h.DeviceID, &active)
	identity, configuration := ctx.Value(iosProxyPhaseKey{}).(iosProxyPhaseContext)
	if errors.Is(err, store.ErrNotFound) && !configuration {
		return nil, false, nil
	}
	if err != nil {
		return nil, configuration, err
	}
	guard := store.Doc{Kind: iosProxyActiveKind, ID: h.DeviceID, Expected: &ar, ReadOnly: true}
	if !configuration {
		if active.Active {
			return nil, false, iosProxyFailure("IOS_PROXY_CONFIGURATION_ACTIVE")
		}
		return []store.Doc{guard}, false, nil
	}
	var phase iosProxyPhase
	pr, err := a.Store.GetInWorkspace(ctx, iosProxyPhaseKind, identity.ID, workspace, &phase)
	if err != nil {
		return nil, true, err
	}
	if !active.Active || active.PhaseID != identity.ID || active.WorkspaceID != workspace || phase.FinishedAt != "" ||
		phase.HoldID != h.HoldID || phase.Request.AttemptID == "" && (h.OwnerKind != "management" || h.OwnerID != identity.ID) ||
		phase.Request.AttemptID != "" && h.OwnerKind != "run" {
		return nil, true, iosProxyFailure("IOS_PROXY_CONFIGURATION_HOLD_CHANGED")
	}
	device, err := a.Device(ctx, h.DeviceID)
	if err != nil {
		return nil, true, err
	}
	if !sameControlConnection(phase.Native, device) || phase.Native.Epoch != device.Epoch || !iosProxyBoundDevice(device, phase.Request.Binding) ||
		device.HoldID != h.HoldID || h.State != "active" || h.SessionID != device.SessionID || h.Epoch != device.Epoch {
		return nil, true, iosProxyFailure("IOS_PROXY_CONFIGURATION_NATIVE_CHANGED")
	}
	plan, err := a.iosProxyPreparationGuard(ctx, phase.Request)
	if err != nil {
		return nil, true, err
	}
	owners, err := a.iosProxyOwnerGuards(ctx, phase.Request, &h)
	if err != nil {
		return nil, true, err
	}
	return append(owners, guard, store.Doc{Kind: iosProxyPhaseKind, ID: identity.ID, Workspace: workspace, Expected: &pr, ReadOnly: true}, plan), true, nil
}

func (a *Authority) iosProxyInput(ctx context.Context, workspace, attempt, id, operation, app string, h contracts.Hold, scope *inputScope) (bool, error) {
	identity, ok := ctx.Value(iosProxyPhaseKey{}).(iosProxyPhaseContext)
	if !ok {
		return false, nil
	}
	guards, _, err := a.iosProxyScope(ctx, workspace, h)
	if err != nil {
		return true, err
	}
	var phase iosProxyPhase
	if _, err = a.Store.GetInWorkspace(ctx, iosProxyPhaseKind, identity.ID, workspace, &phase); err != nil {
		return true, err
	}
	if phase.Request.AttemptID != attempt || app != iosProxySettingsApp || len(phase.Steps) == 0 {
		return true, iosProxyFailure("IOS_PROXY_CONFIGURATION_INPUT_SCOPE")
	}
	step := phase.Steps[len(phase.Steps)-1]
	if step.Finished || step.InputID != id || operation != "act" && operation != "activate" || operation == "activate" && step.Kind != "activate" {
		return true, iosProxyFailure("IOS_PROXY_CONFIGURATION_CHILD_CHANGED")
	}
	if operation == "act" {
		var native contracts.NativeOperationJournal
		nr, err := a.Store.GetInWorkspace(ctx, "native_operation", step.ID, workspace, &native)
		if err != nil {
			return true, err
		}
		var expected, actual any
		if json.Unmarshal(step.Request, &expected) != nil || json.Unmarshal(native.Request, &actual) != nil || !reflect.DeepEqual(expected, actual) ||
			native.HoldID != h.HoldID || native.AttemptID != attempt || native.Kind != step.Kind || native.Outcome.Status != "running" ||
			len(native.Outcome.InputRefs) != 1 || native.Outcome.InputRefs[0] != id {
			return true, iosProxyFailure("IOS_PROXY_CONFIGURATION_CHILD_CHANGED")
		}
		guards = append(guards, store.Doc{Kind: "native_operation", ID: step.ID, Workspace: workspace, Expected: &nr, ReadOnly: true})
	}
	scope.guards = append(scope.guards, guards...)
	return true, nil
}

func (p *iosProxyPlatform) RunPhase(ctx context.Context, request iospreparation.PhysicalPhaseRequest) (iospreparation.PhysicalPhaseResult, error) {
	a := p.authority
	// One lifecycle lane per device joins an original phase producer before a
	// query may finish it. It is separate from the nested device state/native
	// lanes; the lock order is phase lifecycle, then device state.
	lifecycle := a.lane(iosProxyPhaseKind + ":" + request.Binding.DeviceID)
	if err := lifecycle.LockContext(ctx); err != nil {
		return iospreparation.PhysicalPhaseResult{}, err
	}
	defer lifecycle.Unlock()
	var prior iosProxyPhase
	if revision, err := a.Store.GetInWorkspace(ctx, iosProxyPhaseKind, request.PhaseID, request.Binding.WorkspaceID, &prior); err == nil {
		if !reflect.DeepEqual(prior.Request, request) {
			return iospreparation.PhysicalPhaseResult{}, iosProxyFailure("IOS_PROXY_CONFIGURATION_PHASE_ID_CONFLICT")
		}
		if prior.Result != nil {
			if prior.Result.State == "unknown" && !prior.Quiescent && prior.FinishedAt != "" {
				// The original producer has returned. Query only its reserved
				// children and release its own hold; never issue Settings I/O.
				runner := &iosProxyRunner{a: a, phase: prior, revision: revision, ctx: ctx}
				if err := runner.reconcileChildren(); err != nil {
					return *prior.Result, err
				}
				return runner.finish(prior.Result.Snapshot, iosProxyFailure(prior.Result.ErrorCode), false)
			}
			return *prior.Result, nil
		}
		runner := &iosProxyRunner{a: a, phase: prior, revision: revision, ctx: ctx}
		closed, err := runner.orphanedSourceClosed()
		if err != nil {
			return iosProxyPhaseResult(prior, "unknown", "IOS_PROXY_CONFIGURATION_PHASE_UNCONFIRMED"), err
		}
		if closed {
			return runner.finish(nil, iosProxyFailure("IOS_PROXY_CONFIGURATION_PHASE_UNCONFIRMED"), true)
		}
		return iosProxyPhaseResult(prior, "unknown", "IOS_PROXY_CONFIGURATION_PHASE_UNCONFIRMED"), nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return iospreparation.PhysicalPhaseResult{}, err
	}
	if request.PhaseID == "" || request.PlanID == "" || request.PlanHash == "" || request.Binding.WorkspaceID == "" {
		return iospreparation.PhysicalPhaseResult{}, iospreparation.ErrInvalid
	}
	switch request.Kind {
	case "inspect", "apply", "verify", "switch", "detach", "restore":
	default:
		return iospreparation.PhysicalPhaseResult{}, iospreparation.ErrInvalid
	}
	// A standalone configuration phase owns one lifecycle budget. Otherwise
	// each read falls back to the transport cap, even while an SDK snapshot is
	// still progressing. Run-owned phases retain their existing deadline.
	if _, bounded := ctx.Deadline(); !bounded {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, a.lifecycleSettle)
		defer cancel()
	}
	runner := &iosProxyRunner{a: a, phase: iosProxyPhase{Request: request, Steps: []iosProxyStep{}, ObservationRefs: []string{}, StartedAt: store.Now()}, ctx: context.WithValue(ctx, iosProxyPhaseKey{}, iosProxyPhaseContext{request.PhaseID})}
	if err := runner.admit(ctx); err != nil {
		return runner.rejectAdmission(ctx, err)
	}
	snapshot, runErr := runner.execute()
	return runner.finish(snapshot, runErr, false)
}

type iosProxyRunner struct {
	a        *Authority
	phase    iosProxyPhase
	revision int64
	ctx      context.Context
	observed contracts.Observation
	network  string
}

// The lifecycle lane has joined any local RunPhase caller. A persisted nil
// result alone says nothing about a lost producer: require the original
// executor's closed process chain and native-session closure before finishing
// only its journal. The source fence and original input-scope guards also
// prevent a late host caller from admitting another Settings input.
func (r *iosProxyRunner) orphanedSourceClosed() (bool, error) {
	phase, b := r.phase, r.phase.Request.Binding
	if !phase.OwnHold || phase.HoldID == "" || phase.Result != nil || phase.Quiescent || phase.FinishedAt != "" ||
		phase.Request.AttemptID != "" || phase.Request.EndpointID != "" || phase.Native.Platform != "ios" ||
		phase.Native.Kind != "physical" || phase.Native.PreparationID == "" || phase.Native.SessionID == "" {
		return false, nil
	}
	lane := r.a.lane(b.DeviceID)
	if err := lane.LockContext(r.ctx); err != nil {
		return false, err
	}
	defer lane.Unlock()
	closed, err := r.a.nativeSessionClosure(r.ctx, phase.Native)
	if err != nil || !nativeSessionClosed(closed, phase.Native.DeviceID, phase.Native.SessionID) {
		return false, err
	}
	original := phase.Native
	original.Fenced = true
	if _, retired, err := r.a.closedExecutorSource(r.ctx, original); err != nil || !retired {
		return false, err
	}
	device, err := r.a.Device(r.ctx, b.DeviceID)
	if err != nil {
		return false, err
	}
	hold, err := r.a.Hold(r.ctx, phase.HoldID, b.WorkspaceID)
	if err != nil {
		return false, err
	}
	if phase.Native.DeviceID != b.DeviceID || phase.Native.PlatformIdentityRef != b.PlatformIdentity ||
		phase.Native.DebugTarget != b.DebugTarget || phase.Native.BootIdentity != b.BootIdentity || phase.Native.ConnectionGeneration != b.ConnectionGeneration ||
		!samePinnedControlConnection(phase.Native, device) || phase.Native.Epoch != device.Epoch || !device.Fenced || device.ActiveInputID != "" ||
		hold.HoldID != phase.HoldID || hold.WorkspaceID != b.WorkspaceID || hold.DeviceID != b.DeviceID ||
		hold.OwnerKind != "management" || hold.OwnerID != phase.Request.PhaseID || hold.SessionID != phase.Native.SessionID || hold.Epoch != phase.Native.Epoch ||
		(hold.State != "active" && hold.State != "needs_attention" && hold.State != "offline_hold" && hold.State != "released") ||
		(hold.State == "released" && (hold.ReleaseProof == "" || device.HoldID != "")) || (hold.State != "released" && device.HoldID != hold.HoldID) {
		return false, iosProxyFailure("IOS_PROXY_CONFIGURATION_PHASE_OWNER_CHANGED")
	}
	if _, err := r.a.iosProxyPreparationGuard(r.ctx, phase.Request); err != nil {
		return false, err
	}
	var active iosProxyActive
	if _, err := r.a.Store.Get(r.ctx, iosProxyActiveKind, b.DeviceID, &active); err != nil {
		return false, err
	}
	if !active.Active || active.PhaseID != phase.Request.PhaseID || active.WorkspaceID != b.WorkspaceID {
		return false, iosProxyFailure("IOS_PROXY_CONFIGURATION_PHASE_OWNER_CHANGED")
	}
	for index, step := range phase.Steps {
		id := "ios_proxy_step_" + digest.Hash([]byte(phase.Request.PhaseID+":"+strconv.Itoa(index)))
		inputID, operation := id, "activate"
		if step.Kind == "action" || step.Kind == "scroll" {
			inputID, operation = "native_child_"+digest.Hash([]byte(id+":0")), "act"
		} else if step.Kind != "activate" {
			return false, iosProxyFailure("IOS_PROXY_CONFIGURATION_CHILD_CHANGED")
		}
		if step.ID != id || step.InputID != inputID {
			return false, iosProxyFailure("IOS_PROXY_CONFIGURATION_CHILD_CHANGED")
		}
		var input contracts.NativeInput
		_, err := r.a.Store.GetInWorkspace(r.ctx, "input", step.InputID, b.WorkspaceID, &input)
		if errors.Is(err, store.ErrNotFound) && !step.Finished {
			continue // The reserved child was never admitted; do not create it.
		}
		if err != nil {
			return false, err
		}
		if input.InputID != inputID || input.OwnerID != hold.OwnerID || input.HoldID != phase.HoldID || input.DeviceID != b.DeviceID ||
			input.AttemptID != "" || input.SessionID != phase.Native.SessionID || input.Epoch != phase.Native.Epoch || input.Operation != operation ||
			!r.a.releaseResolved(r.ctx, input) {
			return false, iosProxyFailure("IOS_PROXY_CONFIGURATION_INPUT_UNCONFIRMED")
		}
	}
	return true, nil
}

// Only an exited phase producer may query its recorded children. A closed
// original native producer already supplies releaseResolved proof; never use
// a replacement session to ask about an action from that retired source.
func (r *iosProxyRunner) reconcileChildren() error {
	for _, step := range r.phase.Steps {
		var input contracts.NativeInput
		_, err := r.a.Store.GetInWorkspace(r.ctx, "input", step.InputID, r.phase.Request.Binding.WorkspaceID, &input)
		if errors.Is(err, store.ErrNotFound) && !step.Finished {
			continue
		}
		if err != nil {
			return err
		}
		if input.InputID != step.InputID || input.HoldID != r.phase.HoldID || input.DeviceID != r.phase.Native.DeviceID || input.AttemptID != r.phase.Request.AttemptID || input.SessionID != r.phase.Native.SessionID || input.Epoch != r.phase.Native.Epoch {
			return iosProxyFailure("IOS_PROXY_CONFIGURATION_CHILD_CHANGED")
		}
		if r.a.releaseResolved(r.ctx, input) {
			continue
		}
		if input.Operation != "act" || input.Settlement != "interrupted" {
			return iosProxyFailure("IOS_PROXY_CONFIGURATION_INPUT_UNCONFIRMED")
		}
		var session contracts.NetworkSession
		if _, err = r.a.Store.GetInWorkspace(r.ctx, "network_session", r.phase.Request.Binding.SessionID, r.phase.Request.Binding.WorkspaceID, &session); err != nil {
			return err
		}
		principal := session.Owner.PrincipalID
		if session.Owner.Kind == "run" {
			principal = session.Handover.ManualOwner.PrincipalID
		}
		hash, err := actOriginalHash(input)
		if err != nil {
			return err
		}
		ctx := context.WithValue(r.ctx, iosProxyReconciliationKey{}, iosProxyReconciliationContext{
			PhaseID: r.phase.Request.PhaseID, InputID: input.InputID, OriginalHash: hash, Sequence: input.Sequence,
		})
		// One read of the original ledger; running/unknown remains unresolved.
		// ReconcileInput imports only a proven terminal effect, never Execute.
		queryCtx, cancel := context.WithTimeout(ctx, providers.NativeReadTimeout)
		_, err = r.a.ReconcileInput(queryCtx, r.phase.Request.Binding.WorkspaceID, principal, input.InputID, 0)
		cancel()
		if err != nil {
			return err
		}
	}
	return nil
}

func (a *Authority) iosProxyReconciliationGuards(ctx context.Context, workspace, principalID string, input contracts.NativeInput, holder contracts.Hold) ([]store.Doc, error) {
	identity, ok := ctx.Value(iosProxyReconciliationKey{}).(iosProxyReconciliationContext)
	hash, err := actOriginalHash(input)
	if err != nil {
		return nil, err
	}
	payload, known := input.Payload.(map[string]any)
	if !ok || !known || identity.InputID != input.InputID || identity.OriginalHash != hash || identity.Sequence != input.Sequence || input.Operation != "act" || input.Settlement != "interrupted" || payload["app"] != iosProxySettingsApp {
		return nil, iosProxyFailure("IOS_PROXY_CONFIGURATION_CHILD_CHANGED")
	}
	var phase iosProxyPhase
	pr, err := a.Store.GetInWorkspace(ctx, iosProxyPhaseKind, identity.PhaseID, workspace, &phase)
	if err != nil {
		return nil, err
	}
	b := phase.Request.Binding
	if phase.Request.PhaseID != identity.PhaseID || b.WorkspaceID != workspace || phase.FinishedAt == "" || phase.Result == nil || phase.Result.State != "unknown" || phase.Quiescent || phase.HoldID != holder.HoldID ||
		input.OwnerID != holder.OwnerID || input.HoldID != holder.HoldID || input.DeviceID != b.DeviceID || input.AttemptID != phase.Request.AttemptID || input.SessionID != phase.Native.SessionID || input.Epoch != phase.Native.Epoch ||
		holder.State != "active" || holder.DeviceID != b.DeviceID || holder.SessionID != input.SessionID || holder.Epoch != input.Epoch ||
		phase.OwnHold && (phase.Request.AttemptID != "" || holder.OwnerKind != "management" || holder.OwnerID != identity.PhaseID) || !phase.OwnHold && (phase.Request.AttemptID == "" || holder.OwnerKind != "run") {
		return nil, iosProxyFailure("IOS_PROXY_CONFIGURATION_PHASE_OWNER_CHANGED")
	}
	var active iosProxyActive
	ar, err := a.Store.Get(ctx, iosProxyActiveKind, b.DeviceID, &active)
	if err != nil {
		return nil, err
	}
	if !active.Active || active.PhaseID != identity.PhaseID || active.WorkspaceID != workspace {
		return nil, iosProxyFailure("IOS_PROXY_CONFIGURATION_PHASE_OWNER_CHANGED")
	}
	plan, err := a.iosProxyPreparationGuard(ctx, phase.Request)
	if err != nil {
		return nil, err
	}
	owners, err := a.iosProxyOwnerGuards(ctx, phase.Request, &holder)
	if err != nil {
		return nil, err
	}
	var session contracts.NetworkSession
	sr, err := a.Store.GetInWorkspace(ctx, "network_session", b.SessionID, workspace, &session)
	if err != nil {
		return nil, err
	}
	manualOwner := session.Owner.Kind == "manual" && session.Owner.PrincipalID == principalID && phase.OwnHold
	runOwner := session.Owner.Kind == "run" && session.Owner.RunID == holder.OwnerID && session.Handover.ManualOwner.PrincipalID == principalID && !phase.OwnHold
	if session.SessionID != b.SessionID || session.WorkspaceID != workspace || session.DeviceID != b.DeviceID || session.RouteID != b.RouteID || session.Capture.Facts.IosPlanID != phase.Request.PlanID || !manualOwner && !runOwner {
		return nil, iosProxyFailure("IOS_PROXY_CONFIGURATION_PHASE_OWNER_CHANGED")
	}
	device, err := a.Device(ctx, b.DeviceID)
	if err != nil {
		return nil, err
	}
	// Own-hold phases snapshot Native before Acquire. Bind that original
	// source to the phase's admitted hold, not the pre-Acquire empty hold.
	expectedDevice := phase.Native
	expectedDevice.HoldID = holder.HoldID
	sequence, err := strconv.ParseInt(input.Sequence, 10, 64)
	if err != nil || sequence < 1 || strconv.FormatInt(sequence, 10) != input.Sequence || device.NativeSequence < sequence || !sameRecoveryGeneration(expectedDevice, device) ||
		device.BootIdentity != b.BootIdentity || device.ConnectionGeneration != b.ConnectionGeneration || device.DebugTarget != b.DebugTarget || device.Epoch != input.Epoch ||
		device.ActiveInputID != input.InputID && (device.ActiveInputID != "" || !a.actReleaseResolved(ctx, input)) {
		return nil, iosProxyFailure("IOS_PROXY_CONFIGURATION_NATIVE_CHANGED")
	}
	var chosen *iosProxyStep
	for index := range phase.Steps {
		step := &phase.Steps[index]
		if step.InputID != input.InputID {
			continue
		}
		if chosen != nil || step.Finished || step.Kind != "action" && step.Kind != "scroll" || step.InputID != "native_child_"+digest.Hash([]byte(step.ID+":0")) {
			return nil, iosProxyFailure("IOS_PROXY_CONFIGURATION_CHILD_CHANGED")
		}
		chosen = step
	}
	if chosen == nil {
		return nil, iosProxyFailure("IOS_PROXY_CONFIGURATION_CHILD_CHANGED")
	}
	var native contracts.NativeOperationJournal
	nr, err := a.Store.GetInWorkspace(ctx, "native_operation", chosen.ID, workspace, &native)
	if err != nil {
		return nil, err
	}
	var expected, actual any
	requestHash, err := a.InputRequestHash(workspace, map[string]any{"kind": chosen.Kind, "request": chosen.Request})
	if err != nil {
		return nil, err
	}
	authoredHash, err := a.InputRequestHash(workspace, map[string]any{"nativeOperationId": chosen.ID, "requestHash": requestHash, "child": 0, "operation": "act"})
	if err != nil {
		return nil, err
	}
	if json.Unmarshal(chosen.Request, &expected) != nil || json.Unmarshal(native.Request, &actual) != nil || !reflect.DeepEqual(expected, actual) ||
		native.OperationID != chosen.ID || native.WorkspaceID != workspace || native.HoldID != holder.HoldID || native.DeviceID != b.DeviceID || native.AttemptID != input.AttemptID || native.Kind != chosen.Kind ||
		native.FinishedAt == "" || native.Outcome.Status != "interrupted" || len(native.Outcome.InputRefs) != 1 || native.Outcome.InputRefs[0] != input.InputID || native.RequestHash != requestHash || input.AuthoredRequestHash != authoredHash || input.PayloadHash == "" {
		return nil, iosProxyFailure("IOS_PROXY_CONFIGURATION_CHILD_CHANGED")
	}
	guards := []store.Doc{plan,
		{Kind: iosProxyPhaseKind, ID: identity.PhaseID, Workspace: workspace, Expected: &pr, ReadOnly: true},
		{Kind: iosProxyActiveKind, ID: b.DeviceID, Expected: &ar, ReadOnly: true},
		{Kind: "network_session", ID: b.SessionID, Workspace: workspace, Expected: &sr, ReadOnly: true},
		{Kind: "native_operation", ID: chosen.ID, Workspace: workspace, Expected: &nr, ReadOnly: true},
	}
	return append(guards, owners...), nil
}

func (r *iosProxyRunner) admit(ctx context.Context) error {
	b := r.phase.Request.Binding
	lane := r.a.lane(b.DeviceID)
	lane.Lock()
	defer lane.Unlock()
	planGuard, err := r.a.iosProxyPreparationGuard(ctx, r.phase.Request)
	if err != nil {
		return err
	}
	var d contracts.Device
	dr, err := r.a.Store.Get(ctx, "device", b.DeviceID, &d)
	if err != nil {
		return err
	}
	if !iosProxyBoundDevice(d, b) || d.ActiveInputID != "" {
		return iosProxyFailure("IOS_PROXY_CONFIGURATION_NATIVE_UNAVAILABLE")
	}
	policy, wr, err := r.a.workspaceSnapshot(ctx, b.WorkspaceID)
	if err != nil {
		return err
	}
	policy = iosProxyPolicy(policy)
	if err = r.a.requirePreparedAppScope(ctx, d, policy); err != nil {
		return err
	}
	if cap := d.Capabilities["activate"]; cap.Status != "available" || cap.CertaintyMode != "native_rpc" {
		return iosProxyFailure("IOS_PROXY_CONFIGURATION_NATIVE_UNAVAILABLE")
	}
	owners, err := r.a.iosProxyOwnerGuards(ctx, r.phase.Request, nil)
	if err != nil {
		return err
	}
	docs := append(owners, planGuard, store.Doc{Kind: "workspace", ID: b.WorkspaceID, Workspace: b.WorkspaceID, Expected: &wr, ReadOnly: true}, store.Doc{Kind: "device", ID: b.DeviceID, Expected: &dr, ReadOnly: true})
	if previous := r.phase.Request.ReconcilesPhaseID; previous != "" {
		var source iosProxyPhase
		sr, err := r.a.Store.GetInWorkspace(ctx, iosProxyPhaseKind, previous, b.WorkspaceID, &source)
		if err != nil {
			return err
		}
		if !source.Quiescent || source.FinishedAt == "" || source.Result == nil || source.Request.PlanID != r.phase.Request.PlanID || source.Request.Binding != b {
			return iosProxyFailure("IOS_PROXY_CONFIGURATION_PREVIOUS_PRODUCER_UNRESOLVED")
		}
		if source.OwnHold && source.HoldID != "" {
			h, e := r.a.Hold(ctx, source.HoldID, b.WorkspaceID)
			if e != nil {
				return e
			}
			if h.OwnerID != previous || h.State != "released" || h.ReleaseProof == "" {
				return iosProxyFailure("IOS_PROXY_CONFIGURATION_PREVIOUS_PRODUCER_UNRESOLVED")
			}
		}
		for _, step := range source.Steps {
			var input contracts.NativeInput
			_, e := r.a.Store.GetInWorkspace(ctx, "input", step.InputID, b.WorkspaceID, &input)
			if e == nil && !r.a.releaseResolved(ctx, input) {
				return iosProxyFailure("IOS_PROXY_CONFIGURATION_PREVIOUS_PRODUCER_UNRESOLVED")
			}
			if errors.Is(e, store.ErrNotFound) && step.Finished {
				return iosProxyFailure("IOS_PROXY_CONFIGURATION_CHILD_UNAVAILABLE")
			}
			if e != nil && !errors.Is(e, store.ErrNotFound) {
				return e
			}
		}
		docs = append(docs, store.Doc{Kind: iosProxyPhaseKind, ID: previous, Workspace: b.WorkspaceID, Expected: &sr, ReadOnly: true})
	}
	r.phase.Native = d
	if attemptID := r.phase.Request.AttemptID; attemptID != "" {
		var attempt contracts.Attempt
		ar, e := r.a.Store.GetInWorkspace(ctx, "attempt", attemptID, b.WorkspaceID, &attempt)
		if e != nil {
			return e
		}
		h, e := r.a.Hold(ctx, attempt.HoldID, b.WorkspaceID)
		if e != nil {
			return e
		}
		if attempt.SealedAt != "" || attempt.DeviceID != d.DeviceID || attempt.EpochAtStart != d.Epoch || attempt.SessionIDAtStart != d.SessionID ||
			d.HoldID != h.HoldID || h.OwnerKind != "run" || h.OwnerID != attempt.RunID || h.State != "active" {
			return iosProxyFailure("IOS_PROXY_CONFIGURATION_ATTEMPT_OWNER_CHANGED")
		}
		r.phase.HoldID = h.HoldID
		docs = append(docs, store.Doc{Kind: "attempt", ID: attemptID, Workspace: b.WorkspaceID, Expected: &ar, ReadOnly: true})
	} else {
		if d.HoldID != "" {
			return iosProxyFailure("DEVICE_BUSY")
		}
		r.phase.OwnHold = true
	}
	var active iosProxyActive
	revision, err := r.a.Store.Get(ctx, iosProxyActiveKind, d.DeviceID, &active)
	activeDoc := store.Doc{Kind: iosProxyActiveKind, ID: d.DeviceID, Value: iosProxyActive{PhaseID: r.phase.Request.PhaseID, WorkspaceID: b.WorkspaceID, Active: true}}
	if err == nil {
		if active.Active {
			return iosProxyFailure("IOS_PROXY_CONFIGURATION_ACTIVE")
		}
		activeDoc.Expected = &revision
	} else if errors.Is(err, store.ErrNotFound) {
		activeDoc.CreateOnly = true
	} else {
		return err
	}
	docs = append(docs, activeDoc, store.Doc{Kind: iosProxyPhaseKind, ID: r.phase.Request.PhaseID, Workspace: b.WorkspaceID, Value: r.phase, CreateOnly: true})
	if err = r.a.Store.Batch(ctx, docs, "network.ios_configuration_phase_admitted", r.phase.Request.PhaseID, nil); err != nil {
		return err
	}
	r.revision = 1
	return nil
}

func (r *iosProxyRunner) save(ctx context.Context) error {
	bounded, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := r.a.Store.Batch(bounded, []store.Doc{{Kind: iosProxyPhaseKind, ID: r.phase.Request.PhaseID, Workspace: r.phase.Request.Binding.WorkspaceID, Value: r.phase, Expected: &r.revision}}, "network.ios_configuration_phase_updated", r.phase.Request.PhaseID, nil); err != nil {
		return err
	}
	r.revision++
	return nil
}
func iosProxyPhaseResult(phase iosProxyPhase, state, code string) iospreparation.PhysicalPhaseResult {
	return iospreparation.PhysicalPhaseResult{PhaseID: phase.Request.PhaseID, State: state, HoldID: phase.HoldID, InputRefs: append([]string{}, phase.InputRefs...), ObservationRefs: append([]string{}, phase.ObservationRefs...), ErrorCode: code}
}

// A failed admission has no producer. Persist that fact with CreateOnly so a
// concurrent successful admission can never be overwritten by a rejection.
func (r *iosProxyRunner) rejectAdmission(ctx context.Context, cause error) (iospreparation.PhysicalPhaseResult, error) {
	bounded, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	var existing iosProxyPhase
	if _, err := r.a.Store.GetInWorkspace(bounded, iosProxyPhaseKind, r.phase.Request.PhaseID, r.phase.Request.Binding.WorkspaceID, &existing); err == nil {
		if !reflect.DeepEqual(existing.Request, r.phase.Request) {
			return iosProxyPhaseResult(r.phase, "unknown", "IOS_PROXY_CONFIGURATION_PHASE_ID_CONFLICT"), cause
		}
		if existing.Result != nil {
			return *existing.Result, nil
		}
		return iosProxyPhaseResult(existing, "unknown", "IOS_PROXY_CONFIGURATION_PHASE_UNCONFIRMED"), cause
	} else if !errors.Is(err, store.ErrNotFound) {
		return iosProxyPhaseResult(r.phase, "unknown", "IOS_PROXY_CONFIGURATION_QUERY_FAILED"), err
	}
	result := iosProxyPhaseResult(r.phase, "rejected", nativeFailureCode(cause))
	result.ProofRef = "ios-proxy-phase-no-admission:" + r.phase.Request.PhaseID
	result.QuiescenceProofRef = "ios-proxy-phase-quiescent:" + r.phase.Request.PhaseID
	r.phase.FinishedAt = store.Now()
	r.phase.Quiescent = true
	r.phase.Result = &result
	err := r.a.Store.Batch(bounded, []store.Doc{{Kind: iosProxyPhaseKind, ID: r.phase.Request.PhaseID, Workspace: r.phase.Request.Binding.WorkspaceID, Value: r.phase, CreateOnly: true}}, "network.ios_configuration_phase_rejected", r.phase.Request.PhaseID, nil)
	if err != nil {
		return iosProxyPhaseResult(r.phase, "unknown", "IOS_PROXY_CONFIGURATION_TERMINAL_UNCONFIRMED"), err
	}
	return result, nil
}
func (r *iosProxyRunner) finish(snapshot *iospreparation.PhysicalWiFiSnapshot, cause error, forceUnknown bool) (iospreparation.PhysicalPhaseResult, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.ctx), 5*time.Second)
	defer cancel()
	state, code := "completed", ""
	if cause != nil {
		state, code = "rejected", nativeFailureCode(cause)
		if r.phase.SavedWritePossible || r.phase.Result != nil && r.phase.Result.State == "unknown" {
			state = "unknown"
		}
	}
	if forceUnknown {
		state = "unknown"
	}
	quiescent := true
	r.phase.InputRefs = []string{}
	for _, step := range r.phase.Steps {
		var input contracts.NativeInput
		_, err := r.a.Store.GetInWorkspace(ctx, "input", step.InputID, r.phase.Request.Binding.WorkspaceID, &input)
		if err == nil {
			if input.HoldID != r.phase.HoldID || input.DeviceID != r.phase.Native.DeviceID || input.AttemptID != r.phase.Request.AttemptID {
				return iosProxyPhaseResult(r.phase, "unknown", "IOS_PROXY_CONFIGURATION_CHILD_CHANGED"), iosProxyFailure("IOS_PROXY_CONFIGURATION_CHILD_CHANGED")
			}
			r.phase.InputRefs = addRefs(r.phase.InputRefs, step.InputID)
			quiescent = quiescent && r.a.releaseResolved(ctx, input)
		} else if errors.Is(err, store.ErrNotFound) && step.Finished {
			return iosProxyPhaseResult(r.phase, "unknown", "IOS_PROXY_CONFIGURATION_CHILD_UNAVAILABLE"), iosProxyFailure("IOS_PROXY_CONFIGURATION_CHILD_UNAVAILABLE")
		} else if !errors.Is(err, store.ErrNotFound) {
			return iosProxyPhaseResult(r.phase, "unknown", "IOS_PROXY_CONFIGURATION_QUERY_FAILED"), err
		}
	}
	if !quiescent {
		state, code = "unknown", "IOS_PROXY_CONFIGURATION_INPUT_UNCONFIRMED"
	}
	if quiescent && r.phase.OwnHold && r.phase.HoldID != "" {
		if err := r.a.Release(ctx, r.phase.Request.Binding.WorkspaceID, r.phase.HoldID); err != nil {
			quiescent = false
			state, code = "unknown", nativeFailureCode(err)
		}
	}
	result := iosProxyPhaseResult(r.phase, state, code)
	result.Snapshot = snapshot
	r.phase.FinishedAt = store.Now()
	r.phase.Quiescent = quiescent
	if quiescent {
		result.QuiescenceProofRef = "ios-proxy-phase-quiescent:" + r.phase.Request.PhaseID
	}
	if state == "completed" {
		result.ProofRef = "ios-proxy-phase-readback:" + r.phase.Request.PhaseID
	}
	if !forceUnknown && quiescent && !r.phase.SavedWritePossible && (state == "rejected" || state == "unknown" && r.phase.Request.Kind == "inspect") {
		result.ProofRef = "ios-proxy-phase-no-save:" + r.phase.Request.PhaseID
	}
	r.phase.Result = &result
	lane := r.a.lane(r.phase.Request.Binding.DeviceID)
	lane.Lock()
	defer lane.Unlock()
	docs := []store.Doc{{Kind: iosProxyPhaseKind, ID: r.phase.Request.PhaseID, Workspace: r.phase.Request.Binding.WorkspaceID, Value: r.phase, Expected: &r.revision}}
	if quiescent {
		var active iosProxyActive
		ar, err := r.a.Store.Get(ctx, iosProxyActiveKind, r.phase.Request.Binding.DeviceID, &active)
		if err != nil {
			return iosProxyPhaseResult(r.phase, "unknown", "IOS_PROXY_CONFIGURATION_TERMINAL_UNCONFIRMED"), err
		}
		if active.PhaseID != r.phase.Request.PhaseID || active.WorkspaceID != r.phase.Request.Binding.WorkspaceID || !active.Active {
			return iosProxyPhaseResult(r.phase, "unknown", "IOS_PROXY_CONFIGURATION_PHASE_OWNER_CHANGED"), iosProxyFailure("IOS_PROXY_CONFIGURATION_PHASE_OWNER_CHANGED")
		}
		active.Active = false
		docs = append(docs, store.Doc{Kind: iosProxyActiveKind, ID: r.phase.Request.Binding.DeviceID, Value: active, Expected: &ar})
	}
	// No usable completion/quiescence proof escapes before both the terminal
	// journal and exclusion-marker release are durable in the same transaction.
	if err := r.a.Store.Batch(ctx, docs, "network.ios_configuration_phase_finished", r.phase.Request.PhaseID, nil); err != nil {
		return iosProxyPhaseResult(r.phase, "unknown", "IOS_PROXY_CONFIGURATION_TERMINAL_UNCONFIRMED"), err
	}
	r.revision++
	return result, nil
}

func (r *iosProxyRunner) check() error {
	if err := r.ctx.Err(); err != nil {
		return err
	}
	if _, err := r.a.iosProxyPreparationGuard(r.ctx, r.phase.Request); err != nil {
		return err
	}
	d, err := r.a.Device(r.ctx, r.phase.Request.Binding.DeviceID)
	if err != nil {
		return err
	}
	h, err := r.a.Hold(r.ctx, r.phase.HoldID, r.phase.Request.Binding.WorkspaceID)
	if err != nil {
		return err
	}
	if !sameControlConnection(r.phase.Native, d) || r.phase.Native.Epoch != d.Epoch || !iosProxyBoundDevice(d, r.phase.Request.Binding) || d.HoldID != h.HoldID || h.State != "active" || h.SessionID != d.SessionID {
		return iosProxyFailure("IOS_PROXY_CONFIGURATION_NATIVE_CHANGED")
	}
	_, _, err = r.a.iosProxyScope(r.ctx, r.phase.Request.Binding.WorkspaceID, h)
	return err
}
func (r *iosProxyRunner) read() error {
	if err := r.check(); err != nil {
		return err
	}
	obs, err := r.a.Observe(r.ctx, r.phase.Request.Binding.WorkspaceID, r.phase.HoldID, contracts.ObserveTree, providers.CaptureOptions{})
	if obs.ObsID != "" {
		r.phase.ObservationRefs = addRefs(r.phase.ObservationRefs, obs.ObsID)
		if e := r.save(r.ctx); e != nil {
			return e
		}
	}
	if err != nil {
		return err
	}
	if obs.SessionID != r.phase.Native.SessionID || obs.AppContext != iosProxySettingsApp || (obs.TreeComplete == nil || !*obs.TreeComplete) || !obs.AfterSettled {
		return iosProxyFailure("IOS_PROXY_SETTINGS_OBSERVATION_UNAVAILABLE")
	}
	r.observed = obs
	return nil
}
func (r *iosProxyRunner) reserve(kind string, request any) (iosProxyStep, error) {
	if err := r.check(); err != nil {
		return iosProxyStep{}, err
	}
	id := "ios_proxy_step_" + digest.Hash([]byte(r.phase.Request.PhaseID+":"+strconv.Itoa(len(r.phase.Steps))))
	var raw []byte
	var err error
	switch value := request.(type) {
	case *contracts.NativeActionRequest:
		value.OperationID = id
		var v map[string]any
		v, err = actionRequestValue(*value)
		if err == nil {
			raw, err = json.Marshal(v)
		}
	case *contracts.NativeScrollRequest:
		value.OperationID = id
		var v map[string]any
		v, err = nativeRequestValue(*value, value.Verify)
		if err == nil {
			raw, err = json.Marshal(v)
		}
	default:
		raw, err = json.Marshal(request)
	}
	if err != nil {
		return iosProxyStep{}, err
	}
	child := id
	if kind != "activate" {
		child = "native_child_" + digest.Hash([]byte(id+":0"))
	}
	step := iosProxyStep{ID: id, Kind: kind, Request: raw, InputID: child}
	r.phase.Steps = append(r.phase.Steps, step)
	return step, r.save(r.ctx)
}
func (r *iosProxyRunner) activate() error {
	step, err := r.reserve("activate", map[string]any{"app": iosProxySettingsApp})
	if err != nil {
		return err
	}
	input, err := r.a.Input(r.ctx, r.phase.Request.Binding.WorkspaceID, r.phase.HoldID, r.phase.Request.AttemptID, step.InputID, "activate", map[string]any{"app": iosProxySettingsApp}, "")
	if err == nil && input.Settlement != "settled_ok" {
		err = iosProxyFailure("IOS_PROXY_SETTINGS_ACTIVATION_UNCONFIRMED")
	}
	if err == nil {
		r.phase.Steps[len(r.phase.Steps)-1].Finished = true
		err = r.save(r.ctx)
	}
	return err
}
func (r *iosProxyRunner) action(request contracts.NativeActionRequest) error {
	request.App = iosProxySettingsApp
	_, err := r.reserve("action", &request)
	if err != nil {
		return err
	}
	outcome, err := r.a.ActionNative(r.ctx, r.phase.Request.Binding.WorkspaceID, r.phase.HoldID, r.phase.Request.AttemptID, request)
	if err == nil && outcome.Status != "succeeded" && outcome.Status != "noop" {
		err = iosProxyFailure("IOS_PROXY_SETTINGS_ACTION_" + outcome.Status)
	}
	if err == nil {
		r.phase.Steps[len(r.phase.Steps)-1].Finished = true
		err = r.save(r.ctx)
	}
	return err
}
func (r *iosProxyRunner) matches(selector contracts.Selector) ([]contracts.UINode, error) {
	result, err := uiselect.Resolve(r.observed, selector)
	if err != nil {
		return nil, err
	}
	if !result.Complete {
		return nil, uiselect.ErrFactsUnavailable
	}
	return result.Nodes, nil
}
func (r *iosProxyRunner) one(selector contracts.Selector) (contracts.UINode, error) {
	nodes, err := r.matches(selector)
	if err != nil {
		return contracts.UINode{}, err
	}
	if len(nodes) != 1 {
		return contracts.UINode{}, iosProxyFailure("IOS_PROXY_SETTINGS_STRUCTURE_UNSUPPORTED")
	}
	return nodes[0], nil
}
func iosProxyText(text string) contracts.Selector {
	return map[string]any{"text": text, "class": "48", "visible": true}
}
func (r *iosProxyRunner) tap(selector contracts.Selector) error {
	return r.action(contracts.NativeActionRequest{Action: "tap", Selector: selector})
}

// Settings keeps prior pages' scrollable containers in the AX hierarchy.
// Bind the current page by its contained semantic structure, independently of
// the container's AX visibility; native Act still proves live input readiness.
func iosProxyScrollRegion(anchors ...contracts.Selector) contracts.Selector {
	region := contracts.Selector(map[string]any{"kind": "and", "locators": []any{
		map[string]any{"kind": "or", "locators": []any{map[string]any{"class": "26"}, map[string]any{"class": "32"}, map[string]any{"class": "46"}}},
		map[string]any{"scrollable": true},
	}})
	for _, anchor := range anchors {
		region = map[string]any{"kind": "filter", "locator": region, "has": anchor}
	}
	return region
}
func iosProxyWithin(region, target contracts.Selector) contracts.Selector {
	return map[string]any{"kind": "descendant", "ancestor": region, "locator": target}
}
func iosProxyManualRegion() contracts.Selector {
	return iosProxyScrollRegion(
		map[string]any{"label": "服务器", "editable": true},
		map[string]any{"label": "端口", "editable": true},
		map[string]any{"label": "认证", "role": "switch"},
	)
}
func (r *iosProxyRunner) visible(selector, region contracts.Selector, direction string) (contracts.Selector, error) {
	if _, err := r.one(region); err != nil {
		return nil, err
	}
	scoped := iosProxyWithin(region, selector)
	nodes, err := r.matches(scoped)
	if err != nil {
		return nil, err
	}
	if len(nodes) == 1 {
		return scoped, nil
	}
	if len(nodes) > 1 {
		return nil, iosProxyFailure("IOS_PROXY_SETTINGS_STRUCTURE_UNSUPPORTED")
	}
	request := contracts.NativeScrollRequest{Selector: selector, Container: region, Direction: direction, App: iosProxySettingsApp}
	if _, err = r.reserve("scroll", &request); err != nil {
		return nil, err
	}
	outcome, err := r.a.ScrollNative(r.ctx, r.phase.Request.Binding.WorkspaceID, r.phase.HoldID, r.phase.Request.AttemptID, request)
	if err == nil && outcome.Status != "succeeded" && outcome.Status != "noop" {
		err = iosProxyFailure("IOS_PROXY_SETTINGS_SCROLL_INCOMPLETE")
	}
	if err != nil {
		return nil, err
	}
	r.phase.Steps[len(r.phase.Steps)-1].Finished = true
	if err = r.save(r.ctx); err != nil {
		return nil, err
	}
	if err = r.read(); err != nil {
		return nil, err
	}
	if _, err = r.one(region); err != nil {
		return nil, err
	}
	if _, err = r.one(scoped); err != nil {
		return nil, err
	}
	return scoped, nil
}
func (r *iosProxyRunner) back() error {
	return r.tap(map[string]any{"id": "BackButton", "visible": true})
}
func (r *iosProxyRunner) navigation() (contracts.UINode, error) {
	return r.one(map[string]any{"class": "21", "visible": true})
}

// A navigation container's ID describes its UIKit/SwiftUI implementation,
// not its page title. Compare fresh, known navigation semantics after Back.
func (r *iosProxyRunner) navigationState() (signature string, root, hasBack bool, err error) {
	navigation := contracts.Selector(map[string]any{"class": "21", "visible": true})
	if _, err = r.one(navigation); err != nil {
		return
	}
	var nodes []contracts.UINode
	nodes, err = r.matches(map[string]any{"kind": "descendant", "ancestor": navigation, "locator": iosProxyTextSelector()})
	if err != nil {
		return
	}
	titles := []string{}
	for _, node := range nodes {
		value, known := uiselect.Attribute(node, "text")
		text, ok := value.(string)
		if !known || !ok {
			err = iosProxyFailure("IOS_PROXY_SETTINGS_STRUCTURE_UNSUPPORTED")
			return
		}
		titles = append(titles, text)
	}
	sort.Strings(titles)
	var backs []contracts.UINode
	backs, err = r.matches(map[string]any{"kind": "descendant", "ancestor": navigation, "locator": map[string]any{"id": "BackButton", "role": "button", "visible": true}})
	if err != nil {
		return
	}
	if len(backs) > 1 {
		err = iosProxyFailure("IOS_PROXY_SETTINGS_STRUCTURE_UNSUPPORTED")
		return
	}
	var back *string
	if len(backs) == 1 {
		value, known := uiselect.Attribute(backs[0], "text")
		text, ok := value.(string)
		if !known || !ok || text == "" {
			err = iosProxyFailure("IOS_PROXY_SETTINGS_STRUCTURE_UNSUPPORTED")
			return
		}
		back = &text
		hasBack = true
	}
	root = !hasBack && len(titles) == 1 && titles[0] == "设置"
	var encoded []byte
	encoded, err = json.Marshal(struct {
		Titles []string `json:"titles"`
		Back   *string  `json:"back"`
	}{titles, back})
	signature = string(encoded)
	return
}

// Only this observed Settings layout is recognized. Different locales/shapes
// remain unsupported; they never select an arbitrary Wi-Fi or editable field.
func (r *iosProxyRunner) openProxy() error {
	if err := r.read(); err != nil {
		return err
	}
	seen := map[string]bool{}
	for {
		signature, isRoot, hasBack, err := r.navigationState()
		if err != nil {
			return err
		}
		if isRoot {
			break
		}
		if seen[signature] {
			return iosProxyFailure("IOS_PROXY_SETTINGS_NAVIGATION_INCOMPLETE")
		}
		seen[signature] = true
		save, err := r.matches(map[string]any{"text": "保存", "role": "button", "enabled": true, "visible": true})
		if err != nil {
			return err
		}
		if len(save) > 0 {
			return iosProxyFailure("IOS_PROXY_SETTINGS_UNSAVED_EDITOR")
		}
		if !hasBack {
			return iosProxyFailure("IOS_PROXY_SETTINGS_STRUCTURE_UNSUPPORTED")
		}
		if err = r.back(); err != nil {
			return err
		}
		if err = r.read(); err != nil {
			return err
		}
	}
	// The root row's button text joins a category and connection summary.
	// Its current stable ID anchors separate StaticTexts without parsing it.
	wifi, err := r.visible(
		map[string]any{"id": "com.apple.settings.wifi", "role": "button", "visible": true},
		iosProxyScrollRegion(map[string]any{"id": "com.apple.settings.wifi", "role": "button"}), "down")
	if err != nil {
		return err
	}
	if _, err := r.one(wifi); err != nil {
		return err
	}
	names, err := r.matches(map[string]any{"kind": "descendant", "ancestor": wifi, "locator": iosProxyTextSelector()})
	if err != nil {
		return err
	}
	name := ""
	for _, node := range names {
		value, known := uiselect.Attribute(node, "text")
		text, ok := value.(string)
		if !known || !ok || text == "" {
			return iosProxyFailure("IOS_PROXY_WIFI_IDENTITY_UNAVAILABLE")
		}
		if text == "无线局域网" {
			continue
		}
		if name != "" {
			return iosProxyFailure("IOS_PROXY_WIFI_IDENTITY_UNAVAILABLE")
		}
		name = text
	}
	if name == "" {
		return iosProxyFailure("IOS_PROXY_WIFI_IDENTITY_UNAVAILABLE")
	}
	if r.network != "" && r.network != name {
		return iosProxyFailure("IOS_PROXY_WIFI_CHANGED")
	}
	if err = r.tap(wifi); err != nil {
		return err
	}
	if err = r.read(); err != nil {
		return err
	}
	// The Wi-Fi page has a SwiftUI navigation container with no title.
	// Its actual Back semantics, enabled Wi-Fi switch and selected network
	// establish this page; warnings are independent text, not SSID guesses.
	if _, err = r.one(map[string]any{"kind": "descendant", "ancestor": map[string]any{"class": "21", "visible": true}, "locator": map[string]any{"id": "BackButton", "text": "设置", "role": "button", "visible": true}}); err != nil {
		return err
	}
	if _, err = r.one(map[string]any{"label": "无线局域网", "role": "switch", "checked": true, "visible": true}); err != nil {
		return err
	}
	// SwiftUI retains a selected Settings root row alongside the Wi-Fi page.
	// Define the network occurrence completely before checking uniqueness;
	// every later descendant query and input must keep this exact scope.
	selected := contracts.Selector(map[string]any{
		"kind": "filter",
		"locator": map[string]any{
			"kind":    "filter",
			"locator": map[string]any{"role": "cell", "selected": true, "visible": true},
			"has":     map[string]any{"id": "checkmark", "role": "img", "visible": true},
		},
		"has": iosProxyText(name),
	})
	if _, err = r.one(selected); err != nil {
		return err
	}
	if _, err = r.one(map[string]any{"kind": "descendant", "ancestor": selected, "locator": map[string]any{"id": "checkmark", "role": "img", "visible": true}}); err != nil {
		return err
	}
	if _, err = r.one(map[string]any{"kind": "descendant", "ancestor": selected, "locator": iosProxyText(name)}); err != nil {
		return iosProxyFailure("IOS_PROXY_WIFI_CHANGED")
	}
	r.network = name
	if err = r.tap(map[string]any{"kind": "descendant", "ancestor": selected, "locator": map[string]any{"label": "更多信息", "role": "button", "visible": true}}); err != nil {
		return err
	}
	if err = r.read(); err != nil {
		return err
	}
	nav, err := r.navigation()
	if err != nil {
		return err
	}
	// Current details/proxy headers expose these exact semantic IDs. Keep
	// the observed SSID binding; input completion alone is not a page proof.
	if value, known := uiselect.Attribute(nav, "id"); !known || value != name {
		return iosProxyFailure("IOS_PROXY_WIFI_CHANGED")
	}
	// Proxy configuration is below the Wi-Fi details; push content upward.
	proxy, err := r.visible(iosProxyText("配置代理"), iosProxyScrollRegion(map[string]any{"text": "配置代理", "class": "48"}), "up")
	if err != nil {
		return err
	}
	if err = r.tap(proxy); err != nil {
		return err
	}
	return r.readProxyPage()
}
func iosProxyTextSelector() contracts.Selector { return map[string]any{"class": "48", "visible": true} }
func (r *iosProxyRunner) readProxyPage() error {
	if err := r.read(); err != nil {
		return err
	}
	nav, err := r.navigation()
	if err != nil {
		return err
	}
	if value, known := uiselect.Attribute(nav, "id"); !known || value != "配置代理" {
		return iosProxyFailure("IOS_PROXY_SETTINGS_STRUCTURE_UNSUPPORTED")
	}
	back, err := r.one(map[string]any{"id": "BackButton", "visible": true})
	if err != nil {
		return err
	}
	text, known := uiselect.Attribute(back, "text")
	if !known || text != r.network {
		return iosProxyFailure("IOS_PROXY_WIFI_CHANGED")
	}
	return nil
}
func (r *iosProxyRunner) mode() (string, error) {
	selected := ""
	for _, item := range []struct{ label, mode string }{{"关闭", "off"}, {"手动", "manual"}, {"自动", "auto"}} {
		nodes, err := r.matches(map[string]any{"role": "cell", "visible": true})
		if err != nil {
			return "", err
		}
		for _, node := range nodes {
			hasLabel, hasMark := false, false
			var walk func(contracts.UINode)
			walk = func(n contracts.UINode) {
				if n.Visible != nil && *n.Visible {
					class, ck := uiselect.Attribute(n, "class")
					text, tk := uiselect.Attribute(n, "text")
					id, ik := uiselect.Attribute(n, "id")
					if ck && class == "48" && tk && text == item.label {
						hasLabel = true
					}
					if tk && text == "checkmark" || ik && id == "checkmark" {
						hasMark = true
					}
				}
				for _, c := range n.Children {
					walk(c)
				}
			}
			walk(node)
			if hasLabel && hasMark {
				if selected != "" {
					return "", iosProxyFailure("IOS_PROXY_MODE_UNAVAILABLE")
				}
				selected = item.mode
			}
		}
	}
	if selected == "" {
		return "", iosProxyFailure("IOS_PROXY_MODE_UNAVAILABLE")
	}
	return selected, nil
}
func (r *iosProxyRunner) manualFields(mode string) (*iospreparation.PhysicalWiFiSnapshot, error) {
	region := iosProxyManualRegion()
	if _, err := r.one(region); err != nil {
		return nil, err
	}
	server, err := r.one(iosProxyWithin(region, map[string]any{"label": "服务器", "editable": true, "visible": true}))
	if err != nil {
		return nil, err
	}
	port, err := r.one(iosProxyWithin(region, map[string]any{"label": "端口", "editable": true, "visible": true}))
	if err != nil {
		return nil, err
	}
	auth, err := r.one(iosProxyWithin(region, map[string]any{"label": "认证", "role": "switch", "visible": true}))
	if err != nil {
		return nil, err
	}
	sv, sok := uiselect.Attribute(server, "text")
	pv, pok := uiselect.Attribute(port, "text")
	av, aok := uiselect.Attribute(auth, "checked")
	if !sok || !pok || !aok {
		return nil, iosProxyFailure("IOS_PROXY_FIELDS_UNAVAILABLE")
	}
	s, ss := sv.(string)
	p, ps := pv.(string)
	v, vs := av.(bool)
	if !ss || !ps || !vs || server.InputProtection == "secure" || port.InputProtection == "secure" {
		return nil, iosProxyFailure("IOS_PROXY_FIELDS_UNAVAILABLE")
	}
	return &iospreparation.PhysicalWiFiSnapshot{NetworkName: r.network, Proxy: iospreparation.PhysicalProxyConfiguration{Mode: mode, Server: &s, Port: &p, Authentication: &v}, ObservationRefs: append([]string{}, r.phase.ObservationRefs...)}, nil
}
func (r *iosProxyRunner) snapshot() (*iospreparation.PhysicalWiFiSnapshot, error) {
	mode, err := r.mode()
	if err != nil {
		return nil, err
	}
	if mode == "auto" {
		return nil, iosProxyFailure("IOS_PROXY_BASELINE_UNSUPPORTED")
	}
	if mode == "off" {
		if err = r.tap(iosProxyText("手动")); err != nil {
			return nil, err
		}
		if err = r.readProxyPage(); err != nil {
			return nil, err
		}
	}
	value, err := r.manualFields(mode)
	if mode == "off" {
		// No field is edited or saved while exposing dormant manual values.
		if e := r.tap(iosProxyText("关闭")); e != nil {
			return nil, e
		}
		if e := r.readProxyPage(); e != nil {
			return nil, e
		}
	}
	if err != nil {
		return nil, err
	}
	return value, nil
}
func iosProxySame(a, b *iospreparation.PhysicalWiFiSnapshot) bool {
	return a != nil && b != nil && a.NetworkName == b.NetworkName && reflect.DeepEqual(a.Proxy, b.Proxy)
}
func (r *iosProxyRunner) allowedCurrent(current *iospreparation.PhysicalWiFiSnapshot) bool {
	if iosProxySame(current, r.phase.Request.Expected) {
		return true
	}
	if r.phase.Request.Kind != "restore" && r.phase.Request.Kind != "detach" || r.phase.Request.ReconcilesPhaseID == "" {
		return false
	}
	var previous iosProxyPhase
	if _, err := r.a.Store.GetInWorkspace(r.ctx, iosProxyPhaseKind, r.phase.Request.ReconcilesPhaseID, r.phase.Request.Binding.WorkspaceID, &previous); err != nil || !previous.Quiescent || previous.FinishedAt == "" || previous.Request.PlanID != r.phase.Request.PlanID || previous.Request.Binding != r.phase.Request.Binding {
		return false
	}
	return iosProxySame(current, previous.Request.Original) || iosProxySame(current, previous.Request.Expected) || iosProxySame(current, previous.Request.Desired)
}
func iosProxyBaseline(s *iospreparation.PhysicalWiFiSnapshot) bool {
	return iospreparation.ValidatePhysicalOriginal(s) == nil
}
func (r *iosProxyRunner) execute() (*iospreparation.PhysicalWiFiSnapshot, error) {
	if r.phase.OwnHold {
		h, err := r.a.Acquire(r.ctx, r.phase.Request.Binding.WorkspaceID, r.phase.Request.Binding.DeviceID, r.phase.Request.PhaseID, "management")
		// Acquire returns its exact intended ID even if its write fails. Keep
		// that locator; an uncertain hold admission is never proof of release.
		if h.HoldID != "" {
			r.phase.HoldID = h.HoldID
			if e := r.save(r.ctx); e != nil {
				return nil, e
			}
		}
		if err != nil {
			return nil, err
		}
	}
	if original := r.phase.Request.Original; original != nil {
		r.network = original.NetworkName
	}
	if err := r.activate(); err != nil {
		return nil, err
	}
	if err := r.openProxy(); err != nil {
		return nil, err
	}
	before, err := r.snapshot()
	if err != nil {
		return nil, err
	}
	switch r.phase.Request.Kind {
	case "inspect":
		if !iosProxyBaseline(before) {
			return nil, iosProxyFailure("IOS_PROXY_BASELINE_UNSUPPORTED")
		}
		// Cancel the editor and reopen before publishing an unmodified baseline.
		if err = r.back(); err != nil {
			return nil, err
		}
		if err = r.openProxy(); err != nil {
			return nil, err
		}
		after, e := r.snapshot()
		if e != nil {
			return nil, e
		}
		if !iosProxySame(before, after) {
			return nil, iosProxyFailure("IOS_PROXY_ORIGINAL_CHANGED")
		}
		if err = r.back(); err != nil {
			return nil, err
		}
		return after, nil
	case "verify":
		if err = r.back(); err != nil {
			return nil, err
		}
		return before, nil
	}
	original := r.phase.Request.Original
	if !iosProxyBaseline(original) {
		return nil, iosProxyFailure("IOS_PROXY_BASELINE_UNSUPPORTED")
	}
	desired := r.phase.Request.Desired
	if r.phase.Request.Kind == "restore" {
		desired = original
	}
	if iosProxySame(before, desired) {
		if err = r.back(); err != nil {
			return nil, err
		}
		return before, nil
	}
	if !r.allowedCurrent(before) {
		return before, iosProxyFailure("IOS_PROXY_CONFIGURATION_CONFLICT")
	}
	if desired == nil || desired.NetworkName != r.network || desired.Proxy.Authentication == nil || *desired.Proxy.Authentication || desired.Proxy.Server == nil || desired.Proxy.Port == nil || desired.Proxy.PACURL != nil {
		return nil, iosProxyFailure("IOS_PROXY_DESIRED_UNSUPPORTED")
	}
	if desired.Proxy.Mode != "manual" && desired.Proxy.Mode != "off" {
		return nil, iosProxyFailure("IOS_PROXY_DESIRED_UNSUPPORTED")
	}
	if desired.Proxy.Mode == "manual" && r.phase.Request.AttemptID == "" && r.phase.Request.Kind != "restore" && r.phase.Request.Kind != "detach" {
		host, port, e := net.SplitHostPort(r.phase.Request.Binding.ProxyAddress)
		if e != nil || host != *desired.Proxy.Server || port != *desired.Proxy.Port {
			return nil, iosProxyFailure("IOS_PROXY_ENDPOINT_MISMATCH")
		}
	}
	mode, e := r.mode()
	if e != nil {
		return nil, e
	}
	if mode != "manual" {
		if err = r.tap(iosProxyText("手动")); err != nil {
			return nil, err
		}
		if err = r.readProxyPage(); err != nil {
			return nil, err
		}
	}
	replace := true
	for _, field := range []struct{ label, value string }{{"服务器", *desired.Proxy.Server}, {"端口", *desired.Proxy.Port}} {
		selector, e := r.visible(map[string]any{"label": field.label, "editable": true, "visible": true}, iosProxyManualRegion(), "down")
		if e != nil {
			return nil, e
		}
		if err = r.action(contracts.NativeActionRequest{Action: "type", Selector: selector, Text: field.value, Replace: &replace}); err != nil {
			return nil, err
		}
		if err = r.readProxyPage(); err != nil {
			return nil, err
		}
	}
	staged, e := r.manualFields("manual")
	if e != nil {
		return nil, e
	}
	if staged.Proxy.Authentication == nil || *staged.Proxy.Authentication || !reflect.DeepEqual(staged.Proxy.Server, desired.Proxy.Server) || !reflect.DeepEqual(staged.Proxy.Port, desired.Proxy.Port) {
		return nil, iosProxyFailure("IOS_PROXY_STAGED_FIELDS_MISMATCH")
	}
	if desired.Proxy.Mode == "off" {
		if err = r.tap(iosProxyText("关闭")); err != nil {
			return nil, err
		}
		if err = r.readProxyPage(); err != nil {
			return nil, err
		}
	}
	// The Save child is journaled before admission. Any later failure leaves the
	// configuration unresolved until an independently admitted fresh readback.
	r.phase.SavedWritePossible = true
	if err = r.tap(map[string]any{"text": "保存", "role": "button", "visible": true, "enabled": true}); err != nil {
		return nil, err
	}
	if err = r.openProxy(); err != nil {
		return nil, err
	}
	after, e := r.snapshot()
	if e != nil {
		return nil, e
	}
	if !iosProxySame(after, desired) {
		return after, iosProxyFailure("IOS_PROXY_READBACK_MISMATCH")
	}
	if err = r.back(); err != nil {
		return nil, err
	}
	return after, nil
}
