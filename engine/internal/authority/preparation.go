package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"time"
)

var errPreparationMustResolve = errors.New("PREPARATION_MUST_BE_RESOLVED")

type preparationCall struct {
	cancel  context.CancelFunc
	done    chan struct{}
	closing bool
}

func (a *Authority) Prepare(ctx context.Context, id string, p providers.Preparation) (providers.Prepared, error) {
	if ready, err := a.currentPreparation(ctx, id, p); err != nil {
		return providers.Prepared{}, err
	} else if ready != nil {
		device, err := a.restoreReusedPreparationFence(ctx, id, ready.Device)
		if err != nil {
			return providers.Prepared{}, err
		}
		ready.Device = device
		return *ready, nil
	}
	if err := a.retirePreviousPreparation(ctx, id, &p); err != nil {
		return providers.Prepared{}, err
	}
	record, err := a.runPreparation(ctx, id, p, "native", nil, false, nil)
	return providers.Prepared{Device: record.CandidateDevice, BindingProof: record.BindingProof, Resources: record.Resources}, err
}

// A completed preparation left by a build that retained the native fence after
// its owner released the device is still the same verified binding. Clear that
// stale fence only for the exact current binding, with no live hold or input,
// and publish the device and its preparation record together under the lane.
func (a *Authority) restoreReusedPreparationFence(ctx context.Context, id string, observed contracts.Device) (contracts.Device, error) {
	if observed.PreparationID == "" || !observed.Fenced {
		return observed, nil
	}
	lock := a.lane(id)
	lock.Lock()
	defer lock.Unlock()
	var current contracts.Device
	deviceRevision, err := a.Store.Get(ctx, "device", id, &current)
	if err != nil {
		return observed, err
	}
	if current.DeviceID != observed.DeviceID || current.PlatformIdentityRef != observed.PlatformIdentityRef ||
		current.Platform != observed.Platform || current.Kind != observed.Kind || current.PreparationID != observed.PreparationID ||
		current.SessionID != observed.SessionID || current.ConnectionGeneration != observed.ConnectionGeneration ||
		current.BootIdentity != observed.BootIdentity {
		return current, errors.New("NATIVE_OWNER_CHANGED")
	}
	if current.HoldID != "" || current.ActiveInputID != "" {
		return current, nil
	}
	var preparation contracts.PreparationRecord
	revision, err := a.Store.Get(ctx, "preparation", current.PreparationID, &preparation)
	if err != nil {
		return current, err
	}
	if preparation.State != "completed" || preparation.CandidateDevice.PreparationID != preparation.PreparationID ||
		!sameNativeBindingIdentity(preparation.CandidateDevice, current) {
		return current, errors.New("NATIVE_OWNER_CHANGED")
	}
	if !current.Fenced && !preparation.CandidateDevice.Fenced {
		return current, nil
	}
	current.Fenced = false
	preparation.CandidateDevice.Fenced = false
	preparation.UpdatedAt = store.Now()
	err = a.Store.Batch(ctx, []store.Doc{
		{Kind: "device", ID: current.DeviceID, Value: current, Expected: &deviceRevision},
		{Kind: "preparation", ID: preparation.PreparationID, Workspace: preparation.WorkspaceID, Value: preparation, Expected: &revision},
	}, "device.preparation_fence_restored", id, map[string]any{"preparationId": preparation.PreparationID})
	if err != nil {
		return observed, err
	}
	return current, nil
}

