package authority

import (
	"context"
	"crypto/sha256"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"encoding/hex"
	"encoding/json"
	"errors"
	"reflect"
	"sort"
	"strings"
	"time"
)

type RuntimeRecoveryInput struct {
	InputID          string `json:"inputId"`
	PayloadHash      string `json:"payloadHash"`
	OwnerID          string `json:"ownerId"`
	Epoch            string `json:"epoch"`
	ProviderInstance string `json:"providerInstance"`
	JournalInstance  string `json:"journalInstanceId"`
	SnapshotHash     string `json:"snapshotHash"`
}
type RuntimeRecoveryRequest struct {
	Subject            string
	PreparationID      string
	RoundID            string
	RetryPreparationID string
}
type RuntimeRecoveryIntent struct {
	Subject            string                            `json:"subject"`
	RoundID            string                            `json:"roundId"`
	SourceDevice       contracts.Device                  `json:"sourceDevice"`
	SourcePreparation  contracts.PreparationRecord       `json:"sourcePreparation"`
	PreviousRounds     []string                          `json:"previousRounds"`
	BoundaryProofIDs   []string                          `json:"boundaryProofIds"`
	BoundaryProofID    string                            `json:"boundaryProofId,omitempty"`
	IntentID           string                            `json:"intentId"`
	WorkspaceID        string                            `json:"workspaceId"`
	DeviceID           string                            `json:"deviceId"`
	Stage              string                            `json:"stage"`
	Status             string                            `json:"status"`
	ErrorCode          string                            `json:"errorCode,omitempty"`
	OldDevice          contracts.Device                  `json:"oldDevice"`
	OldHold            contracts.Hold                    `json:"oldHold"`
	Inputs             []RuntimeRecoveryInput            `json:"inputs"`
	Before             providers.SimulatorRuntime        `json:"before"`
	After              providers.SimulatorRuntime        `json:"after"`
	Source             *providers.SimulatorRuntimeSource `json:"source,omitempty"`
	StoppedSource      *providers.RuntimeSnapshot        `json:"stoppedSource,omitempty"`
	SourceBoundaryID   string                            `json:"sourceBoundaryId,omitempty"`
	Material           providers.RuntimeRecoveryMaterial `json:"material"`
	OldProducerClosure string                            `json:"oldProducerClosure,omitempty"`
	NewPreparationID   string                            `json:"newPreparationId,omitempty"`
	ProofID            string                            `json:"proofId,omitempty"`
	CreatedAt          string                            `json:"createdAt"`
	UpdatedAt          string                            `json:"updatedAt"`
}
type RuntimeRecoveryProof struct {
	Subject            string                     `json:"subject"`
	RoundID            string                     `json:"roundId"`
	BoundaryProofIDs   []string                   `json:"boundaryProofIds"`
	ProofID            string                     `json:"proofId"`
	IntentID           string                     `json:"intentId"`
	WorkspaceID        string                     `json:"workspaceId"`
	DeviceID           string                     `json:"deviceId"`
	OldHold            contracts.Hold             `json:"oldHold"`
	OldDevice          contracts.Device           `json:"oldDevice"`
	NewDevice          contracts.Device           `json:"newDevice"`
	Inputs             []RuntimeRecoveryInput     `json:"inputs"`
	Before             providers.SimulatorRuntime `json:"before"`
	After              providers.SimulatorRuntime `json:"after"`
	OldProducerClosure string                     `json:"oldProducerClosure"`
	At                 string                     `json:"at"`
}
type runtimeRecoveryOwner struct {
	IntentID    string `json:"intentId"`
	WorkspaceID string `json:"workspaceId"`
}

func runtimeInput(input contracts.NativeInput) RuntimeRecoveryInput {
	input.ReleaseProofRef = ""
	raw, _ := json.Marshal(input)
	digest := sha256.Sum256(raw)
	return RuntimeRecoveryInput{InputID: input.InputID, PayloadHash: input.PayloadHash, OwnerID: input.OwnerID, Epoch: input.Epoch, ProviderInstance: input.ProviderInstance, JournalInstance: input.JournalInstanceID, SnapshotHash: hex.EncodeToString(digest[:])}
}
func runtimeOldOwner(old, current contracts.Device) bool {
	return sameControlIdentity(old, current) && old.Platform == current.Platform && old.Kind == current.Kind && old.PlatformIdentityRef == current.PlatformIdentityRef && old.DebugTarget == current.DebugTarget && old.BootIdentity == current.BootIdentity
}

func runtimeSourceMatches(intent RuntimeRecoveryIntent) bool {
	if intent.Source == nil {
		return intent.StoppedSource == nil && intent.SourceBoundaryID == ""
	}
	connected := intent.Source.ProviderInstance != "" || intent.SourcePreparation.BindingProof["nativeIdentityVerified"] == true
	source, err := providers.PreparationRuntimeSource(intent.SourcePreparation, connected)
	return err == nil && source == *intent.Source && (source.Runtime == intent.Before && intent.SourceBoundaryID == "" || intent.SourceBoundaryID != "")
}

// A failed preflight may leave no replacement preparation. Only the previous
// durable boundary can then anchor the VM that this owner itself started.
func (a *Authority) runtimeSourceAnchor(ctx context.Context, intent RuntimeRecoveryIntent) error {
	if !runtimeSourceMatches(intent) {
		return errors.New("RUNTIME_RECOVERY_SOURCE_CHANGED")
	}
	if intent.SourceBoundaryID == "" {
		return nil
	}
	if len(intent.PreviousRounds) == 0 {
		return errors.New("RUNTIME_RECOVERY_SOURCE_ANCHOR_REQUIRED")
	}
	var previous RuntimeRecoveryIntent
	if _, err := a.Store.GetScoped(ctx, "runtime_recovery_round", intent.PreviousRounds[len(intent.PreviousRounds)-1], intent.WorkspaceID, &previous); err != nil {
		return err
	}
	if previous.IntentID != intent.IntentID || previous.RoundID != intent.PreviousRounds[len(intent.PreviousRounds)-1] || previous.BoundaryProofID != intent.SourceBoundaryID || previous.After != intent.Before || previous.NewPreparationID != "" || previous.Stage != "preparing" || previous.Status != "needs_attention" || !reflect.DeepEqual(previous.Source, intent.Source) || runtimePreparationSnapshot(previous.SourcePreparation) != runtimePreparationSnapshot(intent.SourcePreparation) {
		return errors.New("RUNTIME_RECOVERY_SOURCE_ANCHOR_CHANGED")
	}
	_, err := a.runtimeBoundary(ctx, previous)
	return err
}

