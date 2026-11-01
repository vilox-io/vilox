package authority

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

// This record and its critical closure belong to the original NativeInput's
// hold. There is no second operation or recovery owner. A persisted permit is
// necessary but insufficient: only the original live call may dispatch it.
type nativeLifecycleSource struct {
	Spec              providers.LifecycleSourceSpec        `json:"spec"`
	Binding           providers.LifecycleSourceBinding     `json:"binding"`
	OwnerScope        string                               `json:"ownerScope"`
	WorkspaceRevision int64                                `json:"workspaceRevision"`
	Phase             string                               `json:"phase"`
	Artifact          nativeLifecycleArtifact              `json:"artifact"`
	Inspection        *providers.LifecycleSourceInspection `json:"inspection,omitempty"`
	Error             string                               `json:"error,omitempty"`
}

type nativeLifecycleArtifact struct {
	State        string `json:"state"`
	Path         string `json:"path"`
	Original     string `json:"original"`
	Hash         string `json:"hash,omitempty"`
	Size         int64  `json:"size,omitempty"`
	ExpectedHash string `json:"expectedHash,omitempty"`
	ExpectedSize int64  `json:"expectedSize,omitempty"`
}

func nativeLifecycleOperation(op string, params map[string]any) bool {
	return op == "install" || op == "reset" && params["mode"] == "reinstall"
}

func lifecycleClosureID(input string) string { return "native-lifecycle:" + input }

// A returned interruption is no longer a live call, but its original package
// transaction still needs source retirement before the hold can be released.
func lifecycleOutcomeUnresolved(input contracts.NativeInput) bool {
	return input.Settlement == "running" || input.Settlement == "interrupted"
}

func (s nativeLifecycleSource) closure() contracts.ResourceClosure {
	c := contracts.ResourceClosure{ResourceID: lifecycleClosureID(s.Spec.Command.RequestID), Kind: "native_lifecycle_source", OwnerScope: s.OwnerScope, OwnerID: s.Spec.OwnerID, DeviceID: s.Spec.Device.DeviceID, Critical: true, RequiredForVerdict: true, Status: "pending", Metadata: map[string]any{"sourceId": s.Spec.SourceID, "inputId": s.Spec.Command.RequestID}}
	if s.Phase == "closed" && s.Inspection != nil {
		c.Status = "closed"
		c.ProofRef = s.Inspection.RetirementProof
		if c.ProofRef == "" && s.Inspection.Receipt != nil {
			c.ProofRef = s.Inspection.Receipt.TerminalBasis
		}
	}
	return c
}

// Lifecycle parameter schemas contain strings only. They are validated before
// admission and again when loading this private record, so a shallow map copy
// is complete; no arbitrary opaque payload or JSON/panic clone is involved.
func copyLifecycleSpec(s providers.LifecycleSourceSpec) providers.LifecycleSourceSpec {
	s.Device.Readiness = maps.Clone(s.Device.Readiness)
	s.Device.Capabilities = maps.Clone(s.Device.Capabilities)
	for name, capability := range s.Device.Capabilities {
		capability.SupportedKeys = slices.Clone(capability.SupportedKeys)
		s.Device.Capabilities[name] = capability
	}
	s.Device.Architectures = slices.Clone(s.Device.Architectures)
	s.Device.Presence.Carriers = slices.Clone(s.Device.Presence.Carriers)
	s.Command.Params = maps.Clone(s.Command.Params)
	s.Command.Observation.Viewport = maps.Clone(s.Command.Observation.Viewport)
	return s
}
func copyLifecycleBinding(b providers.LifecycleSourceBinding) providers.LifecycleSourceBinding {
	b.Spec = copyLifecycleSpec(b.Spec)
	b.State = maps.Clone(b.State)
	return b
}
func copyLifecycleInspection(snapshot providers.LifecycleSourceInspection) providers.LifecycleSourceInspection {
	snapshot.Binding = copyLifecycleBinding(snapshot.Binding)
	snapshot.Receipt = copyLifecycleReceipt(snapshot.Receipt)
	snapshot.Evidence = maps.Clone(snapshot.Evidence)
	for name, raw := range snapshot.Evidence {
		snapshot.Evidence[name] = slices.Clone(raw)
	}
	return snapshot
}
func copyLifecycleReceipt(r *contracts.Receipt) *contracts.Receipt {
	if r == nil {
		return nil
	}
	copied := *r
	return &copied
}