// runPreparation is the sole setup writer. Adapters see immutable snapshots and never receive a save callback.
func (a *Authority) runPreparation(ctx context.Context, id string, p providers.Preparation, kind string, parameters map[string]any, keepFenced bool, expected *contracts.Device) (contracts.PreparationRecord, error) {
	var zero contracts.PreparationRecord
	if a.poisoned.Load() || a.Store.DispatchError() != nil {
		return zero, errors.New("STUDIO_DURABILITY_UNAVAILABLE")
	}
	d, err := a.Device(ctx, id)
	if err != nil {
		return zero, err
	}
	if (kind == "wireless" || kind == "executor") && (expected == nil || !sameRecoveryGeneration(*expected, d)) {
		return zero, errors.New("NATIVE_OWNER_CHANGED")
	}
	adapter := a.providers[d.Platform]
	if adapter == nil {
		return zero, errors.New("PROVIDER_UNAVAILABLE")
	}
	host := a.studioInstance
	if v, ok := adapter.(interface{ StudioInstance() string }); ok {
		host = v.StudioInstance()
	}
	if parameters == nil {
		parameters = map[string]any{}
	}
	preparationID := store.ID("prepare")
	record := contracts.PreparationRecord{PreparationID: preparationID, WorkspaceID: p.WorkspaceID, DeviceID: id, Kind: kind, State: "preparing", BaseDevice: d, Parameters: parameters, Resources: []contracts.ResourceClosure{}, Steps: []contracts.PreparationStep{}, Dependencies: []string{}, StudioInstance: host, KeepFenced: keepFenced, CreatedAt: store.Now(), UpdatedAt: store.Now()}
	if kind == "wireless" {
		parameters["sourcePreparationId"] = expected.PreparationID
		if binding, ok := parameters["binding"].(map[string]any); ok {
			record.BindingProof = binding
			delete(parameters, "binding")
		}
	}
	if planned, ok := ctx.Value(captureSourceControllerPlanKey{}).(*contracts.PreparationRecord); ok {
		birth := planned.BaseDevice
		if kind != "executor" || planned.WorkspaceID != p.WorkspaceID || planned.DeviceID != id || planned.Kind != kind || planned.State != "preparing" || !planned.KeepFenced || planned.StudioInstance == "" || providers.Parameter(*planned, "artifact") != p.Artifact || providers.Parameter(*planned, "testArtifact") != p.TestArtifact || providers.Parameter(*planned, "captureSourceControllerHash") != contracts.NativeSourceHashes["harmony"] ||
			birth.PreparationID != d.PreparationID || birth.SessionID != d.SessionID || birth.HoldID != d.HoldID || birth.ConnectionGeneration != d.ConnectionGeneration || birth.BootIdentity != d.BootIdentity || birth.PlatformIdentityRef != d.PlatformIdentityRef || birth.Platform != d.Platform || birth.Kind != d.Kind || d.ActiveInputID != "" || !d.Fenced {
			return zero, errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_PLAN_CHANGED")
		}
		record, err = lifecycle.Copy(*planned)
		if err != nil {
			return zero, err
		}
		if _, err := replacementProducts(record); err != nil {
			return zero, err
		}
		// The immutable plan owns products, not an unstarted host process.
		// Bind only this new claim's copy to the provider executing its steps.
		if providers.BindingString(record, "studioInstance") != planned.StudioInstance {
			return zero, errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_PLAN_CHANGED")
		}
		record.StudioInstance = host
		record.BindingProof["studioInstance"] = host
		for i := range record.Resources {
			if record.Resources[i].Metadata["studioInstance"] != planned.StudioInstance {
				return zero, errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_PLAN_CHANGED")
			}
			record.Resources[i].Metadata["studioInstance"] = host
		}
		// The original source's closure released the uncertain input lane.
		// Claim still verifies that source's complete resource chain below.
		record.BaseDevice = d
	} else {
		// Preflight may inspect artifacts/tools, but cannot create credentials, forwards, processes or device effects.
		record, err = adapter.PlanPreparation(ctx, record, p)
		if err != nil {
			return zero, err
		}
		providers.AddStep(&record, "native_session")
	}
	if err = lifecycle.Validate(record); err != nil {
		return zero, err
	}
	lock := a.lane(id)
	lock.Lock()
	current, err := a.Device(ctx, id)
	if err != nil {
		lock.Unlock()
		return record, err
	}
	if !sameControlIdentity(d, current) {
		lock.Unlock()
		return record, lifecycle.ErrState
	}
	if kind == "wireless" {
		if !sameRecoveryGeneration(*expected, current) {
			lock.Unlock()
			return record, errors.New("NATIVE_OWNER_CHANGED")
		}
		if _, err = a.completedPreparationBinding(ctx, current); err != nil {
			lock.Unlock()
			return record, err
		}
	}
	var prior *contracts.PreparationRecord
	if current.PreparationID != "" {
		var loaded contracts.PreparationRecord
		if _, err = a.Store.Get(ctx, "preparation", current.PreparationID, &loaded); err != nil {
			lock.Unlock()
			return record, err
		}
		prior = &loaded
	}
	record, current, err = lifecycle.Claim(record, current, prior)
	if err != nil {
		lock.Unlock()
		return record, err
	}
	bound, cancel := context.WithCancel(ctx)
	call := &preparationCall{cancel: cancel, done: make(chan struct{})}
	a.mu.Lock()
	a.preparations[record.PreparationID] = call
	a.mu.Unlock()
	if err = a.commitPreparation(ctx, record, 0, &current, "device.preparation_started"); err != nil {
		a.finishPreparation(record.PreparationID, call)
		lock.Unlock()
		return record, err
	}
	lock.Unlock()
	defer a.endPreparationExecution(bound, record.PreparationID, id, call)
	for index := range record.Steps {
		lock.Lock()
		revision, loadErr := a.Store.Get(bound, "preparation", record.PreparationID, &record)
		if loadErr == nil {
			current, loadErr = a.Device(bound, id)
		}
		if loadErr == nil && (!preparationOwns(record, current) || record.State != "preparing") {
			loadErr = lifecycle.ErrState
		}
		if loadErr == nil {
			record, loadErr = lifecycle.Begin(record, index, store.Now())
		}
		if loadErr == nil {
			loadErr = a.commitPreparation(bound, record, revision, nil, "device.preparation_dispatching")
		}
		lock.Unlock()
		if loadErr != nil {
			return record, loadErr
		}
		snapshot, copyErr := lifecycle.Copy(record)
		if copyErr != nil {
			return record, copyErr
		}
		var result providers.PreparationResult
		var effectErr error
		effectCtx, finishEffect := bound, func() {}
		if record.Steps[index].Kind == "install_agent" {
			started, err := time.Parse(time.RFC3339Nano, record.Steps[index].StartedAt)
			if err != nil {
				return record, err
			}
			// Agent deployment owns the same installation budget as ordinary
			// App deployment, measured from its durable dispatch admission.
			effectCtx, finishEffect = context.WithDeadline(bound, started.Add(appInstallTimeout))
		}
		if record.Steps[index].Kind == "native_session" {
			result, effectErr = a.alignPreparation(effectCtx, record)
		} else {
			result, effectErr = adapter.ExecutePreparation(effectCtx, snapshot, index)
		}
		finishEffect()
		// Receipt writes use a bounded independent context, so cancellation cannot discard an actual late effect.
		persist, done := context.WithTimeout(context.WithoutCancel(bound), 5*time.Second)
		lock.Lock()
		revision, loadErr = a.Store.Get(persist, "preparation", record.PreparationID, &record)
		if loadErr == nil {
			var failure *lifecycle.StepFailure
			if effectErr != nil {
				failure = &lifecycle.StepFailure{Code: "PREPARATION_EFFECT_UNCONFIRMED"}
				var preparationError *providers.PrepareError
				if errors.As(effectErr, &preparationError) {
					failure.Code, failure.Proof = preparationError.Code, preparationError.Proof
				}
				if readCode := providers.NativeReadFailureCode(effectErr); readCode != "" {
					failure.Code = readCode
				}
				var terminal *providers.AppTerminalError
				if errors.As(effectErr, &terminal) && terminal.Code != "" && terminal.Proof != "" {
					failure.Code, failure.Proof = terminal.Code, terminal.Proof
				}
			}
			record, loadErr = lifecycle.Receipt(record, index, result.Resources, result.Device, result.Binding, failure, store.Now())
			if loadErr == nil && record.State == "needs_attention" {
				record.State = "interrupted"
			}
		}
		if loadErr == nil {
			loadErr = a.commitPreparation(persist, record, revision, nil, "device.preparation_receipt")
		}
		if loadErr == nil {
			current, loadErr = a.Device(persist, id)
		}
		owns := loadErr == nil && preparationOwns(record, current)
		if loadErr == nil && !owns {
			loadErr = lifecycle.ErrState
		}
		if loadErr == nil && effectErr != nil && current.HoldID == "" && current.ActiveInputID == "" {
			var releaseRevision int64
			releaseRevision, loadErr = a.Store.Get(persist, "preparation", record.PreparationID, &record)
			if loadErr == nil {
				record.State, record.UpdatedAt = "interrupted", store.Now()
				current.PreparationID, current.Fenced = "", false
				if current.Readiness == nil {
					current.Readiness = map[string]contracts.Readiness{}
				}
				current.Readiness["program"] = contracts.Readiness{Status: "needs_setup", Basis: "the preparation step failed; prepare a new execution connection"}
				current.Control = contracts.DeviceControl{Status: "disconnected", CheckedAt: store.Now(), Basis: "the preparation step failed"}
				loadErr = a.commitPreparation(persist, record, releaseRevision, &current, "device.preparation_failed")
			}
		}
		lock.Unlock()
		done()
		if loadErr != nil {
			return record, loadErr
		}
		if effectErr == nil && record.State == "interrupted" {
			return record, lifecycle.ErrState
		}
		if effectErr != nil {
			return record, effectErr
		}
	}
	lock.Lock()
	defer lock.Unlock()
	revision, err := a.Store.Get(ctx, "preparation", record.PreparationID, &record)
	if err != nil {
		return record, err
	}
	current, err = a.Device(ctx, id)
	if err != nil {
		return record, err
	}
	if !preparationOwns(record, current) {
		return record, lifecycle.ErrState
	}
	record, err = lifecycle.Complete(record, store.Now())
	if err != nil {
		return record, err
	}
	next := record.CandidateDevice
	next.Alias = current.Alias
	next.PreparationID = record.PreparationID
	next.Fenced = keepFenced
	next.HoldID = current.HoldID
	next.ActiveInputID = current.ActiveInputID
	if !keepFenced {
		next.HoldID = ""
		next.ActiveInputID = ""
	}
	next.Presence = current.Presence
	next.Control = readyControl(next, "native preparation verified this executor and pinned control connection")
	record.CandidateDevice = next
	return record, a.commitPreparation(ctx, record, revision, &next, "device.prepared")
}
func sameControlIdentity(a, b contracts.Device) bool {
	return sameRecoveryGeneration(a, b) && a.ActiveInputID == b.ActiveInputID
}
func preparationOwns(r contracts.PreparationRecord, d contracts.Device) bool {
	return d.PreparationID == r.PreparationID && sameControlIdentity(r.BaseDevice, d)
}
func (a *Authority) finishPreparation(id string, call *preparationCall) {
	call.cancel()
	a.mu.Lock()
	delete(a.preparations, id)
	close(call.done)
	a.mu.Unlock()
}
func (a *Authority) commitPreparation(ctx context.Context, r contracts.PreparationRecord, revision int64, d *contracts.Device, event string) error {
	doc := store.Doc{Kind: "preparation", ID: r.PreparationID, Workspace: r.WorkspaceID, Value: r}
	controllerPlan, sourceController := ctx.Value(captureSourceControllerPlanKey{}).(*contracts.PreparationRecord)
	claim := sourceController && revision == 0
	doc.CreateOnly = claim
	if revision > 0 {
		doc.Expected = &revision
	}
	docs := []store.Doc{doc}
	for _, v := range r.Resources {
		docs = append(docs, store.Doc{Kind: "closure", ID: v.ResourceID, Workspace: r.WorkspaceID, Value: v, CreateOnly: claim})
	}
	if d != nil {
		deviceDoc := store.Doc{Kind: "device", ID: d.DeviceID, Value: *d}
		transfersHold := event == "device.prepared" && r.Kind == "executor" && r.KeepFenced && d.HoldID != "" && d.SessionID != r.BaseDevice.SessionID
		if claim || transfersHold {
			var actual contracts.Device
			revision, err := a.Store.Get(ctx, "device", d.DeviceID, &actual)
			if err != nil {
				return err
			}
			if claim {
				before := *d
				before.PreparationID = controllerPlan.BaseDevice.PreparationID
				if !sameControlIdentity(before, actual) || before.ConnectionGeneration != actual.ConnectionGeneration || before.BootIdentity != actual.BootIdentity || before.Kind != actual.Kind || before.DebugTarget != actual.DebugTarget {
					return errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_MISMATCH")
				}
			}
			if transfersHold {
				if !preparationOwns(r, actual) || actual.HoldID != d.HoldID || d.SessionID == "" {
					return errors.New("NATIVE_SESSION_OWNER_CHANGED")
				}
				var hold contracts.Hold
				holdRevision, err := a.Store.GetInWorkspace(ctx, "hold", actual.HoldID, r.WorkspaceID, &hold)
				if err != nil {
					return err
				}
				if hold.HoldID != actual.HoldID || hold.DeviceID != actual.DeviceID || hold.WorkspaceID != r.WorkspaceID ||
					hold.SessionID != actual.SessionID || hold.State != "active" {
					return errors.New("NATIVE_SESSION_OWNER_CHANGED")
				}
				// Publish the replacement and its owner together while admission is fenced.
				hold.SessionID = d.SessionID
				docs = append(docs, store.Doc{Kind: "hold", ID: hold.HoldID, Workspace: r.WorkspaceID, Expected: &holdRevision, Value: hold})
			}
			deviceDoc.Expected = &revision
		}
		docs = append(docs, deviceDoc)
	}
	if err := a.Store.Batch(ctx, docs, event, r.DeviceID, map[string]any{"preparationId": r.PreparationID, "state": r.State}); err != nil {
		if a.Store.DispatchError() != nil {
			a.poisoned.Store(true)
		}
		return err
	}
	return nil
}
func (a *Authority) alignPreparation(ctx context.Context, r contracts.PreparationRecord) (providers.PreparationResult, error) {
	next := r.CandidateDevice
	if next.SessionID == "" {
		return providers.PreparationResult{}, errors.New("PREPARATION_NATIVE_SESSION_REQUIRED")
	}
	status, err := a.providers[next.Platform].SessionStatus(ctx, next)
	if err != nil {
		return providers.PreparationResult{}, err
	}
	if status.State != "idle" {
		return providers.PreparationResult{}, errors.New("NATIVE_SESSION_NOT_IDLE")
	}
	next.NativeSequence = 0
	return providers.PreparationResult{Device: next, Binding: map[string]any{"sessionId": next.SessionID}}, nil
}
func (a *Authority) Preparations(ctx context.Context, workspace, device string) ([]contracts.PreparationRecord, error) {
	rows, err := a.Store.List(ctx, "preparation", workspace)
	if err != nil {
		return nil, err
	}
	out := []contracts.PreparationRecord{}
	for _, raw := range rows {
		var record contracts.PreparationRecord
		if err = json.Unmarshal(raw, &record); err != nil {
			return nil, err
		}
		if record.DeviceID == device {
			out = append(out, record)
		}
	}
	return out, nil
}