func runtimeDispatchSource(intent RuntimeRecoveryIntent) providers.SimulatorRuntimeSource {
	source := *intent.Source
	source.Runtime = intent.Before
	if intent.SourceBoundaryID != "" {
		// The anchor proves VM publication, not a native connection in that VM.
		source.ProviderInstance, source.JournalInstanceID, source.ControllerBinding, source.ConnectionGeneration = "", "", "", ""
	}
	return source
}

func runtimeStoppedSource(intent RuntimeRecoveryIntent) bool {
	return intent.Source != nil && intent.StoppedSource != nil && runtimeSourceMatches(intent) && intent.StoppedSource.ProvesStopped(*intent.Source)
}

func inspectRecoveryRuntime(ctx context.Context, adapter providers.RuntimeRecoveryAdapter, d contracts.Device, intent RuntimeRecoveryIntent) (providers.RuntimeSnapshot, error) {
	if !runtimeSourceMatches(intent) {
		return providers.RuntimeSnapshot{}, errors.New("RUNTIME_RECOVERY_SOURCE_CHANGED")
	}
	if intent.Source != nil {
		reader, ok := adapter.(providers.RuntimeSourceAdapter)
		if !ok {
			return providers.RuntimeSnapshot{}, errors.New("RUNTIME_RECOVERY_SOURCE_UNSUPPORTED")
		}
		return reader.InspectRuntimeSource(ctx, d, runtimeDispatchSource(intent))
	}
	return adapter.InspectRuntimeRecovery(ctx, d, &intent.Before)
}

func recoveryPreparationBaseline(ctx context.Context, adapter providers.RuntimeRecoveryAdapter, d contracts.Device, r contracts.PreparationRecord, subject string) (providers.RuntimeSnapshot, *providers.SimulatorRuntimeSource, error) {
	if d.Platform != "harmony" {
		snapshot, err := adapter.InspectRuntimeRecovery(ctx, d, nil)
		if err != nil || snapshot.State != "Booted" || snapshot.Instance.Validate(d) != nil {
			return snapshot, nil, errors.New("RUNTIME_RECOVERY_BASELINE_UNCONFIRMED")
		}
		return snapshot, nil, nil
	}
	source, err := providers.PreparationRuntimeSource(r, subject == "native_inputs" && r.Kind != "boot" || r.BindingProof["nativeIdentityVerified"] == true)
	if err != nil {
		return providers.RuntimeSnapshot{}, nil, err
	}
	reader, ok := adapter.(providers.RuntimeSourceAdapter)
	if !ok {
		return providers.RuntimeSnapshot{}, nil, errors.New("RUNTIME_RECOVERY_SOURCE_UNSUPPORTED")
	}
	snapshot, err := reader.InspectRuntimeSource(ctx, d, source)
	if err != nil || snapshot.DiskIdentity != source.Disk || !(snapshot.State == "Booted" && snapshot.Instance == source.Runtime || snapshot.ProvesStopped(source)) {
		return snapshot, nil, errors.New("RUNTIME_RECOVERY_BASELINE_UNCONFIRMED")
	}
	return snapshot, &source, nil
}

func runtimePreparationMaterialMatches(r contracts.PreparationRecord, material providers.RuntimeRecoveryMaterial) bool {
	raw, err := json.Marshal(r.Parameters["productEntries"])
	var products []providers.ProductEntry
	return err == nil && contracts.DecodeJSON(raw, &products) == nil && reflect.DeepEqual(products, material.FrozenProducts) && providers.Parameter(r, "artifact") == material.FrozenArtifact && providers.Parameter(r, "artifactHash") == material.FrozenHash && providers.Parameter(r, "testArtifact") == material.FrozenTestArtifact && providers.Parameter(r, "testArtifactHash") == material.FrozenTestHash
}
func (a *Authority) runtimeInputs(ctx context.Context, workspace string, d contracts.Device, h contracts.Hold) ([]RuntimeRecoveryInput, error) {
	rows, err := a.Store.List(ctx, "input", "")
	if err != nil {
		return nil, err
	}
	inputs := []RuntimeRecoveryInput{}
	for _, raw := range rows {
		var input contracts.NativeInput
		if err = contracts.DecodeJSON(raw, &input); err != nil {
			return nil, err
		}
		if input.DeviceID != d.DeviceID || !pending(input) || a.releaseResolved(ctx, input) {
			continue
		}
		var scoped contracts.NativeInput
		_, scopeErr := a.Store.GetScoped(ctx, "input", input.InputID, workspace, &scoped)
		if scopeErr != nil || input.OwnerID != h.OwnerID || input.InputID == "" || input.PayloadHash == "" || input.ProviderInstance == "" {
			return nil, errors.New("RUNTIME_RECOVERY_INPUT_OWNER_MISMATCH")
		}
		inputs = append(inputs, runtimeInput(input))
	}
	if len(inputs) == 0 || len(inputs) > 10000 {
		return nil, errors.New("RUNTIME_RECOVERY_UNKNOWN_INPUTS_REQUIRED")
	}
	sort.Slice(inputs, func(i, j int) bool { return inputs[i].InputID < inputs[j].InputID })
	return inputs, nil
}
func (a *Authority) runtimeOwner(ctx context.Context, intent RuntimeRecoveryIntent, allowNew bool) (contracts.Device, error) {
	if !runtimeSourceMatches(intent) || intent.StoppedSource != nil && !runtimeStoppedSource(intent) {
		return contracts.Device{}, errors.New("RUNTIME_RECOVERY_SOURCE_CHANGED")
	}
	if err := a.runtimeSourceAnchor(ctx, intent); err != nil {
		return contracts.Device{}, err
	}
	current, err := a.Device(ctx, intent.DeviceID)
	if err != nil {
		return current, err
	}
	if !current.Fenced || intent.RoundID == "" || (intent.Subject != "native_inputs" && intent.Subject != "preparation") {
		return current, errors.New("RUNTIME_RECOVERY_OWNER_CHANGED")
	}
	var owner runtimeRecoveryOwner
	if _, err = a.Store.GetScoped(ctx, "runtime_recovery_owner", intent.DeviceID, intent.WorkspaceID, &owner); err != nil || owner.IntentID != intent.IntentID {
		return current, errors.New("RUNTIME_RECOVERY_OWNER_CHANGED")
	}
	if intent.Subject == "preparation" {
		if err = a.runtimeNoInputOwner(ctx, current); err != nil {
			return current, err
		}
	} else {
		if current.HoldID != intent.OldHold.HoldID {
			return current, errors.New("RUNTIME_RECOVERY_OWNER_CHANGED")
		}
		hold, e := a.Hold(ctx, current.HoldID, intent.WorkspaceID)
		if e != nil || (hold.HoldID != intent.OldHold.HoldID || hold.DeviceID != intent.DeviceID || hold.WorkspaceID != intent.WorkspaceID || hold.OwnerID != intent.OldHold.OwnerID || hold.OwnerKind != intent.OldHold.OwnerKind || hold.Epoch != intent.OldHold.Epoch || hold.State == "released") {
			return current, errors.New("RUNTIME_RECOVERY_HOLD_CHANGED")
		}
		inputs, e := a.runtimeInputs(ctx, intent.WorkspaceID, current, hold)
		if e != nil || !reflect.DeepEqual(inputs, intent.Inputs) {
			return current, errors.New("RUNTIME_RECOVERY_INPUT_SET_CHANGED")
		}
	}
	if !allowNew && !runtimeOldOwner(intent.SourceDevice, current) {
		return current, errors.New("RUNTIME_RECOVERY_OWNER_CHANGED")
	}
	if allowNew && (current.Platform != intent.SourceDevice.Platform || current.Kind != "simulator" || current.PlatformIdentityRef != intent.SourceDevice.PlatformIdentityRef || current.DebugTarget != intent.SourceDevice.DebugTarget) {
		return current, errors.New("RUNTIME_RECOVERY_OWNER_CHANGED")
	}
	var source contracts.PreparationRecord
	if _, err = a.Store.GetScoped(ctx, "preparation", intent.SourcePreparation.PreparationID, intent.WorkspaceID, &source); err != nil || runtimePreparationSnapshot(source) != runtimePreparationSnapshot(intent.SourcePreparation) {
		return current, errors.New("RUNTIME_RECOVERY_PREPARATION_CHANGED")
	}
	return current, nil
}