func (a *Authority) nativeLifecycleSource(ctx context.Context, workspace string, i contracts.NativeInput) (nativeLifecycleSource, error) {
	var s nativeLifecycleSource
	_, err := a.Store.GetInWorkspace(ctx, "native_lifecycle_source", i.InputID, workspace, &s)
	if err != nil {
		return s, err
	}
	c, d := s.Spec.Command, s.Spec.Device
	switch s.Phase {
	case "reserved", "preparing", "prepared", "permitted", "closed":
	default:
		return s, errors.New("NATIVE_LIFECYCLE_PHASE_INVALID")
	}
	switch s.Artifact.State {
	case "reserved", "creating", "owned", "absent", "conflict":
	default:
		return s, errors.New("NATIVE_ARTIFACT_STATE_INVALID")
	}
	if !reflect.DeepEqual(s.Binding.Spec, s.Spec) {
		return s, errors.New("NATIVE_LIFECYCLE_SOURCE_SPEC_CHANGED")
	}
	if err := validateLifecycleBinding(s, s.Binding); err != nil {
		return s, err
	}
	if s.Phase == "closed" && (s.Inspection == nil || !s.Inspection.ProducerClosed || !s.Inspection.MaterialClosed) {
		return s, errors.New("NATIVE_LIFECYCLE_CLOSURE_UNCONFIRMED")
	}

	if err := contracts.Validate("input:"+c.Operation, c.Params); err != nil {
		return s, errors.New("NATIVE_LIFECYCLE_PARAMETERS_INVALID")
	}

	if s.Spec.WorkspaceID != workspace || s.Spec.SourceID == "" || s.Spec.HoldID != i.HoldID || s.Spec.OwnerID != i.OwnerID || s.Spec.AttemptID != i.AttemptID || d.DeviceID != i.DeviceID || c.RequestID != i.InputID || s.Spec.RequestHash != i.PayloadHash || c.SessionID != i.SessionID || c.SessionID != d.SessionID || c.Operation != i.Operation || i.CertaintyMode != "verified_tool_receipt" || !nativeLifecycleOperation(c.Operation, c.Params) {
		return s, errors.New("NATIVE_LIFECYCLE_SOURCE_MISMATCH")
	}
	var h contracts.Hold
	if _, err = a.Store.GetInWorkspace(ctx, "hold", s.Spec.HoldID, workspace, &h); err != nil {
		return s, err
	}
	if h.DeviceID != i.DeviceID || h.OwnerID != i.OwnerID || h.OwnerKind != s.OwnerScope || h.Epoch != i.Epoch {
		return s, errors.New("NATIVE_LIFECYCLE_OWNER_MISMATCH")
	}
	path, err := a.appArtifactPath(s.Spec.SourceID, d.Platform)
	if err != nil || path != s.Artifact.Path || c.Params["artifact"] != path || s.Artifact.Original == "" {
		return s, errors.New("NATIVE_LIFECYCLE_ARTIFACT_MISMATCH")
	}
	payload, ok := i.Payload.(map[string]any)
	if !ok || payload["app"] != c.Params["app"] || payload["artifact"] != s.Artifact.Original {
		return s, errors.New("NATIVE_LIFECYCLE_REQUEST_MISMATCH")
	}
	expectedParams := maps.Clone(payload)
	expectedParams["artifact"] = s.Artifact.Path
	if !reflect.DeepEqual(c.Params, expectedParams) || c.ProtocolVersion != contracts.NativeProtocolVersion || !reflect.DeepEqual(c.Observation, contracts.NativeCaptureRef{}) {
		return s, errors.New("NATIVE_LIFECYCLE_REQUEST_MISMATCH")
	}

	if _, err = time.Parse(time.RFC3339Nano, s.Spec.Deadline); err != nil {
		return s, errors.New("NATIVE_LIFECYCLE_DEADLINE_INVALID")
	}
	var closure contracts.ResourceClosure
	if _, err = a.Store.GetInWorkspace(ctx, "closure", lifecycleClosureID(i.InputID), workspace, &closure); err != nil {
		return s, err
	}
	expected := s.closure()
	if err := contracts.Validate("ResourceClosure", closure); err != nil {
		return s, err
	}
	if !reflect.DeepEqual(closure, expected) {
		return s, errors.New("NATIVE_LIFECYCLE_CLOSURE_MISMATCH")
	}
	return s, nil
}

// Lifecycle preparation registers its live call before releasing the state
// lane. Its effect-free reservation still checks the common admission's CAS
// guards; a Stop or connection change between phases cannot grant a permit.
type lifecycleAdmission struct {
	input     contracts.NativeInput
	device    contracts.Device
	source    nativeLifecycleSource
	nativeCtx context.Context
	cancel    context.CancelFunc
	call      *liveCall
}

