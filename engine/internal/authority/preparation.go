package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"strconv"
	"time"
)

type preparationCall struct {
	cancel  context.CancelFunc
	done    chan struct{}
	closing bool
}

func (a *Authority) Prepare(ctx context.Context, id string, p providers.Preparation) (providers.Prepared, error) {
	record, err := a.runPreparation(ctx, id, p, "native", nil, false, nil)
	return providers.Prepared{Device: record.CandidateDevice, BindingProof: record.BindingProof, Resources: record.Resources}, err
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
	if kind == "wireless" && (expected == nil || !sameRecoveryGeneration(*expected, d)) {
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
	record := contracts.PreparationRecord{PreparationID: store.ID("prepare"), WorkspaceID: p.WorkspaceID, DeviceID: id, Kind: kind, State: "preparing", BaseDevice: d, Parameters: parameters, Resources: []contracts.ResourceClosure{}, Steps: []contracts.PreparationStep{}, Dependencies: []string{}, StudioInstance: host, KeepFenced: keepFenced, CreatedAt: store.Now(), UpdatedAt: store.Now()}
	if kind == "wireless" {
		parameters["sourcePreparationId"] = expected.PreparationID
		if binding, ok := parameters["binding"].(map[string]any); ok {
			record.BindingProof = binding
			delete(parameters, "binding")
		}
	}
	// Preflight may inspect artifacts/tools, but cannot create credentials, forwards, processes or device effects.
	record, err = adapter.PlanPreparation(ctx, record, p)
	if err != nil {
		return zero, err
	}
	providers.AddStep(&record, "native_fence")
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
	var recoveryClaim *lifecycle.BootRecoveryAuthorization
	if kind == "boot" {
		recoveryClaim, err = a.runtimePreparationClaim(ctx, record, current)
	}
	if err == nil {
		record, current, err = lifecycle.Claim(record, current, prior, recoveryClaim)
	}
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
	defer a.endPreparationExecution(record.PreparationID, id, call)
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
		if record.Steps[index].Kind == "native_fence" {
			result, effectErr = a.alignPreparation(bound, record)
		} else {
			result, effectErr = adapter.ExecutePreparation(bound, snapshot, index)
		}
		// Receipt writes use a bounded independent context, so cancellation cannot discard an actual late effect.
		persist, done := context.WithTimeout(context.Background(), 5*time.Second)
		lock.Lock()
		revision, loadErr = a.Store.Get(persist, "preparation", record.PreparationID, &record)
		if loadErr == nil {
			var failure *lifecycle.StepFailure
			if effectErr != nil {
				failure = &lifecycle.StepFailure{Code: "PREPARATION_EFFECT_UNCONFIRMED"}
				var preparationError *providers.PrepareError
				if errors.As(effectErr, &preparationError) {
					failure.Code = preparationError.Code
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
		}
		if loadErr == nil {
			loadErr = a.commitPreparation(persist, record, revision, nil, "device.preparation_receipt")
		}
		if loadErr == nil {
			current, loadErr = a.Device(persist, id)
		}
		lost := loadErr == nil && (!preparationOwns(record, current) || record.State == "interrupted")
		lock.Unlock()
		done()
		if loadErr != nil {
			return record, loadErr
		}
		if lost {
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
	return a.DeviceID == b.DeviceID && a.Epoch == b.Epoch && a.HoldID == b.HoldID && a.ActiveInputID == b.ActiveInputID && a.ProviderInstance == b.ProviderInstance && a.ControllerBinding == b.ControllerBinding && a.JournalInstanceID == b.JournalInstanceID && a.PreparationID == b.PreparationID && a.Fenced == b.Fenced && a.ConnectionGeneration == b.ConnectionGeneration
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
	if revision > 0 {
		doc.Expected = &revision
	}
	docs := []store.Doc{doc}
	for _, v := range r.Resources {
		docs = append(docs, store.Doc{Kind: "closure", ID: v.ResourceID, Workspace: r.WorkspaceID, Value: v})
	}
	if d != nil {
		docs = append(docs, store.Doc{Kind: "device", ID: d.DeviceID, Value: *d})
	}
	if err := a.Store.Batch(ctx, docs, event, r.DeviceID, map[string]any{"preparationId": r.PreparationID, "state": r.State}); err != nil {
		a.poisoned.Store(true)
		return err
	}
	return nil
}
func (a *Authority) alignPreparation(ctx context.Context, r contracts.PreparationRecord) (providers.PreparationResult, error) {
	next := r.CandidateDevice
	if next.ProviderInstance == "" {
		return providers.PreparationResult{}, errors.New("PREPARATION_NATIVE_IDENTITY_REQUIRED")
	}
	epoch, err := maxEpoch(r.BaseDevice.Epoch, next.Epoch)
	if err != nil {
		return providers.PreparationResult{}, err
	}
	if r.Kind == "boot" {
		n, e := strconv.ParseUint(epoch, 10, 64)
		if e != nil || n == ^uint64(0) {
			return providers.PreparationResult{}, errors.New("EPOCH_EXHAUSTED")
		}
		epoch = strconv.FormatUint(n+1, 10)
	}
	proof, err := a.providers[next.Platform].Fence(ctx, next, epoch)
	if err != nil {
		return providers.PreparationResult{}, err
	}
	next.Epoch = epoch
	if err := contracts.ValidateJournal(proof, next); err != nil {
		return providers.PreparationResult{}, errors.New("PREPARATION_FENCE_UNCONFIRMED")
	}
	for _, receipt := range proof.Entries {
		if !terminal(receipt) && !a.runtimeHistoricalInputClosed(ctx, r, next, receipt) {
			return providers.PreparationResult{}, errors.New("NATIVE_STILL_IN_FLIGHT")
		}
	}
	next.Epoch = epoch
	return providers.PreparationResult{Device: next}, nil
}
func maxEpoch(a, b string) (string, error) {
	x, err := strconv.ParseUint(a, 10, 64)
	if err != nil {
		return "", err
	}
	y, err := strconv.ParseUint(b, 10, 64)
	if err != nil {
		return "", err
	}
	if y > x {
		x = y
	}
	return strconv.FormatUint(x, 10), nil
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
	return a.closePreparation(ctx, workspace, id, "", map[string]bool{}, nil)
}
func (a *Authority) closePreparation(ctx context.Context, workspace, id, bootHold string, seen map[string]bool, carrier *contracts.Device) (contracts.PreparationRecord, error) {
	return a.closePreparationMode(ctx, workspace, id, bootHold, seen, carrier, nil)
}

// Installation retirement is admitted only by the exact durable recovery owner.
// Ordinary cleanup never obtains this deferred-closure authorization.
func (a *Authority) closePreparationMode(ctx context.Context, workspace, id, bootHold string, seen map[string]bool, carrier *contracts.Device, retirement *runtimePreparationRetirement) (contracts.PreparationRecord, error) {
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
	lock.Lock()
	revision, err := a.Store.Get(ctx, "preparation", id, &r)
	if err != nil {
		lock.Unlock()
		return r, err
	}
	if r.State == "resources_closed" {
		defer lock.Unlock()
		d, loadErr := a.Device(ctx, r.DeviceID)
		if loadErr != nil {
			return r, loadErr
		}
		retired, retireErr := a.retirePreparationBinding(ctx, r, d, bootHold != "" || retirement != nil)
		if retireErr != nil || retired == nil {
			return r, retireErr
		}
		return r, a.commitPreparation(ctx, r, revision, retired, "device.preparation_binding_retired")
	}
	d, err := a.Device(ctx, r.DeviceID)
	if err != nil {
		lock.Unlock()
		return r, err
	}
	if (d.HoldID != "" || d.ActiveInputID != "") && (bootHold == "" || !d.Fenced || d.HoldID != bootHold) {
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
	d.Control = contracts.DeviceControl{Status: "unprepared", CheckedAt: store.Now(), Basis: "native preparation connection has been retired"}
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
	// Keep the current wireless carrier and credentials alive until all earlier
	// native producers retire. The carrier is an explicit pinned candidate, never
	// an address discovered as a fallback during cleanup.
	if carrier == nil && r.Kind == "wireless" && r.BindingProof["nativeIdentityVerified"] == true &&
		r.CandidateDevice.DebugTarget == providers.Parameter(r, "address") &&
		d.PlatformIdentityRef == r.CandidateDevice.PlatformIdentityRef && d.BootIdentity == r.CandidateDevice.BootIdentity &&
		d.ProviderInstance == r.CandidateDevice.ProviderInstance && d.JournalInstanceID == r.CandidateDevice.JournalInstanceID && d.ControllerBinding == r.CandidateDevice.ControllerBinding &&
		providers.ValidatePreparationCarrier(r, r.CandidateDevice) == nil {
		copy := r.CandidateDevice
		carrier = &copy
	}
	if (r.Kind == "wireless" && (len(r.Dependencies) != 1 || providers.Parameter(r, "sourcePreparationId") != r.Dependencies[0])) || (r.Kind != "wireless" && len(r.Dependencies) != 0) {
		return r, errors.New("PREPARATION_DEPENDENCY_OWNER_MISMATCH")
	}
	for _, dependency := range r.Dependencies {
		var parent contracts.PreparationRecord
		if _, err = a.Store.Get(ctx, "preparation", dependency, &parent); err != nil {
			return r, err
		}
		if dependency == r.PreparationID || parent.PreparationID != dependency || parent.DeviceID != r.DeviceID || parent.CandidateDevice.PreparationID != parent.PreparationID || !sameNativeBindingIdentity(parent.CandidateDevice, r.BaseDevice) || (parent.State != "completed" && parent.State != "closing" && parent.State != "needs_attention" && parent.State != "resources_closed") {
			return r, errors.New("PREPARATION_DEPENDENCY_OWNER_MISMATCH")
		}
		if _, err = a.closePreparation(bound, parent.WorkspaceID, dependency, bootHold, seen, carrier); err != nil {
			persist, cancelPersist := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			lock.Lock()
			currentRevision, loadErr := a.Store.Get(persist, "preparation", id, &r)
			if loadErr == nil {
				r.State = "needs_attention"
				r.UpdatedAt = store.Now()
				loadErr = a.commitPreparation(persist, r, currentRevision, nil, "device.preparation_dependency_unresolved")
			}
			lock.Unlock()
			cancelPersist()
			return r, errors.Join(err, loadErr)
		}
	}
	deferredInstallation := false
	if retirement != nil {
		intent := retirement.intent
		if intent.SourcePreparation.PreparationID != id || runtimePreparationSnapshot(r) != runtimePreparationSnapshot(intent.SourcePreparation) || intent.Stage != "closing_producers" && intent.Stage != "boundary_observed" {
			return r, errors.New("RUNTIME_RECOVERY_SOURCE_CHANGED")
		}
		if _, e := a.runtimeOwner(bound, intent, false); e != nil {
			return r, e
		}
	}
	for index := len(r.Resources) - 1; index >= 0; index-- {
		resource := r.Resources[index]
		if resource.Status == "closed" {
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
		var closeErr error
		deferredGuestMaterial := false
		if dispatched && retirement != nil && runtimeStoppedSource(retirement.intent) && (resource.Kind == "harmony_native_process" || resource.Kind == "harmony_uitest_process") {
			if retirement.boundary {
				boundary, err := a.runtimeBoundary(bound, retirement.intent)
				if err != nil {
					return r, err
				}
				proof = boundary.ProofID
			} else {
				runtimeAdapter, ok := adapter.(providers.RuntimeRecoveryAdapter)
				if !ok {
					return r, errors.New("RUNTIME_RECOVERY_SOURCE_UNSUPPORTED")
				}
				snapshot, err := inspectRecoveryRuntime(bound, runtimeAdapter, r.BaseDevice, retirement.intent)
				if err != nil || snapshot.State != "Shutdown" || !snapshot.OldInstanceAbsent || !snapshot.RunnerAbsent {
					return r, errors.New("RUNTIME_RECOVERY_STOPPED_SOURCE_CHANGED")
				}
				proof = "runtime-source-absent:" + retirement.intent.IntentID + ":" + retirement.intent.RoundID + ":" + runtimeDigest(retirement.intent.StoppedSource)
			}
		} else if dispatched && retirement != nil && runtimeStoppedSource(retirement.intent) && resource.Kind == "harmony_uitest_material" {
			if !retirement.boundary {
				deferredInstallation = true
				deferredGuestMaterial = true
			} else {
				if _, err := a.runtimeBoundary(bound, retirement.intent); err != nil {
					return r, err
				}
				closer, ok := adapter.(providers.RuntimeSourceAdapter)
				if !ok {
					return r, errors.New("RUNTIME_RECOVERY_SOURCE_UNSUPPORTED")
				}
				proof, closeErr = closer.CloseRuntimeSourceMaterial(bound, r, resource, *retirement.intent.Source, retirement.intent.After)
			}
		} else if dispatched && runtimeInstallResource(resource) && runtimeResourceUnknown(r, resource.ResourceID) && retirement != nil {
			if retirement.boundary {
				boundary, e := a.runtimeBoundary(bound, retirement.intent)
				if e != nil {
					return r, e
				}
				proof = boundary.ProofID
			} else {
				// The original outcome remains unknown. A real VM boundary, not process
				// absence or current package presence, must retire the guest installer.
				deferredInstallation = true
				continue
			}
		} else if dispatched {
			if inspector, ok := adapter.(providers.PreparationInstallationInspector); ok {
				inspected, inspectErr := inspector.InspectPreparationInstallation(bound, r, resource)
				if inspectErr != nil {
					return r, inspectErr
				}
				var checkpointErr error
				r, checkpointErr = a.checkpointPreparationInstallation(bound, r, resource, inspected)
				if checkpointErr != nil {
					return r, checkpointErr
				}
			}
			remote := resource.Kind == "android_native_process" || resource.Kind == "harmony_key_probe" || resource.Kind == "harmony_native_process" || resource.Kind == "harmony_uitest_process" || resource.Kind == "harmony_uitest_material"
			if carrier != nil && remote {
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
		if deferredGuestMaterial {
			resource.Status = "pending"
			resource.ProofRef = ""
			resource.Reason = "awaiting_new_runtime_material_cleanup"
		} else if closeErr != nil || proof == "" {
			resource.Status = "unresolved"
			resource.Reason = "closure_unconfirmed"
		}
		persist, cancelPersist := context.WithTimeout(context.Background(), 5*time.Second)
		lock.Lock()
		revision, err = a.Store.Get(persist, "preparation", id, &r)
		if err == nil {
			r.Resources[index] = resource
			if !deferredGuestMaterial && (closeErr != nil || proof == "") {
				r.State = "needs_attention"
			}
			err = a.commitPreparation(persist, r, revision, nil, "device.preparation_resource_closed")
		}
		lock.Unlock()
		cancelPersist()
		if err != nil {
			return r, err
		}
		if deferredGuestMaterial {
			continue
		}
		if closeErr != nil {
			return r, closeErr
		}
		if proof == "" {
			return r, errors.New("PREPARATION_CLOSURE_UNCONFIRMED")
		}
	}
	lock.Lock()
	defer lock.Unlock()
	revision, err = a.Store.Get(ctx, "preparation", id, &r)
	if err != nil {
		return r, err
	}
	r.State = "resources_closed"
	event := "device.preparation_resources_closed"
	if deferredInstallation {
		r.State = "needs_attention"
		event = "device.preparation_host_resources_closed"
	}
	r.UpdatedAt = store.Now()
	d, err = a.Device(ctx, r.DeviceID)
	if err != nil {
		return r, err
	}
	retired, err := a.retirePreparationBinding(ctx, r, d, bootHold != "" || retirement != nil)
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
	if recovering || r.KeepFenced || r.State != "resources_closed" || d.PreparationID != r.PreparationID || d.DeviceID != r.DeviceID {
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
	if err := a.runtimeNoInputOwner(ctx, d); err != nil {
		if err.Error() == "RUNTIME_RECOVERY_PREPARATION_DEVICE_BUSY" {
			return nil, nil
		}
		return nil, err
	}
	var owner runtimeRecoveryOwner
	if _, err := a.Store.Get(ctx, "runtime_recovery_owner", d.DeviceID, &owner); err == nil {
		return nil, nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	next := d
	next.PreparationID, next.ProviderInstance, next.ControllerBinding, next.JournalInstanceID, next.ConnectionGeneration = "", "", "", "", ""
	next.Fenced = false
	next.Readiness = make(map[string]contracts.Readiness, len(d.Readiness)+1)
	for key, value := range d.Readiness {
		next.Readiness[key] = value
	}
	next.Readiness["program"] = contracts.Readiness{Status: "needs_setup", Basis: "native preparation resources are closed; prepare a new execution connection"}
	next.Control = contracts.DeviceControl{Status: "unprepared", CheckedAt: store.Now(), Basis: "native preparation resources are closed"}
	return &next, nil
}
func (a *Authority) endPreparationExecution(id, device string, call *preparationCall) {
	persist, cancel := context.WithTimeout(context.Background(), 5*time.Second)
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
		err = errors.New("PREPARATION_MUST_BE_RESOLVED")
	}
	return record, err
}

func (a *Authority) completedPreparationRecord(ctx context.Context, d contracts.Device) (contracts.PreparationRecord, error) {
	var record contracts.PreparationRecord
	if d.PreparationID == "" {
		return record, errors.New("PREPARATION_MUST_BE_RESOLVED")
	}
	if _, err := a.Store.Get(ctx, "preparation", d.PreparationID, &record); err != nil {
		return record, err
	}
	if record.PreparationID != d.PreparationID || record.DeviceID != d.DeviceID || record.State != "completed" || record.CandidateDevice.PreparationID != record.PreparationID || !sameNativeBindingIdentity(record.CandidateDevice, d) {
		return record, errors.New("PREPARATION_MUST_BE_RESOLVED")
	}
	return record, nil
}

// Epoch/fence/hold state may change while this connection remains the same.
func sameNativeBindingIdentity(a, b contracts.Device) bool {
	return a.DeviceID == b.DeviceID && a.Platform == b.Platform && a.Kind == b.Kind && a.PlatformIdentityRef == b.PlatformIdentityRef && a.DebugTarget == b.DebugTarget && a.BootIdentity == b.BootIdentity && a.ProviderInstance == b.ProviderInstance && a.ControllerBinding == b.ControllerBinding && a.JournalInstanceID == b.JournalInstanceID && a.ConnectionGeneration == b.ConnectionGeneration
}