// Closure runs only after the original executor has returned, in reverse resource order.
// It cannot release input holds or turn an uncertain native effect into a success.
func (a *Authority) ClosePreparationResources(ctx context.Context, workspace, id string) (contracts.PreparationRecord, error) {
	return a.closePreparation(ctx, workspace, id, preparationClosure{}, map[string]bool{}, nil)
}

func (a *Authority) ClosePreparationCaptureSource(ctx context.Context, workspace, id string, authorization providers.SourceRetirementAuthorization) (contracts.PreparationRecord, error) {
	if authorization.WorkspaceID != workspace || authorization.PreparationID == "" || a.PreparationSources == nil {
		return contracts.PreparationRecord{}, errors.New("NETWORK_CAPTURE_SOURCE_AUTHORITY_REQUIRED")
	}
	var carrier contracts.PreparationRecord
	if _, err := a.Store.GetInWorkspace(ctx, "preparation", id, workspace, &carrier); err != nil {
		return carrier, err
	}
	if providers.BindingString(carrier, "configurationPreparationId") != authorization.PreparationID {
		return carrier, errors.New("NETWORK_CAPTURE_SOURCE_AUTHORITY_REQUIRED")
	}
	// Admission still starts at the current preparation. Its existing dependency
	// closure reaches the immutable native configuration and its process resource.
	return a.closePreparation(ctx, workspace, id, preparationClosure{sourceTermination: &authorization, holdID: authorization.HoldID, retainBinding: authorization.HoldID != ""}, map[string]bool{}, nil)
}