func (a *Authority) inputLifecycleSource(ctx context.Context, workspace string, h contracts.Hold, d contracts.Device, i contracts.NativeInput, command contracts.NativeCommand, p providers.LifecycleSource, scope *inputScope, budget time.Duration, settledState *store.InputState) (contracts.NativeInput, error) {
	reservation, err := a.admitLifecycleSource(ctx, workspace, h, d, i, command, scope, budget)
	if reservation == nil {
		return i, err
	}
	defer reservation.cancel()
	defer a.finishCall(d.DeviceID, i.InputID, reservation.call)
	i, d, s, nativeCtx := reservation.input, reservation.device, reservation.source, reservation.nativeCtx
	if err != nil {
		if a.cancelledAdmission(err) && i.Settlement == "not_sent" {
			return a.completeReservedLifecycle(i, s, err)
		}
		return i, err
	}

	// The durable reservation owns the deterministic destination even if the
	// host dies during its single copy. Recovery never reopens the author path.
	input, err := a.openNativeLifecycleArtifact(nativeCtx, s, h)
	if err != nil {
		s.Artifact.State = "absent"
	}
	if err == nil {
		var created bool
		s.Artifact.Hash, s.Artifact.Size, created, err = copyFrozenAppArtifact(nativeCtx, input, s.Artifact.Path)
		if created {
			s.Artifact.State = "owned"
		} else {
			s.Artifact.State = "conflict"
		}
		closeErr := input.Close()
		if err == nil {
			err = closeErr
		}
		if err == nil && s.Artifact.ExpectedHash != "" && (s.Artifact.Hash != s.Artifact.ExpectedHash || s.Artifact.Size != s.Artifact.ExpectedSize) {
			err = errors.New("NATIVE_FROZEN_INSTALL_ASSET_CHANGED")
		}
	}
	if err != nil {
		return a.failLifecycleSource(nativeCtx, i, s, p, err, false)
	}
	if err = a.checkpointLifecycle(s, "input.lifecycle_artifact"); err != nil {
		return a.lifecycleUncertain(s, i)
	}
	if err = a.guardLifecyclePreparation(nativeCtx, i, s, d); err != nil {
		return a.failLifecycleSource(nativeCtx, i, s, p, err, false)
	}

	binding, prepareErr := p.PrepareLifecycle(nativeCtx, copyLifecycleSpec(s.Spec))
	if err = validateLifecycleBinding(s, binding); err != nil {
		// Never replace the original specification with untrusted adapter output.
		return a.failLifecycleSource(nativeCtx, i, s, p, err, true)
	}
	s.Binding = copyLifecycleBinding(binding)
	s.Phase = "prepared"
	if prepareErr != nil {
		s.Error = prepareErr.Error()
	}
	if err = a.checkpointLifecycle(s, "input.lifecycle_prepared"); err != nil {
		// The gate has not been granted. Best-effort permanent retirement uses the
		// actual returned binding; failed persistence cannot authorize dispatch.
		_, _ = a.retireLifecycleSource(nativeCtx, i, s, p)
		return a.lifecycleUncertain(s, i)
	}
	if prepareErr != nil || !binding.Ready {
		if prepareErr == nil {
			prepareErr = errors.New("NATIVE_LIFECYCLE_SOURCE_NOT_READY")
		}
		return a.failLifecycleSource(nativeCtx, i, s, p, prepareErr, true)
	}
	if err = a.permitLifecycle(nativeCtx, i, s, d); err != nil {
		return a.failLifecycleSource(nativeCtx, i, s, p, err, true)
	}
	// A lost permit acknowledgement is inspected on this exact source; it never
	// permits another Dispatch call or a fresh package-manager invocation.
	dispatchErr := p.DispatchLifecycle(nativeCtx, copyLifecycleBinding(s.Binding))
	result := i
	_, inspectErr := awaitLifecycleInspection(nativeCtx, p, s.Binding, func(snapshot providers.LifecycleSourceInspection) error {
		var persistErr error
		result, persistErr = a.applyLifecycleInspection(context.WithoutCancel(ctx), result, s, snapshot, true)
		return persistErr
	})
	if inspectErr != nil {
		if dispatchErr == nil {
			dispatchErr = inspectErr
		}
		return a.failLifecycleSource(nativeCtx, i, s, p, dispatchErr, true)
	}
	// The actual terminal result was persisted when first observed, even if
	// its producer took longer to exit. Material retirement cannot replace it.
	result, err = a.retireLifecycleSource(nativeCtx, result, s, p)
	if err != nil {
		return result, err
	}
	if lifecycleOutcomeUnresolved(result) {
		return result, &Error{Code: "NATIVE_EXECUTION_INTERRUPTED", InputID: i.InputID, Settlement: result.Settlement}
	}
	if settledState != nil {
		state, readErr := a.Store.InputState(context.WithoutCancel(ctx), h.OwnerID, d.DeviceID)
		if readErr != nil {
			return result, readErr
		}
		*settledState = state
	}
	return result, nil
}