// PlanRuntimeRecovery observes and freezes identities, never dispatching a reset.
// Replanning a failed replacement is explicit and compares the saved round.
func (a *Authority) PlanRuntimeRecovery(ctx context.Context, workspace, device string, prep providers.Preparation, request RuntimeRecoveryRequest) (RuntimeRecoveryIntent, error) {
	var zero RuntimeRecoveryIntent
	if workspace == "" || a.poisoned.Load() || a.Store.DispatchError() != nil {
		return zero, errors.New("RUNTIME_RECOVERY_DURABILITY_REQUIRED")
	}
	if request.Subject != "native_inputs" && request.Subject != "preparation" {
		return zero, errors.New("RUNTIME_RECOVERY_SUBJECT_REQUIRED")
	}
	lock := a.lane(device)
	lock.Lock()
	defer lock.Unlock()
	d, err := a.Device(ctx, device)
	if err != nil {
		return zero, err
	}
	var owner runtimeRecoveryOwner
	if _, err = a.Store.Get(ctx, "runtime_recovery_owner", device, &owner); err == nil {
		if owner.WorkspaceID != workspace {
			return zero, errors.New("FORBIDDEN")
		}
		var existing RuntimeRecoveryIntent
		if _, err = a.Store.GetScoped(ctx, "runtime_recovery_intent", owner.IntentID, workspace, &existing); err != nil {
			return zero, err
		}
		if (existing.Subject != "native_inputs" && existing.Subject != "preparation") || existing.RoundID == "" {
			return zero, errors.New("RUNTIME_RECOVERY_PLAN_INVALID")
		}
		if existing.Subject != request.Subject || existing.DeviceID != device {
			return zero, errors.New("RUNTIME_RECOVERY_OWNER_CHANGED")
		}
		if request.RetryPreparationID == "" {
			return existing, nil
		}
		return a.replanRuntimeRecovery(ctx, existing, d, prep, request)
	} else if !errors.Is(err, store.ErrNotFound) {
		return zero, err
	}
	if request.RoundID != "" || request.RetryPreparationID != "" {
		return zero, errors.New("RUNTIME_RECOVERY_ROUND_CHANGED")
	}
	if d.Kind != "simulator" || !d.Fenced || d.PreparationID == "" {
		return zero, errors.New("FENCED_OWNED_SIMULATOR_REQUIRED")
	}
	adapter, ok := a.providers[d.Platform].(providers.RuntimeRecoveryAdapter)
	if !ok {
		return zero, errors.New("RUNTIME_RECOVERY_UNSUPPORTED")
	}
	var old contracts.PreparationRecord
	if _, err = a.Store.GetScoped(ctx, "preparation", d.PreparationID, workspace, &old); err != nil {
		return zero, err
	}
	if old.DeviceID != device || old.State == "preparing" || old.State == "closing" {
		return zero, errors.New("RUNTIME_RECOVERY_PREPARATION_BUSY")
	}
	var h contracts.Hold
	inputs := []RuntimeRecoveryInput{}
	if request.Subject == "preparation" {
		if request.PreparationID != old.PreparationID || old.State == "completed" || old.State == "resources_closed" || !runtimeUnknownPreparation(old) {
			return zero, errors.New("UNKNOWN_PREPARATION_REQUIRED")
		}
		if _, ok := adapter.(providers.RuntimePublicationAdapter); !ok {
			return zero, errors.New("PREPARATION_RUNTIME_RECOVERY_UNSUPPORTED")
		}
		if err = a.runtimeNoInputOwner(ctx, d); err != nil {
			return zero, err
		}
	} else {
		if request.PreparationID != "" || d.HoldID == "" || d.ProviderInstance == "" || d.ControllerBinding == "" || d.JournalInstanceID == "" || old.CandidateDevice.ProviderInstance != d.ProviderInstance || old.CandidateDevice.JournalInstanceID != d.JournalInstanceID || old.CandidateDevice.ControllerBinding != d.ControllerBinding || old.CandidateDevice.PlatformIdentityRef != d.PlatformIdentityRef || old.CandidateDevice.DebugTarget != d.DebugTarget {
			return zero, errors.New("FENCED_OWNED_SIMULATOR_REQUIRED")
		}
		h, err = a.Hold(ctx, d.HoldID, workspace)
		if err != nil || h.DeviceID != device || h.WorkspaceID != workspace || h.OwnerID == "" || h.Epoch == "" || h.State == "released" {
			return zero, errors.New("RUNTIME_RECOVERY_HOLD_CHANGED")
		}
		inputs, err = a.runtimeInputs(ctx, workspace, d, h)
		if err != nil {
			return zero, err
		}
		for _, input := range inputs {
			if input.ProviderInstance != d.ProviderInstance || input.JournalInstance != d.JournalInstanceID || input.Epoch != h.Epoch {
				return zero, errors.New("RUNTIME_RECOVERY_INPUT_OWNER_MISMATCH")
			}
		}
	}
	snapshot, source, err := recoveryPreparationBaseline(ctx, adapter, d, old, request.Subject)
	if err != nil {
		return zero, err
	}
	prep.WorkspaceID = workspace
	material, err := adapter.PlanRuntimeRecoveryMaterial(ctx, d, prep)
	if err != nil {
		return zero, err
	}
	now := store.Now()
	intent := RuntimeRecoveryIntent{IntentID: store.ID("runtime_recovery"), Subject: request.Subject, RoundID: store.ID("runtime_round"), WorkspaceID: workspace, DeviceID: device, OldDevice: d, SourceDevice: d, SourcePreparation: old, OldHold: h, Inputs: inputs, Before: snapshot.Instance, Material: material, PreviousRounds: []string{}, BoundaryProofIDs: []string{}, Stage: "planned", Status: "ready", CreatedAt: now, UpdatedAt: now}
	intent.Source = source
	if source != nil {
		intent.Before = source.Runtime
		if snapshot.State == "Shutdown" {
			intent.StoppedSource = &snapshot
		}
	}
	// The lane prevents another admission before this single owner is committed.
	current, readErr := a.Device(ctx, device)
	if readErr != nil {
		return zero, readErr
	}
	if !runtimeOldOwner(d, current) {
		return zero, errors.New("RUNTIME_RECOVERY_OWNER_CHANGED")
	}
	err = a.Store.Batch(ctx, []store.Doc{{Kind: "runtime_recovery_intent", ID: intent.IntentID, Workspace: workspace, Value: intent, CreateOnly: true}, {Kind: "runtime_recovery_owner", ID: device, Workspace: workspace, Value: runtimeRecoveryOwner{IntentID: intent.IntentID, WorkspaceID: workspace}, CreateOnly: true}}, "input.runtime_recovery_planned", device, map[string]any{"intentId": intent.IntentID, "roundId": intent.RoundID, "subject": intent.Subject, "deviceReset": false})
	return intent, err
}