type preparationClosure struct {
	holdID            string
	retainBinding     bool // Executor replacement must record closure before publishing its new session, including when idle.
	hostOnly          bool // Shutdown may drain local producers while preserving an unresolved shared device source.
	sourceTermination *providers.SourceRetirementAuthorization
}

func (a *Authority) closePreparation(ctx context.Context, workspace, id string, owner preparationClosure, seen map[string]bool, carrier *contracts.Device) (contracts.PreparationRecord, error) {
	var r contracts.PreparationRecord
	if seen[id] {
		return r, errors.New("PREPARATION_DEPENDENCY_CYCLE")
	}
	seen[id] = true
	if _, err := a.Store.Get(ctx, "preparation", id, &r); err != nil {
		return r, err
	}
	if r.WorkspaceID != workspace {
		return r, errors.New("FORBIDDEN")
	}
	if r.Kind == "agent_control" {
		return a.closeIOSAgentControlPreparation(ctx, r)
	}
	a.mu.Lock()
	call := a.preparations[id]
	if call != nil && !call.closing {
		call.cancel()
	}
	a.mu.Unlock()
	if call != nil {
		if call.closing {
			return r, errors.New("PREPARATION_CLOSURE_IN_PROGRESS")
		}
		select {
		case <-call.done:
		case <-ctx.Done():
			return r, ctx.Err()
		}
	}
	lock := a.lane(r.DeviceID)
	if err := lock.LockContext(ctx); err != nil {
		return r, err
	}
	revision, err := a.Store.Get(ctx, "preparation", id, &r)
	if err != nil {
		lock.Unlock()
		return r, err
	}
	d, err := a.Device(ctx, r.DeviceID)
	if err != nil {
		lock.Unlock()
		return r, err
	}
	// An ownerless (idle) closure must not run concurrently with Stop: Stop
	// still drains the session published by this binding. The gate is the
	// in-memory Stop lifetime under this lane, not a durable closure state that
	// a failed Stop could leave behind forever.
	if owner.holdID == "" && owner.sourceTermination == nil && !owner.retainBinding && a.deviceLane(r.DeviceID).stopsInFlight != 0 {
		lock.Unlock()
		return r, errors.New("PREPARATION_CLOSURE_IN_PROGRESS")
	}
	if r.State == "resources_closed" {
		defer lock.Unlock()
		retired, retireErr := a.retirePreparationBinding(ctx, r, d, owner.retainBinding)
		if retireErr != nil || retired == nil {
			return r, retireErr
		}
		return r, a.commitPreparation(ctx, r, revision, retired, "device.preparation_binding_retired")
	}
	if (d.HoldID != "" || d.ActiveInputID != "") && (owner.holdID == "" || !d.Fenced || d.HoldID != owner.holdID) {
		lock.Unlock()
		return r, errors.New("DEVICE_BUSY")
	}
	if d.PreparationID != id && len(seen) == 1 {
		lock.Unlock()
		return r, errors.New("CURRENT_PREPARATION_REQUIRED")
	}
	bound, cancel := context.WithCancel(ctx)
	call = &preparationCall{cancel: cancel, done: make(chan struct{}), closing: true}
	a.mu.Lock()
	if a.preparations[id] != nil {
		a.mu.Unlock()
		lock.Unlock()
		cancel()
		return r, errors.New("PREPARATION_CLOSURE_IN_PROGRESS")
	}
	a.preparations[id] = call
	a.mu.Unlock()
	defer a.finishPreparation(id, call)
	d.Fenced = true
	// Retire the published connection before closing any of its producers.
	// Keep the native identity for closure proofs, but late replies must not
	// advertise this draining connection as usable again.
	if d.Readiness == nil {
		d.Readiness = map[string]contracts.Readiness{}
	}
	d.Readiness["program"] = contracts.Readiness{Status: "needs_setup", Basis: "native preparation resources are closing; prepare a new execution connection"}
	d.Control = contracts.DeviceControl{Status: "disconnected", CheckedAt: store.Now(), Basis: "native preparation connection has been retired"}
	r.State = "closing"
	r.UpdatedAt = store.Now()
	err = a.commitPreparation(ctx, r, revision, &d, "device.preparation_closing")
	lock.Unlock()
	if err != nil {
		return r, err
	}
	adapter := a.providers[r.BaseDevice.Platform]
	if adapter == nil {
		return r, errors.New("PROVIDER_UNAVAILABLE")
	}
	// Evidence persistence is independent from the actual resource cut. Keep
	// the first gap for the preparation record, but let every closer below
	// establish whether the device and host are safe to reuse.
	var evidenceErr error
	sourceCut := true
	if carrier == nil && !owner.hostOnly && len(seen) == 1 {
		if _, ok := adapter.(providers.PreparationCarrierResolver); ok {
			selected, resolveErr := a.resolvePreparationCarrier(bound, d, r, call)
			if resolveErr != nil {
				evidenceErr = errors.Join(evidenceErr, resolveErr)
			} else {
				d = selected
				carrier = &selected
			}
		}
	}
	if a.PreparationSources != nil && !owner.hostOnly {
		// Capture retirement can require a remote read that is unavailable
		// while the native transport is still alive. Preserve that
		// uncertainty, but continue into the resource closers so the
		// host-side cut and device-side process termination are not skipped.
		sourceCut, err = a.PreparationSources.BeforePreparationClose(bound, r, d, owner.sourceTermination)
		evidenceErr = errors.Join(evidenceErr, err)
	}
	// Keep the current wireless carrier and credentials alive until all earlier
	// native producers retire. The carrier is an explicit pinned candidate, never
	// an address discovered as a fallback during cleanup.
	if carrier == nil && r.Kind == "wireless" && r.BindingProof["sessionId"] == r.CandidateDevice.SessionID &&
		r.CandidateDevice.DebugTarget == providers.Parameter(r, "address") &&
		d.PlatformIdentityRef == r.CandidateDevice.PlatformIdentityRef && d.SessionID == r.CandidateDevice.SessionID &&
		providers.ValidatePreparationCarrier(r, r.CandidateDevice) == nil {
		copy := r.CandidateDevice
		carrier = &copy
	}
	// The record is already committed as closing and the device fenced. A
	// dependency that cannot be proven or closed is a Cut fact (the parent's
	// producers may still affect the device), never a reason to skip this
	// record's own resource closers below.
	dependencies := r.Dependencies
	if (r.Kind == "wireless" && (len(r.Dependencies) != 1 || providers.Parameter(r, "sourcePreparationId") != r.Dependencies[0])) || (r.Kind != "wireless" && len(r.Dependencies) != 0) {
		sourceCut = false
		evidenceErr = errors.Join(evidenceErr, errors.New("PREPARATION_DEPENDENCY_OWNER_MISMATCH"))
		dependencies = nil
	}
	for _, dependency := range dependencies {
		var parent contracts.PreparationRecord
		var dependencyErr error
		if _, loadErr := a.Store.Get(ctx, "preparation", dependency, &parent); loadErr != nil {
			dependencyErr = loadErr
		} else if dependency == r.PreparationID || parent.PreparationID != dependency || parent.DeviceID != r.DeviceID || parent.CandidateDevice.PreparationID != parent.PreparationID || !sameNativeBindingIdentity(parent.CandidateDevice, r.BaseDevice) || (parent.State != "completed" && parent.State != "closing" && parent.State != "interrupted" && parent.State != "resources_closed") {
			dependencyErr = errors.New("PREPARATION_DEPENDENCY_OWNER_MISMATCH")
		} else {
			_, dependencyErr = a.closePreparation(bound, parent.WorkspaceID, dependency, owner, seen, carrier)
		}
		if err = dependencyErr; err != nil {
			// A wireless preparation has no independent source cut. Its native
			// parent must retire before the device can be released.
			sourceCut = false
			persist, cancelPersist := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			lock.Lock()
			currentRevision, loadErr := a.Store.Get(persist, "preparation", id, &r)
			if loadErr == nil {
				r.State = "interrupted"
				r.UpdatedAt = store.Now()
				loadErr = a.commitPreparation(persist, r, currentRevision, nil, "device.preparation_dependency_unresolved")
			}
			lock.Unlock()
			cancelPersist()
			evidenceErr = errors.Join(evidenceErr, err, loadErr)
			continue
		}
	}
	for index := len(r.Resources) - 1; index >= 0; index-- {
		resource := r.Resources[index]
		if owner.hostOnly && resource.Kind != "native_transport" && resource.Kind != "native_launcher" && resource.Kind != "package_install_session" && resource.Kind != "harmony_editor_service" {
			continue
		}
		if resource.Status == "closed" {
			if a.PreparationSources != nil {
				evidenceErr = errors.Join(evidenceErr, a.PreparationSources.AfterPreparationSourceClose(bound, r, resource, owner.sourceTermination))
			}
			continue
		}
		dispatched := false
		for _, step := range r.Steps {
			for _, resourceID := range step.ResourceIDs {
				if resourceID == resource.ResourceID && step.State != "planned" {
					dispatched = true
				}
			}
		}
		proof := "not_dispatched"
		var releaseProof func()
		var closeErr error
		if dispatched {
			if resource.Kind == "private_material" {
				if inspector, ok := adapter.(providers.PreparationDiagnosticsInspector); ok {
					r, err = a.checkpointPreparationDiagnostics(bound, r, resource, inspector)
					if err != nil {
						evidenceErr = errors.Join(evidenceErr, err)
					}
					resource = r.Resources[index]
				}
			}
			if inspector, ok := adapter.(providers.PreparationInstallationInspector); ok {
				selected := r.BaseDevice
				if carrier != nil {
					selected = *carrier
				}
				inspected, inspectErr := inspector.InspectPreparationInstallation(bound, r, resource, selected)
				var checkpointErr error
				persist, cancelPersist := context.WithTimeout(context.WithoutCancel(bound), 5*time.Second)
				r, checkpointErr = a.checkpointPreparationInstallation(persist, r, resource, inspected)
				cancelPersist()
				if err := errors.Join(inspectErr, checkpointErr); err != nil {
					evidenceErr = errors.Join(evidenceErr, err)
				}
				if retirer, ok := adapter.(providers.PreparationInstallationRetirer); ok {
					retired, retireErr := retirer.RetirePreparationInstallation(bound, r, resource, selected)
					persist, cancelPersist := context.WithTimeout(context.WithoutCancel(bound), 5*time.Second)
					r, checkpointErr = a.checkpointPreparationInstallation(persist, r, resource, retired)
					cancelPersist()
					if err := errors.Join(retireErr, checkpointErr); err != nil {
						evidenceErr = errors.Join(evidenceErr, err)
					}
				}
			}
			remote := resource.Kind == "android_native_process" || resource.Kind == "harmony_key_probe" || resource.Kind == "harmony_native_process" || resource.Kind == "harmony_uitest_process" || resource.Kind == "harmony_uitest_material" || resource.Kind == "harmony_editor_jobs" || resource.Kind == "harmony_main_installation" || resource.Kind == "harmony_test_installation" || resource.Kind == "harmony_main_install_source" || resource.Kind == "harmony_test_install_source"
			if owner.sourceTermination != nil && resource.ResourceID == owner.sourceTermination.SourceResourceID {
				closer, ok := adapter.(providers.PreparationCaptureSourceCloser)
				if !ok || a.Evidence == nil {
					closeErr = errors.New("NETWORK_CAPTURE_SOURCE_CLOSER_UNAVAILABLE")
				} else {
					selected := d
					if carrier != nil {
						selected = *carrier
					}
					r, resource, proof, releaseProof, closeErr = a.closeCaptureSourceResource(bound, r, resource, selected, closer, *owner.sourceTermination)
				}
			} else if carrier != nil && remote {
				closer, ok := adapter.(providers.PreparationCarrierCloser)
				if !ok {
					closeErr = errors.New("PREPARATION_RESOURCE_CARRIER_UNSUPPORTED")
				} else {
					proof, closeErr = closer.ClosePreparationResourceVia(bound, r, resource, *carrier)
				}
			} else {
				proof, closeErr = adapter.ClosePreparationResource(bound, r, resource)
			}
		}
		resource.Status = "closed"
		resource.ProofRef = proof
		resource.Reason = ""
		if closeErr != nil || proof == "" {
			resource.Status = "failed"
			resource.Reason = "closure failed"
			if closeErr != nil {
				resource.Reason = closeErr.Error()
			}
		}
		persist, cancelPersist := context.WithTimeout(context.WithoutCancel(bound), 5*time.Second)
		lock.Lock()
		revision, err = a.Store.Get(persist, "preparation", id, &r)
		if err == nil {
			r.Resources[index] = resource
			if closeErr != nil || proof == "" {
				r.State = "interrupted"
			}
			err = a.commitPreparation(persist, r, revision, nil, "device.preparation_resource_closed")
		}
		lock.Unlock()
		cancelPersist()
		if releaseProof != nil {
			releaseProof()
		}
		if err != nil {
			evidenceErr = errors.Join(evidenceErr, err)
			continue
		}
		evidenceErr = errors.Join(evidenceErr, closeErr)
		if proof == "" {
			evidenceErr = errors.Join(evidenceErr, errors.New("PREPARATION_CLOSURE_UNCONFIRMED"))
		}
		if a.PreparationSources != nil {
			evidenceErr = errors.Join(evidenceErr, a.PreparationSources.AfterPreparationSourceClose(bound, r, resource, owner.sourceTermination))
		}
	}
	lock.Lock()
	defer lock.Unlock()
	revision, err = a.Store.Get(ctx, "preparation", id, &r)
	if err != nil {
		return r, err
	}
	if owner.hostOnly {
		r.State, r.UpdatedAt = "interrupted", store.Now()
		return r, a.commitPreparation(ctx, r, revision, nil, "device.preparation_host_producers_closed")
	}
	resourcesCut := sourceCut
	for _, resource := range r.Resources {
		if resource.Status != "closed" || resource.ProofRef == "" {
			resourcesCut = false
			break
		}
	}
	if !resourcesCut {
		r.State, r.UpdatedAt = "interrupted", store.Now()
		if evidenceErr != nil {
			r.ErrorCode = evidenceErr.Error()
		} else {
			r.ErrorCode = "PREPARATION_RESOURCE_CUT_UNCONFIRMED"
		}
		return r, errors.Join(errors.New("PREPARATION_RESOURCE_CUT_UNCONFIRMED"), a.commitPreparation(ctx, r, revision, nil, "device.preparation_resources_unresolved"))
	}
	r.State = "resources_closed"
	event := "device.preparation_resources_closed"
	r.UpdatedAt = store.Now()
	if evidenceErr != nil {
		r.ErrorCode = "PREPARATION_EVIDENCE_INCOMPLETE: " + evidenceErr.Error()
	} else {
		r.ErrorCode = ""
	}
	d, err = a.Device(ctx, r.DeviceID)
	if err != nil {
		return r, err
	}
	retired, err := a.retirePreparationBinding(ctx, r, d, owner.retainBinding)
	if err != nil {
		return r, err
	}
	return r, a.commitPreparation(ctx, r, revision, retired, event)
}