func (a *Authority) admitLifecycleSource(ctx context.Context, workspace string, h contracts.Hold, d contracts.Device, i contracts.NativeInput, command contracts.NativeCommand, scope *inputScope, budget time.Duration) (reservation *lifecycleAdmission, err error) {
	lane := a.lane(d.DeviceID)
	lane.Lock()
	defer lane.Unlock()
	sourceID := store.ID("native_source")
	destination, err := a.appArtifactPath(sourceID, d.Platform)
	if err != nil {
		return reservation, err
	}
	command.Params = maps.Clone(command.Params)
	original, _ := command.Params["artifact"].(string)
	command.Params["artifact"] = destination
	operationDeadline := time.Now().Add(budget)
	if outer, ok := ctx.Deadline(); ok && outer.Before(operationDeadline) {
		operationDeadline = outer
	}
	s := nativeLifecycleSource{Spec: providers.LifecycleSourceSpec{SourceID: sourceID, RequestHash: i.PayloadHash, WorkspaceID: workspace, HoldID: h.HoldID, OwnerID: h.OwnerID, AttemptID: i.AttemptID, Deadline: operationDeadline.UTC().Format(time.RFC3339Nano), Device: d, Command: command}, OwnerScope: h.OwnerKind, WorkspaceRevision: scope.revision, Phase: "reserved", Artifact: nativeLifecycleArtifact{Path: destination, Original: original, State: "reserved"}}
	s.Spec = copyLifecycleSpec(s.Spec)
	s.Binding.Spec = copyLifecycleSpec(s.Spec)
	if err = a.nativeLifecycleArtifactOrigin(ctx, &s, h); err != nil {
		return reservation, err
	}
	if err = contracts.Validate("ResourceClosure", s.closure()); err != nil {
		return reservation, err
	}
	docs := []store.Doc{{Kind: "input", ID: i.InputID, Workspace: workspace, Value: i, CreateOnly: true}, {Kind: "native_lifecycle_source", ID: i.InputID, Workspace: workspace, Value: s, CreateOnly: true}, {Kind: "closure", ID: lifecycleClosureID(i.InputID), Workspace: workspace, Value: s.closure(), CreateOnly: true}}
	if err = a.commitInputAdmission(ctx, scope, d.DeviceID, docs, "input.lifecycle_reserved", i.InputID); err != nil {
		return reservation, err
	}
	deadline, _ := time.Parse(time.RFC3339Nano, s.Spec.Deadline)
	nativeCtx, cancel := context.WithDeadline(context.WithoutCancel(ctx), deadline)
	call := a.registerCall(d.DeviceID, i.InputID, cancel)
	a.mu.Lock()
	call.Lifecycle = true
	a.mu.Unlock()
	reservation = &lifecycleAdmission{input: i, device: d, source: s, nativeCtx: nativeCtx, cancel: cancel, call: call}
	if err = ctx.Err(); err != nil {
		return reservation, err
	}
	dispatch := i
	dispatch.StudioState, dispatch.Settlement = "dispatching", "running"
	next := d
	next.ActiveInputID = i.InputID
	s.Phase = "preparing"
	s.Artifact.State = "creating"
	// Cancellation still closes admission before local materialization or the
	// external lifecycle producer starts. Once admitted, nativeCtx owns settlement.
	admissionCtx, admissionDone := context.WithDeadline(ctx, deadline)
	err = a.commitInputAdmission(admissionCtx, scope, d.DeviceID, []store.Doc{{Kind: "input", ID: i.InputID, Workspace: workspace, Value: dispatch}, {Kind: "device", ID: d.DeviceID, Value: next}, {Kind: "native_lifecycle_source", ID: i.InputID, Workspace: workspace, Value: s}}, "input.lifecycle_preparing", i.InputID)
	cancelled := admissionCtx.Err()
	admissionDone()
	if err != nil {
		return reservation, err
	}
	i, d = dispatch, next
	if cancelled != nil {
		result, cancelErr := a.settleUnsentAdmission(ctx, workspace, i, d, cancelled)
		reservation.input, reservation.device, reservation.source = result, d, s
		return reservation, cancelErr
	}
	reservation.input, reservation.device, reservation.source = i, d, s
	return reservation, nil
}

func validateLifecycleBinding(s nativeLifecycleSource, b providers.LifecycleSourceBinding) error {
	if !reflect.DeepEqual(s.Spec, b.Spec) {
		return errors.New("NATIVE_LIFECYCLE_SOURCE_SPEC_CHANGED")
	}
	if s.Binding.Kind != "" && (s.Binding.Kind != b.Kind || s.Binding.Ready && !reflect.DeepEqual(s.Binding.State, b.State)) {
		return errors.New("NATIVE_LIFECYCLE_SOURCE_BINDING_CHANGED")
	}

	// Before a remote stage the adapter may return only the original Spec. Once
	// it publishes any source metadata the local frozen identity must be exact.
	if b.Kind == "" && !b.Ready && len(b.State) == 0 {
		return nil
	}
	if b.Kind == "" || b.State["artifactPath"] != s.Artifact.Path || b.State["artifactHash"] != s.Artifact.Hash || b.State["artifactSize"] != strconv.FormatInt(s.Artifact.Size, 10) {
		return errors.New("NATIVE_LIFECYCLE_SOURCE_ARTIFACT_CHANGED")
	}
	return nil
}