func (a *Authority) saveRuntimeRecovery(ctx context.Context, intent *RuntimeRecoveryIntent, stage, status, code string) error {
	var stored RuntimeRecoveryIntent
	revision, err := a.Store.GetScoped(ctx, "runtime_recovery_intent", intent.IntentID, intent.WorkspaceID, &stored)
	if err != nil {
		return err
	}
	if stored.Stage != intent.Stage || stored.ProofID != intent.ProofID || stored.RoundID != intent.RoundID {
		return errors.New("RUNTIME_RECOVERY_STATE_CHANGED")
	}
	next := *intent
	next.Stage = stage
	next.Status = status
	next.ErrorCode = code
	next.UpdatedAt = store.Now()
	err = a.Store.Batch(ctx, []store.Doc{{Kind: "runtime_recovery_intent", ID: next.IntentID, Workspace: next.WorkspaceID, Value: next, Expected: &revision}}, "input.runtime_recovery_progress", next.DeviceID, map[string]any{"intentId": next.IntentID, "stage": stage, "status": status})
	if err == nil {
		*intent = next
	}
	return err
}
func (a *Authority) runtimeNeedsAttention(ctx context.Context, intent *RuntimeRecoveryIntent, cause error) (RuntimeRecoveryIntent, error) {
	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	err := a.saveRuntimeRecovery(persist, intent, intent.Stage, "needs_attention", "RUNTIME_RECOVERY_EVIDENCE_INCOMPLETE")
	return *intent, errors.Join(cause, err)
}