// Called with the device lane held, or during isolated startup recovery.
// Closing producers does not itself release
// an input or recovery owner; only an idle, fully closed current publication
// may become an unprepared device available to independent App management.
func (a *Authority) retirePreparationBinding(ctx context.Context, r contracts.PreparationRecord, d contracts.Device, recovering bool) (*contracts.Device, error) {
	if recovering || r.State != "resources_closed" || d.PreparationID != r.PreparationID || d.DeviceID != r.DeviceID {
		return nil, nil
	}
	// KeepFenced protects retirement only while a live owner still holds the
	// replacement's admission fence: closing its binding must not publish an
	// unfenced device that an old hold could no longer govern. When the device
	// itself carries no hold and no input — because the run already released
	// its owner — the fence has no owner left to protect and the binding must
	// retire like any other. The original hold record remains authoritative;
	// this never clears a live hold.
	if r.KeepFenced && (d.HoldID != "" || d.ActiveInputID != "") {
		return nil, nil
	}
	for _, resource := range r.Resources {
		if resource.OwnerID != r.PreparationID || resource.DeviceID != r.DeviceID || resource.Status != "closed" || resource.ProofRef == "" {
			return nil, nil
		}
	}
	if !sameNativeBindingIdentity(r.BaseDevice, d) && !sameNativeBindingIdentity(r.CandidateDevice, d) {
		return nil, nil
	}
	if d.HoldID != "" || d.ActiveInputID != "" {
		return nil, nil
	}
	next := d
	next.PreparationID, next.SessionID, next.ConnectionGeneration = "", "", ""
	next.Fenced = false
	next.Readiness = make(map[string]contracts.Readiness, len(d.Readiness)+1)
	for key, value := range d.Readiness {
		next.Readiness[key] = value
	}
	next.Readiness["program"] = contracts.Readiness{Status: "needs_setup", Basis: "native preparation resources are closed; prepare a new execution connection"}
	next.Control = contracts.DeviceControl{Status: "disconnected", CheckedAt: store.Now(), Basis: "native preparation resources are closed"}
	return &next, nil
}
func (a *Authority) endPreparationExecution(ctx context.Context, id, device string, call *preparationCall) {
	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	lock := a.lane(device)
	lock.Lock()
	var r contracts.PreparationRecord
	revision, err := a.Store.Get(persist, "preparation", id, &r)
	if err == nil && r.State == "preparing" {
		r, err = lifecycle.Interrupt(r, store.Now())
		if err == nil {
			err = a.commitPreparation(persist, r, revision, nil, "device.preparation_interrupted")
		}
	}
	if err != nil {
		a.poisoned.Store(true)
	}
	lock.Unlock()
	a.finishPreparation(id, call)
}