func (a *Authority) checkpointLifecycle(s nativeLifecycleSource, event string) error {
	lane := a.lane(s.Spec.Device.DeviceID)
	lane.Lock()
	defer lane.Unlock()
	var original nativeLifecycleSource
	rev, err := a.Store.GetInWorkspace(context.Background(), "native_lifecycle_source", s.Spec.Command.RequestID, s.Spec.WorkspaceID, &original)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(original.Spec, s.Spec) || original.Phase == "closed" {
		return errors.New("NATIVE_LIFECYCLE_SOURCE_CHANGED")
	}
	if original.Phase == "permitted" {
		s.Phase = original.Phase
	}
	if original.Inspection != nil {
		s.Inspection = original.Inspection
	}

	return a.Store.Batch(context.Background(), []store.Doc{{Kind: "native_lifecycle_source", ID: s.Spec.Command.RequestID, Workspace: s.Spec.WorkspaceID, Value: s, Expected: &rev}}, event, s.Spec.Command.RequestID, nil)
}

func (a *Authority) permitLifecycle(ctx context.Context, i contracts.NativeInput, s nativeLifecycleSource, expected contracts.Device) error {
	lane := a.lane(i.DeviceID)
	lane.Lock()
	defer lane.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if a.poisoned.Load() || a.Store.DispatchError() != nil {
		return errors.New("STUDIO_DURABILITY_UNAVAILABLE")
	}
	original, err := a.nativeLifecycleSource(ctx, s.Spec.WorkspaceID, i)
	if err != nil {
		return err
	}
	if original.Phase != "prepared" || !reflect.DeepEqual(original.Binding, s.Binding) || !s.Binding.Ready {
		return errors.New("NATIVE_LIFECYCLE_SOURCE_NOT_PREPARED")
	}
	h, err := a.Hold(ctx, s.Spec.HoldID, s.Spec.WorkspaceID)
	if err != nil {
		return err
	}
	var d contracts.Device
	dr, err := a.Store.Get(ctx, "device", i.DeviceID, &d)
	if err != nil {
		return err
	}
	if h.State != "active" || d.Fenced || !sameControlIdentity(expected, d) || d.ActiveInputID != i.InputID || d.HoldID != h.HoldID || h.OwnerID != i.OwnerID || h.Epoch != i.Epoch {
		return errors.New("NATIVE_LIFECYCLE_OWNER_CHANGED")
	}
	scope, err := a.inputPolicy(ctx, s.Spec.WorkspaceID, i.AttemptID, h)
	if err != nil {
		return err
	}
	if scope.revision != s.WorkspaceRevision {
		return errors.New("INPUT_POLICY_CHANGED")
	}
	var hr int64
	hr, err = a.Store.GetInWorkspace(ctx, "hold", h.HoldID, s.Spec.WorkspaceID, &h)
	if err != nil {
		return err
	}
	scope.guards = append(scope.guards, store.Doc{Kind: "hold", ID: h.HoldID, Workspace: s.Spec.WorkspaceID, Expected: &hr, ReadOnly: true}, store.Doc{Kind: "device", ID: d.DeviceID, Expected: &dr, ReadOnly: true})
	s.Phase = "permitted"
	return a.commitInputAdmission(ctx, &scope, i.DeviceID, []store.Doc{{Kind: "native_lifecycle_source", ID: i.InputID, Workspace: s.Spec.WorkspaceID, Value: s}}, "input.lifecycle_permitted", i.InputID)
}

func (a *Authority) completeReservedLifecycle(i contracts.NativeInput, s nativeLifecycleSource, cause error) (contracts.NativeInput, error) {
	inspection := providers.LifecycleSourceInspection{Binding: s.Binding, ProducerClosed: true, MaterialClosed: true, RetirementProof: "never-prepared:" + s.Spec.SourceID}
	// This is a local reservation proof, never a fabricated platform receipt.
	result, err := a.applyLifecycleInspection(context.Background(), i, s, inspection, true)
	if err != nil {
		return i, err
	}
	return result, cause
}

func (a *Authority) failLifecycleSource(ctx context.Context, i contracts.NativeInput, s nativeLifecycleSource, p providers.LifecycleSource, cause error, remotePossible bool) (contracts.NativeInput, error) {
	s.Error = cause.Error()
	_ = a.checkpointLifecycle(s, "input.lifecycle_unresolved")
	if !remotePossible {
		// The provider has not been entered. The persisted preparing marker still
		// owns local material; only this live call can attest that boundary.
		inspection := providers.LifecycleSourceInspection{Binding: s.Binding, ProducerClosed: true, MaterialClosed: true, RetirementProof: "never-prepared:" + s.Spec.SourceID}
		if result, err := a.applyLifecycleInspection(context.Background(), i, s, inspection, true); err == nil {
			return result, cause
		}
	} else if result, err := a.retireLifecycleSource(ctx, i, s, p); err == nil {
		if !lifecycleOutcomeUnresolved(result) {
			return result, nil
		}
		return result, &Error{Code: "NATIVE_EXECUTION_INTERRUPTED", InputID: i.InputID, Settlement: result.Settlement}
	}

	return a.lifecycleUncertain(s, i)
}