// RecoverRuntime is a Human API. A dispatch marker is committed before each
// reset mutation. Encountering a marker from an earlier invocation performs
// read-only reconciliation and returns; it never retries the unknown command.
func (a *Authority) RecoverRuntime(ctx context.Context, workspace, id, round string) (RuntimeRecoveryIntent, error) {
	var intent RuntimeRecoveryIntent
	if _, err := a.Store.GetScoped(ctx, "runtime_recovery_intent", id, workspace, &intent); err != nil {
		return intent, err
	}
	if round == "" || intent.RoundID != round || intent.Subject == "" {
		return intent, errors.New("RUNTIME_RECOVERY_ROUND_CHANGED")
	}
	if intent.Stage == "completed" {
		return intent, nil
	}
	if intent.OldDevice.Platform == "harmony" && intent.Source == nil {
		return intent, errors.New("RUNTIME_RECOVERY_SOURCE_REQUIRED")
	}
	if a.poisoned.Load() || a.Store.DispatchError() != nil {
		return intent, errors.New("RUNTIME_RECOVERY_DURABILITY_REQUIRED")
	}
	key := "runtime-recovery/" + intent.DeviceID
	bound, cancel := context.WithCancel(ctx)
	call := &preparationCall{cancel: cancel, done: make(chan struct{}), closing: true}
	a.mu.Lock()
	if a.preparations[key] != nil {
		a.mu.Unlock()
		cancel()
		return intent, errors.New("RUNTIME_RECOVERY_IN_PROGRESS")
	}
	a.preparations[key] = call
	a.mu.Unlock()
	defer a.finishPreparation(key, call)
	if _, err := a.Store.GetScoped(bound, "runtime_recovery_intent", id, workspace, &intent); err != nil {
		return intent, err
	}
	if intent.RoundID != round {
		return intent, errors.New("RUNTIME_RECOVERY_ROUND_CHANGED")
	}
	adapter, ok := a.providers[intent.OldDevice.Platform].(providers.RuntimeRecoveryAdapter)
	if !ok {
		return intent, errors.New("RUNTIME_RECOVERY_UNSUPPORTED")
	}
	if intent.Source != nil {
		if _, ok := adapter.(providers.RuntimeSourceAdapter); !ok {
			return intent, errors.New("RUNTIME_RECOVERY_SOURCE_UNSUPPORTED")
		}
	}
	if intent.Before.Validate(intent.OldDevice) != nil {
		return intent, errors.New("RUNTIME_RECOVERY_BASELINE_INVALID")
	}
	if _, err := a.runtimeOwner(bound, intent, intent.Stage == "preparing"); err != nil {
		return intent, err
	}
	switch intent.Stage {
	case "shutdown_dispatching", "boot_dispatching":
		snapshot, err := inspectRecoveryRuntime(bound, adapter, intent.OldDevice, intent)
		if err != nil {
			return a.runtimeNeedsAttention(bound, &intent, err)
		}
		if snapshot.State == "Shutdown" && snapshot.OldInstanceAbsent && snapshot.RunnerAbsent && intent.Stage == "shutdown_dispatching" {
			err = a.saveRuntimeRecovery(bound, &intent, "shutdown_confirmed", "ready", "")
			return intent, err
		}
		if snapshot.State == "Booted" && snapshot.OldInstanceAbsent && snapshot.RunnerAbsent && snapshot.Instance != intent.Before && snapshot.Instance.Validate(intent.OldDevice) == nil {
			intent.After = snapshot.Instance
			err = a.saveRuntimeRecovery(bound, &intent, "boot_confirmed", "ready", "")
			return intent, err
		}
		return a.runtimeNeedsAttention(bound, &intent, errors.New("RUNTIME_RECOVERY_RESET_STILL_UNCONFIRMED"))
	case "closing_producers":
		if err := a.closeRuntimeSource(bound, &intent, false); err != nil {
			return a.runtimeNeedsAttention(bound, &intent, err)
		}
		err := a.saveRuntimeRecovery(bound, &intent, "producers_closed", "ready", "")
		return intent, err
	case "boundary_observed":
		if err := a.completeRuntimeBoundary(bound, &intent); err != nil {
			return a.runtimeNeedsAttention(bound, &intent, err)
		}
		return intent, nil
	case "preparing":
		return a.finishRuntimeRecovery(bound, &intent, adapter)
	case "planned", "producers_closed", "shutdown_confirmed", "boot_confirmed", "boundary_confirmed":
	default:
		return intent, errors.New("RUNTIME_RECOVERY_STAGE_INVALID")
	}
	if intent.Stage == "planned" {
		material, err := adapter.FreezeRuntimeRecoveryMaterial(bound, intent.OldDevice, "runtime_recovery_"+strings.TrimPrefix(intent.RoundID, "runtime_round_"), intent.Material)
		if err != nil {
			return a.runtimeNeedsAttention(bound, &intent, err)
		}
		intent.Material = material
		snapshot, err := inspectRecoveryRuntime(bound, adapter, intent.OldDevice, intent)
		stopped := err == nil && intent.Source != nil && snapshot.ProvesStopped(*intent.Source)
		if err != nil || !stopped && (snapshot.State != "Booted" || snapshot.Instance != intent.Before) || intent.StoppedSource != nil && !stopped {
			return a.runtimeNeedsAttention(bound, &intent, errors.New("RUNTIME_RECOVERY_BASELINE_CHANGED"))
		}
		if stopped {
			intent.StoppedSource = &snapshot
		}
		if _, err = a.runtimeOwner(bound, intent, false); err != nil {
			return intent, err
		}
		if err = a.saveRuntimeRecovery(bound, &intent, "closing_producers", "running", ""); err != nil {
			return intent, err
		}
		if err = a.closeLiveCalls(bound, intent.DeviceID); err != nil {
			return a.runtimeNeedsAttention(bound, &intent, err)
		}
		if err = a.closeRuntimeSource(bound, &intent, false); err != nil {
			return a.runtimeNeedsAttention(bound, &intent, err)
		}
		if err = a.saveRuntimeRecovery(bound, &intent, "producers_closed", "running", ""); err != nil {
			return intent, err
		}
	}
	if intent.Stage == "producers_closed" {
		if _, err := a.runtimeOwner(bound, intent, false); err != nil {
			return intent, err
		}
		if err := adapter.VerifyRuntimeRecoveryMaterial(bound, intent.OldDevice, intent.Material); err != nil {
			return a.runtimeNeedsAttention(bound, &intent, err)
		}
		if !runtimeStoppedSource(intent) {
			if err := a.saveRuntimeRecovery(bound, &intent, "shutdown_dispatching", "running", ""); err != nil {
				return intent, err
			}
			shutdown := func() error { return adapter.ShutdownRecoveryRuntime(bound, intent.OldDevice, intent.Before) }
			if intent.Source != nil {
				shutdown = func() error {
					return adapter.(providers.RuntimeSourceAdapter).ShutdownRuntimeSource(bound, intent.OldDevice, runtimeDispatchSource(intent))
				}
			}
			if err := shutdown(); err != nil {
				return a.runtimeNeedsAttention(bound, &intent, err)
			}
		}
		snapshot, err := inspectRecoveryRuntime(bound, adapter, intent.OldDevice, intent)
		if err != nil || snapshot.State != "Shutdown" || !snapshot.OldInstanceAbsent || !snapshot.RunnerAbsent {
			return a.runtimeNeedsAttention(bound, &intent, errors.New("RUNTIME_RECOVERY_SHUTDOWN_UNCONFIRMED"))
		}
		if err = a.saveRuntimeRecovery(bound, &intent, "shutdown_confirmed", "running", ""); err != nil {
			return intent, err
		}
	}
	if intent.Stage == "shutdown_confirmed" {
		if _, err := a.runtimeOwner(bound, intent, false); err != nil {
			return intent, err
		}
		if err := adapter.VerifyRuntimeRecoveryMaterial(bound, intent.OldDevice, intent.Material); err != nil {
			return a.runtimeNeedsAttention(bound, &intent, err)
		}
		if intent.Source != nil {
			snapshot, err := inspectRecoveryRuntime(bound, adapter, intent.OldDevice, intent)
			if err != nil || snapshot.State != "Shutdown" || !snapshot.OldInstanceAbsent || !snapshot.RunnerAbsent {
				return a.runtimeNeedsAttention(bound, &intent, errors.New("RUNTIME_RECOVERY_SHUTDOWN_UNCONFIRMED"))
			}
		}
		if err := a.saveRuntimeRecovery(bound, &intent, "boot_dispatching", "running", ""); err != nil {
			return intent, err
		}
		boot := func() error { return adapter.BootRecoveryRuntime(bound, intent.OldDevice, intent.Before) }
		if intent.Source != nil {
			boot = func() error {
				return adapter.(providers.RuntimeSourceAdapter).BootRuntimeSource(bound, intent.OldDevice, runtimeDispatchSource(intent))
			}
		}
		if err := boot(); err != nil {
			return a.runtimeNeedsAttention(bound, &intent, err)
		}
		snapshot, err := inspectRecoveryRuntime(bound, adapter, intent.OldDevice, intent)
		if err != nil || snapshot.State != "Booted" || !snapshot.OldInstanceAbsent || !snapshot.RunnerAbsent || snapshot.Instance == intent.Before || snapshot.Instance.Validate(intent.OldDevice) != nil {
			return a.runtimeNeedsAttention(bound, &intent, errors.New("RUNTIME_RECOVERY_NEW_INSTANCE_UNCONFIRMED"))
		}
		intent.After = snapshot.Instance
		if err = a.saveRuntimeRecovery(bound, &intent, "boot_confirmed", "running", ""); err != nil {
			return intent, err
		}
	}
	if intent.Stage == "boot_confirmed" {
		if err := a.confirmRuntimeBoundary(bound, &intent, adapter); err != nil {
			return a.runtimeNeedsAttention(bound, &intent, err)
		}
	}
	if intent.Stage == "boundary_confirmed" {
		if _, err := a.runtimeOwner(bound, intent, false); err != nil {
			return intent, err
		}
		snapshot, err := inspectRecoveryRuntime(bound, adapter, intent.OldDevice, intent)
		if err != nil || snapshot.Instance != intent.After || !snapshot.OldInstanceAbsent || !snapshot.RunnerAbsent {
			return a.runtimeNeedsAttention(bound, &intent, errors.New("RUNTIME_RECOVERY_NEW_INSTANCE_CHANGED"))
		}
		if err = adapter.VerifyRuntimeRecoveryMaterial(bound, intent.OldDevice, intent.Material); err != nil {
			return a.runtimeNeedsAttention(bound, &intent, err)
		}
		if err = a.saveRuntimeRecovery(bound, &intent, "preparing", "running", ""); err != nil {
			return intent, err
		}
		record, err := a.runPreparation(bound, intent.DeviceID, providers.Preparation{Artifact: intent.Material.FrozenArtifact, TestArtifact: intent.Material.FrozenTestArtifact, TeamID: intent.Material.TeamID, WorkspaceID: workspace}, "boot", map[string]any{"oldProducerClosure": "preparation-resources-closed:" + intent.SourcePreparation.PreparationID, "runtimeRecoveryIntentId": intent.IntentID, "runtimeRecoveryRoundId": intent.RoundID, "runtimeRecoveryBoundaryProofId": intent.BoundaryProofID}, true, nil)
		if record.PreparationID != "" {
			intent.NewPreparationID = record.PreparationID
		}
		if err != nil {
			return a.runtimeNeedsAttention(bound, &intent, err)
		}
	}
	return a.finishRuntimeRecovery(bound, &intent, adapter)
}