// called with the device lane held; Stop and startup recovery share the same transition.
func (a *Authority) interruptPreparation(ctx context.Context, d contracts.Device) ([]store.Doc, error) {
	if d.PreparationID == "" {
		return nil, nil
	}
	var r contracts.PreparationRecord
	revision, err := a.Store.Get(ctx, "preparation", d.PreparationID, &r)
	if err != nil {
		return nil, err
	}
	if r.State != "preparing" {
		return nil, nil
	}
	r, err = lifecycle.Interrupt(r, store.Now())
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	if call := a.preparations[r.PreparationID]; call != nil {
		call.cancel()
	}
	a.mu.Unlock()
	return []store.Doc{{Kind: "preparation", ID: r.PreparationID, Workspace: r.WorkspaceID, Value: r, Expected: &revision}}, nil
}

// A binding remains usable only while the operation that published it is complete.
// In particular P-a cannot open an interrupted/closing setup that still owns effects.
func (a *Authority) preparationBindingReady(ctx context.Context, d contracts.Device) error {
	if d.PreparationID == "" {
		return nil
	}
	_, err := a.completedPreparationRecord(ctx, d)
	return err
}

// The current preparation publishes the connection and its binding atomically.
// Its workspace records ownership of setup effects, not the scope of the machine's connection.
func (a *Authority) completedPreparationBinding(ctx context.Context, d contracts.Device) (contracts.PreparationRecord, error) {
	record, err := a.completedPreparationRecord(ctx, d)
	if err == nil && record.BindingProof == nil {
		err = errPreparationMustResolve
	}
	return record, err
}