func (a *Authority) applyLifecycleInspection(ctx context.Context, i contracts.NativeInput, s nativeLifecycleSource, inspection providers.LifecycleSourceInspection, retirement bool) (contracts.NativeInput, error) {
	if err := validateLifecycleEvidence(inspection.Evidence); err != nil {
		return i, err
	}
	inspection = copyLifecycleInspection(inspection)
	if err := validateLifecycleBinding(s, inspection.Binding); err != nil {
		return i, err
	}
	if inspection.Receipt != nil && (!matches(i, *inspection.Receipt) || !terminal(*inspection.Receipt) || inspection.Receipt.Source != "verified_tool_receipt" || inspection.Receipt.At == "") {
		return i, errors.New("NATIVE_LIFECYCLE_RECEIPT_MISMATCH")
	}
	proof := inspection.RetirementProof
	if proof == "" && inspection.Receipt != nil {
		proof = inspection.Receipt.TerminalBasis
	}
	closed := inspection.ProducerClosed && inspection.MaterialClosed && proof != ""
	if inspection.RetirementProof != "" && !retirement {
		return i, errors.New("NATIVE_LIFECYCLE_RETIREMENT_NOT_REQUESTED")
	}
	lane := a.lane(i.DeviceID)
	lane.Lock()
	defer lane.Unlock()
	current, err := a.nativeLifecycleSource(ctx, s.Spec.WorkspaceID, i)
	if err != nil {
		return i, err
	}
	if !reflect.DeepEqual(current.Spec, s.Spec) {
		return i, errors.New("NATIVE_LIFECYCLE_SOURCE_CHANGED")
	}
	var recorded contracts.NativeInput
	ir, err := a.Store.GetInWorkspace(ctx, "input", i.InputID, s.Spec.WorkspaceID, &recorded)
	if err != nil {
		return i, err
	}
	if !sameLifecycleInput(recorded, i) {
		return i, errors.New("NATIVE_LIFECYCLE_INPUT_CHANGED")
	}
	if recorded.Receipt.InputID != "" && inspection.Receipt != nil && !reflect.DeepEqual(recorded.Receipt, *inspection.Receipt) {
		return i, errors.New("NATIVE_LIFECYCLE_TERMINAL_RESULT_CHANGED")
	}

	if current.Phase == "closed" {
		return recorded, nil
	}
	if current.Inspection != nil {
		if inspection.Evidence == nil {
			inspection.Evidence = make(map[string][]byte)
		}
		for name, raw := range current.Inspection.Evidence {
			if latest, exists := inspection.Evidence[name]; exists && !slices.Equal(raw, latest) {
				return i, errors.New("NATIVE_LIFECYCLE_SOURCE_EVIDENCE_CHANGED")
			}
			if _, exists := inspection.Evidence[name]; !exists {
				inspection.Evidence[name] = slices.Clone(raw)
			}
		}
	}
	if err := validateLifecycleEvidence(inspection.Evidence); err != nil {
		return i, err
	}
	if current.Inspection != nil && current.Inspection.Receipt != nil {
		if inspection.Receipt != nil && !reflect.DeepEqual(current.Inspection.Receipt, inspection.Receipt) {
			return i, errors.New("NATIVE_LIFECYCLE_TERMINAL_RESULT_CHANGED")
		}
		if inspection.Receipt == nil {
			inspection.Receipt = copyLifecycleReceipt(current.Inspection.Receipt)
		}
	}
	current.Binding = copyLifecycleBinding(inspection.Binding)
	current.Inspection = &inspection
	if closed {
		if err = closeNativeLifecycleArtifact(current.Artifact); err != nil {
			return i, err
		}
		// The deterministic path is already owned by this durable source. Removing
		// it is local material closure, not evidence of a package-manager outcome.

		current.Phase = "closed"
	}
	if inspection.Receipt != nil {
		r := *inspection.Receipt
		recorded.Receipt, recorded.Partial = r, r.Partial
		switch r.Outcome {
		case "native_settled_ok":
			recorded.Settlement = "settled_ok"
		case "native_settled_error":
			recorded.Settlement = "settled_error"
		case "rejected_before_effect":
			recorded.Settlement = "rejected_before_effect"
		}
	}
	if closed && lifecycleOutcomeUnresolved(recorded) && inspection.RetirementProof != "" {
		if recorded.Settlement == "running" {
			recorded.Settlement, recorded.ErrorCode, recorded.FinishedAt = "interrupted", "NATIVE_EXECUTION_INTERRUPTED", store.Now()
		}
		recorded.ReleaseProofRef = lifecycleClosureID(i.InputID)
	}
	var d contracts.Device
	dr, err := a.Store.Get(ctx, "device", i.DeviceID, &d)
	if err != nil {
		return i, err
	}
	// ActiveInputID owns the lane while the source drains, including after a
	// terminal tool receipt. Its late cleanup cannot reopen explicit Stop.
	if closed && lifecycleOutcomeUnresolved(recorded) {
		d.Fenced = true
	}
	if closed && d.ActiveInputID == i.InputID {
		d.ActiveInputID = ""
	}
	if err = contracts.Validate("ResourceClosure", current.closure()); err != nil {
		return i, err
	}
	docs := []store.Doc{{Kind: "input", ID: i.InputID, Workspace: s.Spec.WorkspaceID, Value: recorded, Expected: &ir}, {Kind: "native_lifecycle_source", ID: i.InputID, Workspace: s.Spec.WorkspaceID, Value: current}, {Kind: "closure", ID: lifecycleClosureID(i.InputID), Workspace: s.Spec.WorkspaceID, Value: current.closure()}, {Kind: "device", ID: i.DeviceID, Value: d, Expected: &dr}}
	if err = a.Store.Batch(ctx, docs, "input.lifecycle_observed", i.InputID, nil); err != nil {
		return i, err
	}
	return recorded, nil
}