func (a *Authority) finishRuntimeRecovery(ctx context.Context, intent *RuntimeRecoveryIntent, adapter providers.RuntimeRecoveryAdapter) (RuntimeRecoveryIntent, error) {
	current, err := a.runtimeOwner(ctx, *intent, true)
	if err != nil {
		return *intent, err
	}
	var record contracts.PreparationRecord
	revision, err := a.Store.GetScoped(ctx, "preparation", current.PreparationID, intent.WorkspaceID, &record)
	if err != nil || current.PreparationID == intent.OldDevice.PreparationID || intent.NewPreparationID != "" && intent.NewPreparationID != current.PreparationID || record.Kind != "boot" || record.State != "completed" || !record.KeepFenced || record.Parameters["oldProducerClosure"] != "preparation-resources-closed:"+intent.SourcePreparation.PreparationID || record.Parameters["runtimeRecoveryRoundId"] != intent.RoundID || record.Parameters["runtimeRecoveryBoundaryProofId"] != intent.BoundaryProofID || record.Parameters["runtimeRecoveryIntentId"] != intent.IntentID || !sameControlIdentity(current, record.CandidateDevice) || current.ProviderInstance == "" || current.ProviderInstance == intent.OldDevice.ProviderInstance || current.ControllerBinding == "" || current.ControllerBinding == intent.OldDevice.ControllerBinding || current.JournalInstanceID == "" {
		return a.runtimeNeedsAttention(ctx, intent, errors.New("RUNTIME_RECOVERY_NEW_BINDING_INCOMPLETE"))
	}
	intent.NewPreparationID = record.PreparationID
	if !runtimePreparationMaterialMatches(record, intent.Material) {
		return a.runtimeNeedsAttention(ctx, intent, errors.New("RUNTIME_RECOVERY_PREPARATION_SOURCE_CHANGED"))
	}
	if intent.Source != nil {
		source, err := providers.PreparationRuntimeSource(record, true)
		if err != nil || source.Runtime != intent.After || source.Disk != intent.Source.Disk {
			return a.runtimeNeedsAttention(ctx, intent, errors.New("RUNTIME_RECOVERY_NEW_SOURCE_INCOMPLETE"))
		}
	}
	snapshot, err := inspectRecoveryRuntime(ctx, adapter, current, *intent)
	if err != nil || snapshot.State != "Booted" || snapshot.Instance != intent.After || !snapshot.OldInstanceAbsent {
		return a.runtimeNeedsAttention(ctx, intent, errors.New("RUNTIME_RECOVERY_NEW_INSTANCE_CHANGED"))
	}
	// The newly installed runner is expected here; its preparation and fresh
	// control identity are checked above. It must not be mistaken for the old one.
	lock := a.lane(intent.DeviceID)
	lock.Lock()
	defer lock.Unlock()
	current, err = a.runtimeOwner(ctx, *intent, true)
	if err != nil {
		return *intent, err
	}
	var actual contracts.Device
	deviceRevision, err := a.Store.Get(ctx, "device", intent.DeviceID, &actual)
	if err != nil {
		return *intent, err
	}
	if !sameControlIdentity(current, actual) || !sameControlIdentity(current, record.CandidateDevice) {
		return *intent, errors.New("RUNTIME_RECOVERY_OWNER_CHANGED")
	}
	if intent.Subject == "preparation" {
		return a.finishPreparationRuntimeRecovery(ctx, intent, current, record, revision, deviceRevision)
	}
	if err = a.validateRuntimeBoundaries(ctx, *intent); err != nil {
		return a.runtimeNeedsAttention(ctx, intent, err)
	}
	var hold contracts.Hold
	holdRevision, err := a.Store.GetScoped(ctx, "hold", intent.OldHold.HoldID, intent.WorkspaceID, &hold)
	if err != nil {
		return *intent, err
	}
	clear, err := a.ClosuresClearDevice(ctx, hold.OwnerID, intent.DeviceID)
	if err != nil || !clear {
		return a.runtimeNeedsAttention(ctx, intent, errors.New("RUNTIME_RECOVERY_CRITICAL_RESOURCE_UNRESOLVED"))
	}
	var stored RuntimeRecoveryIntent
	intentRevision, err := a.Store.GetScoped(ctx, "runtime_recovery_intent", intent.IntentID, intent.WorkspaceID, &stored)
	if err != nil {
		return *intent, err
	}
	if stored.Stage != "preparing" || stored.RoundID != intent.RoundID {
		return *intent, errors.New("RUNTIME_RECOVERY_STATE_CHANGED")
	}
	var owner runtimeRecoveryOwner
	ownerRevision, err := a.Store.GetScoped(ctx, "runtime_recovery_owner", intent.DeviceID, intent.WorkspaceID, &owner)
	if err != nil || owner.IntentID != intent.IntentID {
		return *intent, errors.New("RUNTIME_RECOVERY_OWNER_CHANGED")
	}
	proof := RuntimeRecoveryProof{Subject: intent.Subject, RoundID: intent.RoundID, BoundaryProofIDs: append([]string{}, intent.BoundaryProofIDs...), ProofID: store.ID("runtime_reset_proof"), IntentID: intent.IntentID, WorkspaceID: intent.WorkspaceID, DeviceID: intent.DeviceID, OldHold: intent.OldHold, OldDevice: intent.OldDevice, NewDevice: current, Inputs: intent.Inputs, Before: intent.Before, After: intent.After, OldProducerClosure: intent.OldProducerClosure, At: store.Now()}
	docs := []store.Doc{{Kind: "runtime_recovery_proof", ID: proof.ProofID, Workspace: intent.WorkspaceID, Value: proof, CreateOnly: true}, {Kind: "preparation", ID: record.PreparationID, Workspace: intent.WorkspaceID, Expected: &revision, ReadOnly: true}, {Kind: "runtime_recovery_owner", ID: intent.DeviceID, Workspace: intent.WorkspaceID, Expected: &ownerRevision, Delete: true}}
	for _, ref := range intent.Inputs {
		var input contracts.NativeInput
		inputRevision, e := a.Store.GetScoped(ctx, "input", ref.InputID, intent.WorkspaceID, &input)
		if e != nil || runtimeInput(input) != ref || !pending(input) {
			return *intent, errors.New("RUNTIME_RECOVERY_INPUT_SET_CHANGED")
		}
		input.ReleaseProofRef = proof.ProofID
		docs = append(docs, store.Doc{Kind: "input", ID: input.InputID, Workspace: intent.WorkspaceID, Value: input, Expected: &inputRevision})
	}
	next := current
	next.Fenced = false
	next.HoldID = ""
	next.ActiveInputID = ""
	hold.State = "released"
	hold.ReleaseProof = proof.ProofID
	completed := *intent
	completed.Stage = "completed"
	completed.Status = "completed"
	completed.ErrorCode = ""
	completed.ProofID = proof.ProofID
	completed.UpdatedAt = store.Now()
	docs = append(docs, store.Doc{Kind: "runtime_recovery_intent", ID: intent.IntentID, Workspace: intent.WorkspaceID, Value: completed, Expected: &intentRevision}, store.Doc{Kind: "device", ID: next.DeviceID, Value: next, Expected: &deviceRevision}, store.Doc{Kind: "hold", ID: hold.HoldID, Workspace: intent.WorkspaceID, Value: hold, Expected: &holdRevision}, store.Doc{Kind: "closure", ID: hold.HoldID, Workspace: intent.WorkspaceID, Value: contracts.ResourceClosure{ResourceID: hold.HoldID, Kind: "device_hold", OwnerScope: hold.OwnerKind, OwnerID: hold.OwnerID, DeviceID: next.DeviceID, Critical: true, RequiredForVerdict: true, Status: "closed", ProofRef: proof.ProofID}})
	if err = a.Store.Batch(ctx, docs, "input.runtime_recovered", next.DeviceID, map[string]any{"intentId": intent.IntentID, "proofId": proof.ProofID, "originalEffectsRemainUnknown": true}); err != nil {
		return *intent, err
	}
	*intent = completed
	return completed, nil
}
func (a *Authority) runtimeReleaseResolved(ctx context.Context, input contracts.NativeInput) bool {
	var proof RuntimeRecoveryProof
	if _, err := a.Store.Get(ctx, "runtime_recovery_proof", input.ReleaseProofRef, &proof); err != nil {
		return false
	}
	if proof.Subject != "native_inputs" || proof.RoundID == "" || proof.ProofID != input.ReleaseProofRef || proof.WorkspaceID == "" || proof.DeviceID != input.DeviceID || proof.OldHold.OwnerID != input.OwnerID || proof.OldHold.DeviceID != input.DeviceID || proof.OldHold.WorkspaceID != proof.WorkspaceID || proof.OldHold.HoldID != proof.OldDevice.HoldID || proof.OldDevice.DeviceID != input.DeviceID || proof.NewDevice.DeviceID != input.DeviceID || proof.Before.Validate(proof.OldDevice) != nil || proof.After.Validate(proof.NewDevice) != nil || proof.Before == proof.After || proof.Before.PlatformIdentity != proof.After.PlatformIdentity || proof.NewDevice.ProviderInstance == "" || proof.NewDevice.ControllerBinding == "" || proof.NewDevice.JournalInstanceID == "" || proof.NewDevice.PreparationID == proof.OldDevice.PreparationID || proof.OldProducerClosure != "preparation-resources-closed:"+proof.OldDevice.PreparationID || proof.NewDevice.ProviderInstance == proof.OldDevice.ProviderInstance || proof.NewDevice.ControllerBinding == proof.OldDevice.ControllerBinding {
		return false
	}
	var intent RuntimeRecoveryIntent
	if _, err := a.Store.GetScoped(ctx, "runtime_recovery_intent", proof.IntentID, proof.WorkspaceID, &intent); err != nil || intent.Subject != "native_inputs" || intent.RoundID != proof.RoundID || !reflect.DeepEqual(intent.BoundaryProofIDs, proof.BoundaryProofIDs) || a.validateRuntimeBoundaries(ctx, intent) != nil || intent.Stage != "completed" || intent.ProofID != proof.ProofID || intent.DeviceID != input.DeviceID || !reflect.DeepEqual(intent.Inputs, proof.Inputs) || intent.Before != proof.Before || intent.After != proof.After || !reflect.DeepEqual(intent.OldHold, proof.OldHold) || !reflect.DeepEqual(intent.OldDevice, proof.OldDevice) || intent.OldProducerClosure != proof.OldProducerClosure || intent.NewPreparationID != proof.NewDevice.PreparationID {
		return false
	}
	var preparation contracts.PreparationRecord
	if _, err := a.Store.GetScoped(ctx, "preparation", proof.NewDevice.PreparationID, proof.WorkspaceID, &preparation); err != nil || preparation.DeviceID != proof.DeviceID || preparation.Kind != "boot" || !preparation.KeepFenced || preparation.Parameters["runtimeRecoveryIntentId"] != proof.IntentID || preparation.Parameters["oldProducerClosure"] != "preparation-resources-closed:"+intent.SourcePreparation.PreparationID || preparation.Parameters["runtimeRecoveryRoundId"] != intent.RoundID || preparation.Parameters["runtimeRecoveryBoundaryProofId"] != intent.BoundaryProofID || !sameControlIdentity(preparation.CandidateDevice, proof.NewDevice) || !runtimePreparationMaterialMatches(preparation, intent.Material) {
		return false
	}
	var recorded contracts.NativeInput
	if _, err := a.Store.GetScoped(ctx, "input", input.InputID, proof.WorkspaceID, &recorded); err != nil || runtimeInput(recorded) != runtimeInput(input) || recorded.ReleaseProofRef != input.ReleaseProofRef {
		return false
	}
	ref := runtimeInput(input)
	for _, expected := range proof.Inputs {
		if expected == ref {
			return true
		}
	}
	return false
}