func (a *Authority) completedPreparationRecord(ctx context.Context, d contracts.Device) (contracts.PreparationRecord, error) {
	var record contracts.PreparationRecord
	if d.PreparationID == "" {
		return record, errPreparationMustResolve
	}
	if _, err := a.Store.Get(ctx, "preparation", d.PreparationID, &record); err != nil {
		return record, err
	}
	if record.PreparationID != d.PreparationID || record.DeviceID != d.DeviceID || record.State != "completed" || record.CandidateDevice.PreparationID != record.PreparationID || !sameNativeBindingIdentity(record.CandidateDevice, d) {
		return record, errPreparationMustResolve
	}
	return record, nil
}

// Retire the binding of a preparation that is not executing in this process.
// Its boot/connection identity may already be gone; that only proves it cannot
// still be running here. Resource closure is best effort and never blocks a new
// prepare, and the device must not stay fenced behind the retired record.
func (a *Authority) retirePreviousPreparation(ctx context.Context, id string, requested *providers.Preparation) error {
	device, err := a.Device(ctx, id)
	if err != nil {
		return err
	}
	if device.PreparationID == "" {
		return nil
	}
	a.mu.Lock()
	running := a.preparations[device.PreparationID] != nil
	a.mu.Unlock()
	if running {
		return &Error{Code: "PREPARATION_IN_PROGRESS", NotAdmitted: true, Settlement: "not_sent"}
	}
	var record contracts.PreparationRecord
	if _, err = a.Store.Get(ctx, "preparation", device.PreparationID, &record); err != nil {
		return err
	}
	if requested.Artifact == "" {
		requested.Artifact = providers.Parameter(record, "artifact")
	}
	if requested.TestArtifact == "" {
		requested.TestArtifact = providers.Parameter(record, "testArtifact")
	}
	for _, path := range []string{requested.Artifact, requested.TestArtifact} {
		if path == "" {
			continue
		}
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("NATIVE_ARTIFACT_FILE_REQUIRED")
		}
	}
	if device.HoldID == "" && device.ActiveInputID == "" {
		if _, closeErr := a.closePreparation(ctx, record.WorkspaceID, record.PreparationID, preparationClosure{}, map[string]bool{}, nil); closeErr != nil {
			slog.WarnContext(ctx, "previous preparation closure failed; superseding it", "deviceId", id, "preparationId", record.PreparationID, "error", closeErr)
		}
	}
	a.mu.Lock()
	stillRunning := a.preparations[record.PreparationID] != nil
	a.mu.Unlock()
	if stillRunning {
		return &Error{Code: "PREPARATION_IN_PROGRESS", NotAdmitted: true, Settlement: "not_sent"}
	}
	return a.supersedePreparationBinding(ctx, id, record.PreparationID)
}