func sameLifecycleInput(a, b contracts.NativeInput) bool {
	return a.InputID == b.InputID && a.OwnerID == b.OwnerID && a.DeviceID == b.DeviceID && a.AttemptID == b.AttemptID && a.Epoch == b.Epoch && a.SessionID == b.SessionID && a.PayloadHash == b.PayloadHash && a.Operation == b.Operation && a.CertaintyMode == b.CertaintyMode
}

func (a *Authority) lifecycleReleaseResolved(ctx context.Context, i contracts.NativeInput) bool {
	if i.ReleaseProofRef != lifecycleClosureID(i.InputID) {
		return false
	}
	var s nativeLifecycleSource
	if _, err := a.Store.Get(ctx, "native_lifecycle_source", i.InputID, &s); err != nil {
		return false
	}
	verified, err := a.nativeLifecycleSource(ctx, s.Spec.WorkspaceID, i)
	return err == nil && verified.Phase == "closed" && verified.Inspection != nil && verified.Inspection.ProducerClosed && verified.Inspection.MaterialClosed && verified.Inspection.RetirementProof != "" && reflect.DeepEqual(verified.Spec, verified.Inspection.Binding.Spec)
}

func (a *Authority) lifecycleUncertain(s nativeLifecycleSource, i contracts.NativeInput) (contracts.NativeInput, error) {
	lane := a.lane(i.DeviceID)
	lane.Lock()
	defer lane.Unlock()
	var recorded contracts.NativeInput
	if _, err := a.Store.GetInWorkspace(context.Background(), "input", i.InputID, s.Spec.WorkspaceID, &recorded); err != nil {
		return i, err
	}
	if !lifecycleOutcomeUnresolved(recorded) {
		return recorded, errors.New("NATIVE_LIFECYCLE_SOURCE_CLOSURE_UNCONFIRMED")
	}
	if recorded.ReleaseProofRef != "" {
		return recorded, &Error{Code: "NATIVE_EXECUTION_INTERRUPTED", InputID: i.InputID, Settlement: recorded.Settlement}
	}
	return a.uncertainLocked(s.Spec.WorkspaceID, recorded)
}

// Observe only the already-permitted task. This wait has the original absolute
// deadline and cannot renew a permit or repeat an effect. Backoff bounds HDC
// traffic while preserving prompt completion for short package operations.
func awaitLifecycleInspection(ctx context.Context, p providers.LifecycleSource, binding providers.LifecycleSourceBinding, observe func(providers.LifecycleSourceInspection) error) (providers.LifecycleSourceInspection, error) {
	delay := 50 * time.Millisecond
	var originalReceipt *contracts.Receipt
	for {
		if err := ctx.Err(); err != nil {
			return providers.LifecycleSourceInspection{}, err
		}
		snapshot, err := p.InspectLifecycle(ctx, copyLifecycleBinding(binding))
		if err != nil {
			return snapshot, err
		}
		if !reflect.DeepEqual(snapshot.Binding.Spec, binding.Spec) {
			return snapshot, errors.New("NATIVE_LIFECYCLE_SOURCE_SPEC_CHANGED")
		}
		if snapshot.RetirementProof != "" && snapshot.ProducerClosed {
			if err = observe(snapshot); err != nil {
				return snapshot, err
			}
			return snapshot, nil
		}
		if snapshot.Receipt != nil {
			if originalReceipt != nil && !reflect.DeepEqual(originalReceipt, snapshot.Receipt) {
				return snapshot, errors.New("NATIVE_LIFECYCLE_TERMINAL_RESULT_CHANGED")
			}
			if originalReceipt == nil {
				if err = observe(snapshot); err != nil {
					return snapshot, err
				}
				originalReceipt = copyLifecycleReceipt(snapshot.Receipt)
			}
			if snapshot.ProducerClosed {
				return snapshot, nil
			}
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return snapshot, ctx.Err()
		case <-timer.C:
		}
		delay = min(delay*2, 250*time.Millisecond)
	}
}