// runtimeHistoricalInputClosed admits no new effects. A complete native journal
// may retain an old in-flight row forever; only a measured runtime boundary can
// retire that row's producer, while its original outcome remains unknown.
func (a *Authority) runtimeHistoricalInputClosed(ctx context.Context, r contracts.PreparationRecord, next contracts.Device, receipt contracts.Receipt) bool {
	if _, supported := a.providers[next.Platform].(providers.RuntimeRecoveryAdapter); !supported || next.Kind != "simulator" || receipt.Outcome != "in_flight" || receipt.Source != "device_journal" || receipt.ProviderInstance == next.ProviderInstance {
		return false
	}
	var input contracts.NativeInput
	if _, err := a.Store.Get(ctx, "input", receipt.InputID, &input); err != nil || input.DeviceID != r.DeviceID || !pending(input) || !matches(input, receipt) {
		return false
	}
	// Subsequent ordinary preparations can encounter the same durable row. They
	// require this input's exact completed runtime proof, not just a foreign PID.
	if input.ReleaseProofRef != "" {
		return a.runtimeReleaseResolved(ctx, input)
	}
	id, _ := r.Parameters["runtimeRecoveryIntentId"].(string)
	if r.Kind != "boot" || !r.KeepFenced || id == "" {
		return false
	}
	var intent RuntimeRecoveryIntent
	if _, err := a.Store.GetScoped(ctx, "runtime_recovery_intent", id, r.WorkspaceID, &intent); err != nil || intent.Subject != "native_inputs" || intent.Stage != "preparing" || intent.IntentID != id || intent.DeviceID != r.DeviceID || intent.OldHold.DeviceID != r.DeviceID || input.OwnerID != intent.OldHold.OwnerID || input.Epoch != intent.OldHold.Epoch || input.ProviderInstance != intent.OldDevice.ProviderInstance || input.JournalInstanceID != intent.OldDevice.JournalInstanceID || intent.OldProducerClosure != "preparation-resources-closed:"+intent.OldDevice.PreparationID || r.Parameters["oldProducerClosure"] != "preparation-resources-closed:"+intent.SourcePreparation.PreparationID || r.Parameters["runtimeRecoveryRoundId"] != intent.RoundID || r.Parameters["runtimeRecoveryBoundaryProofId"] != intent.BoundaryProofID || next.ProviderInstance == "" || next.ProviderInstance == intent.OldDevice.ProviderInstance || next.ControllerBinding == "" || next.ControllerBinding == intent.OldDevice.ControllerBinding || next.PlatformIdentityRef != intent.OldDevice.PlatformIdentityRef || next.DebugTarget != intent.OldDevice.DebugTarget {
		return false
	}
	current, err := a.runtimeOwner(ctx, intent, true)
	if err != nil || !preparationOwns(r, current) {
		return false
	}
	// Only the preparation ID may differ before publishing the replacement.
	original := current
	original.PreparationID = intent.OldDevice.PreparationID
	if !runtimeOldOwner(intent.OldDevice, original) {
		return false
	}
	ref := runtimeInput(input)
	covered := false
	for _, expected := range intent.Inputs {
		if expected == ref {
			covered = true
			break
		}
	}
	if !covered {
		return false
	}
	var closed contracts.PreparationRecord
	if _, err = a.Store.GetScoped(ctx, "preparation", intent.OldDevice.PreparationID, intent.WorkspaceID, &closed); err != nil || closed.PreparationID != intent.OldDevice.PreparationID || closed.DeviceID != intent.DeviceID || closed.State != "resources_closed" {
		return false
	}
	for _, resource := range closed.Resources {
		if resource.Critical && resource.Status != "closed" {
			return false
		}
	}
	a.mu.Lock()
	live := len(a.live[intent.DeviceID])
	a.mu.Unlock()
	if live != 0 {
		return false
	}
	if !runtimePreparationMaterialMatches(r, intent.Material) {
		return false
	}
	if a.validateRuntimeBoundaries(ctx, intent) != nil {
		return false
	}
	adapter, ok := a.providers[next.Platform].(providers.RuntimeRecoveryAdapter)
	if !ok || adapter.VerifyRuntimeRecoveryMaterial(ctx, next, intent.Material) != nil {
		return false
	}
	snapshot, err := adapter.InspectRuntimeRecovery(ctx, next, &intent.Before)
	return err == nil && snapshot.State == "Booted" && snapshot.OldInstanceAbsent && snapshot.Instance == intent.After && snapshot.Instance != intent.Before && snapshot.Instance.Validate(next) == nil
}