// Clear the device's reference to a preparation that cannot be reused. Closure
// evidence stays on the old record; the device is always free to prepare again.
func (a *Authority) supersedePreparationBinding(ctx context.Context, id, preparationID string) error {
	lock := a.lane(id)
	lock.Lock()
	defer lock.Unlock()
	var device contracts.Device
	deviceRevision, err := a.Store.Get(ctx, "device", id, &device)
	if err != nil {
		return err
	}
	if device.PreparationID != preparationID {
		return nil
	}
	if device.HoldID != "" || device.ActiveInputID != "" {
		return nil
	}
	var record contracts.PreparationRecord
	recordRevision, err := a.Store.Get(ctx, "preparation", preparationID, &record)
	if err != nil {
		return err
	}
	if record.State != "resources_closed" {
		record.State, record.UpdatedAt = "superseded", store.Now()
		if record.ErrorCode == "" {
			record.ErrorCode = "PREPARATION_SUPERSEDED"
		}
	}
	device.PreparationID, device.Fenced = "", false
	if device.Readiness == nil {
		device.Readiness = map[string]contracts.Readiness{}
	}
	device.Readiness["program"] = contracts.Readiness{Status: "needs_setup", Basis: "the previous preparation was superseded; prepare a new execution connection"}
	device.Control = contracts.DeviceControl{Status: "disconnected", CheckedAt: store.Now(), Basis: "the previous preparation was superseded"}
	return a.Store.Batch(ctx, []store.Doc{
		{Kind: "preparation", ID: record.PreparationID, Workspace: record.WorkspaceID, Value: record, Expected: &recordRevision},
		{Kind: "device", ID: id, Value: device, Expected: &deviceRevision},
	}, "device.preparation_superseded", id, map[string]any{"preparationId": preparationID})
}

// Epoch/fence/hold state may change while this connection remains the same.
func sameNativeBindingIdentity(a, b contracts.Device) bool {
	return a.DeviceID == b.DeviceID && a.Platform == b.Platform && a.Kind == b.Kind && a.PlatformIdentityRef == b.PlatformIdentityRef && a.SessionID == b.SessionID
}

// The provider planner is the authority for the actual product roles.
func replacementProducts(planned contracts.PreparationRecord) ([]providers.ProductEntry, error) {
	if planned.BaseDevice.Platform != "harmony" {
		return nil, nil
	}
	raw, err := json.Marshal(planned.Parameters["productEntries"])
	var products []providers.ProductEntry
	if err != nil || contracts.DecodeJSON(raw, &products) != nil || len(products) != 2 {
		return nil, errors.New("EXECUTOR_REPLACEMENT_PRODUCTS_INVALID")
	}
	for i, role := range []string{"artifact.hap", "test-artifact.hap"} {
		if products[i].Path != role || products[i].Directory || products[i].Link != "" || products[i].Hash == "" {
			return nil, errors.New("EXECUTOR_REPLACEMENT_PRODUCTS_INVALID")
		}
	}
	if products[0].Hash != providers.Parameter(planned, "artifactHash") || products[1].Hash != providers.Parameter(planned, "testArtifactHash") {
		return nil, errors.New("EXECUTOR_REPLACEMENT_PRODUCTS_INVALID")
	}
	return products, nil
}