// Preparation can create remote material, so recheck its original admitted
// owner immediately after local freezing too. The later permit performs a
// second guarded admission after the returned binding has been committed.
func (a *Authority) guardLifecyclePreparation(ctx context.Context, i contracts.NativeInput, s nativeLifecycleSource, expected contracts.Device) error {
	lane := a.lane(i.DeviceID)
	lane.Lock()
	defer lane.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	h, err := a.Hold(ctx, s.Spec.HoldID, s.Spec.WorkspaceID)
	if err != nil {
		return err
	}
	var d contracts.Device
	dr, err := a.Store.Get(ctx, "device", i.DeviceID, &d)
	if err != nil {
		return err
	}
	if h.State != "active" || d.Fenced || !sameControlIdentity(expected, d) || d.ActiveInputID != i.InputID || h.OwnerID != i.OwnerID || h.Epoch != i.Epoch {
		return errors.New("NATIVE_LIFECYCLE_OWNER_CHANGED")
	}
	scope, err := a.inputPolicy(ctx, s.Spec.WorkspaceID, i.AttemptID, h)
	if err != nil {
		return err
	}
	if scope.revision != s.WorkspaceRevision {
		return errors.New("INPUT_POLICY_CHANGED")
	}
	var hr int64
	hr, err = a.Store.GetInWorkspace(ctx, "hold", h.HoldID, s.Spec.WorkspaceID, &h)
	if err != nil {
		return err
	}
	scope.guards = append(scope.guards, store.Doc{Kind: "hold", ID: h.HoldID, Workspace: s.Spec.WorkspaceID, Expected: &hr, ReadOnly: true}, store.Doc{Kind: "device", ID: d.DeviceID, Expected: &dr, ReadOnly: true})
	return a.commitInputAdmission(ctx, &scope, i.DeviceID, nil, "", i.InputID)
}

// No package material may be removed before the original host owner has
// committed its bounded lossless source records. Retire may first seal a gate;
// a newly produced terminal record is persisted before the cleanup-only call.
func (a *Authority) retireLifecycleSource(ctx context.Context, i contracts.NativeInput, s nativeLifecycleSource, p providers.LifecycleSource) (contracts.NativeInput, error) {
	snapshot, err := p.InspectLifecycle(ctx, copyLifecycleBinding(s.Binding))
	if err != nil {
		return i, err
	}
	i, err = a.applyLifecycleInspection(context.WithoutCancel(ctx), i, s, snapshot, true)
	if err != nil {
		return i, err
	}
	if snapshot.ProducerClosed && snapshot.MaterialClosed {
		return i, nil
	}
	retired, err := p.RetireLifecycle(ctx, copyLifecycleBinding(s.Binding))
	if err != nil {
		return i, err
	}
	i, err = a.applyLifecycleInspection(context.WithoutCancel(ctx), i, s, retired, true)
	if err != nil {
		return i, err
	}
	if retired.ProducerClosed && retired.MaterialClosed {
		return i, nil
	}
	if !retired.ProducerClosed || retired.Receipt == nil && retired.RetirementProof == "" {
		_, err = awaitLifecycleInspection(ctx, p, s.Binding, func(observed providers.LifecycleSourceInspection) error {
			var persistErr error
			i, persistErr = a.applyLifecycleInspection(context.WithoutCancel(ctx), i, s, observed, true)
			return persistErr
		})
		if err != nil {
			return i, err
		}
	}
	// This second call cannot dispatch an effect. Its only eligible mutation is
	// exact material closure after the same original terminal was checkpointed.
	closed, err := p.RetireLifecycle(ctx, copyLifecycleBinding(s.Binding))
	if err != nil {
		return i, err
	}
	i, err = a.applyLifecycleInspection(context.WithoutCancel(ctx), i, s, closed, true)
	if err != nil {
		return i, err
	}
	if !closed.ProducerClosed || !closed.MaterialClosed {
		return i, errors.New("NATIVE_LIFECYCLE_SOURCE_CLOSURE_UNCONFIRMED")
	}
	return i, nil
}

func validateLifecycleEvidence(records map[string][]byte) error {
	if len(records) > 32 {
		return errors.New("NATIVE_LIFECYCLE_EVIDENCE_BUDGET")
	}
	total := 0
	for name, raw := range records {
		total += len(raw)
		if name == "" || len(name) > 100 || len(raw) > 1<<20 || total > 2<<20 {
			return errors.New("NATIVE_LIFECYCLE_EVIDENCE_BUDGET")
		}
	}
	return nil
}
