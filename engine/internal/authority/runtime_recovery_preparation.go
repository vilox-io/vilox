package authority

import (
	"context"
	"crypto/sha256"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"encoding/hex"
	"encoding/json"
	"errors"
	"reflect"
)

// A boundary retires a measured source; it never asserts the result of an
// installation. It is immutable and precedes the final new-binding proof.
type RuntimeRecoveryBoundary struct {
	ProofID          string                              `json:"proofId"`
	IntentID         string                              `json:"intentId"`
	RoundID          string                              `json:"roundId"`
	WorkspaceID      string                              `json:"workspaceId"`
	DeviceID         string                              `json:"deviceId"`
	Subject          string                              `json:"subject"`
	SourceDevice     contracts.Device                    `json:"sourceDevice"`
	PreparationID    string                              `json:"preparationId"`
	PreparationHash  string                              `json:"preparationHash"`
	HostClosuresHash string                              `json:"hostClosuresHash"`
	Before           providers.SimulatorRuntime          `json:"before"`
	After            providers.SimulatorRuntime          `json:"after"`
	Publication      providers.RuntimePublicationBarrier `json:"publication"`
	At               string                              `json:"at"`
}

type runtimePreparationRetirement struct {
	intent   RuntimeRecoveryIntent
	boundary bool
}

func runtimeDigest(value any) string {
	raw, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// Closure metadata is the only permitted evolution of the frozen source.
// In particular, unknown steps, bindings and original error codes stay exact.
func runtimePreparationSnapshot(r contracts.PreparationRecord) string {
	copy, err := lifecycle.Copy(r)
	if err != nil {
		return ""
	}
	copy.State = ""
	copy.UpdatedAt = ""
	for i := range copy.Resources {
		copy.Resources[i].Status = ""
		copy.Resources[i].ProofRef = ""
		copy.Resources[i].Reason = ""
	}
	return runtimeDigest(copy)
}
func runtimeInstallResource(resource contracts.ResourceClosure) bool {
	return resource.Kind == "harmony_main_installation" || resource.Kind == "harmony_test_installation"
}
func runtimeHostClosures(r contracts.PreparationRecord, intent RuntimeRecoveryIntent) (string, error) {
	rows := []contracts.ResourceClosure{}
	for _, resource := range r.Resources {
		if runtimeInstallResource(resource) && runtimeResourceUnknown(r, resource.ResourceID) {
			continue
		}
		if runtimeStoppedSource(intent) && resource.Kind == "harmony_uitest_material" {
			// Persistent guest material is deleted only after the new VM boundary.
			continue
		}
		if resource.Status != "closed" || resource.ProofRef == "" {
			return "", errors.New("RUNTIME_RECOVERY_OLD_PRODUCERS_UNCONFIRMED")
		}
		rows = append(rows, resource)
	}
	return runtimeDigest(rows), nil
}
func runtimeUnknownPreparation(r contracts.PreparationRecord) bool {
	for _, step := range r.Steps {
		if step.State == "unknown" || step.State == "dispatching" {
			return true
		}
	}
	return false
}
func (a *Authority) runtimeNoInputOwner(ctx context.Context, d contracts.Device) error {
	if d.HoldID != "" || d.ActiveInputID != "" {
		return errors.New("RUNTIME_RECOVERY_PREPARATION_DEVICE_BUSY")
	}
	rows, err := a.Store.List(ctx, "hold", "")
	if err != nil {
		return err
	}
	for _, raw := range rows {
		var h contracts.Hold
		if err = contracts.DecodeJSON(raw, &h); err != nil {
			return err
		}
		if h.DeviceID == d.DeviceID && h.State != "released" {
			return errors.New("RUNTIME_RECOVERY_PREPARATION_DEVICE_BUSY")
		}
	}
	rows, err = a.Store.List(ctx, "input", "")
	if err != nil {
		return err
	}
	for _, raw := range rows {
		var input contracts.NativeInput
		if err = contracts.DecodeJSON(raw, &input); err != nil {
			return err
		}
		if input.DeviceID == d.DeviceID && pending(input) && !a.releaseResolved(ctx, input) {
			return errors.New("RUNTIME_RECOVERY_PREPARATION_DEVICE_BUSY")
		}
	}
	a.mu.Lock()
	live := len(a.live[d.DeviceID])
	a.mu.Unlock()
	if live != 0 {
		return errors.New("RUNTIME_RECOVERY_PREPARATION_DEVICE_BUSY")
	}
	return nil
}

// Replanning never executes a reset. The previous round is archived unchanged,
// and a stale page cannot dispatch or cancel the new round.
func (a *Authority) runtimeReplacementAbsent(ctx context.Context, intent RuntimeRecoveryIntent) (bool, error) {
	if intent.NewPreparationID == "" {
		return true, nil
	}
	var record contracts.PreparationRecord
	_, err := a.Store.GetScoped(ctx, "preparation", intent.NewPreparationID, intent.WorkspaceID, &record)
	if errors.Is(err, store.ErrNotFound) {
		return true, nil
	}
	return false, err
}

func (a *Authority) replanRuntimeRecovery(ctx context.Context, old RuntimeRecoveryIntent, d contracts.Device, prep providers.Preparation, request RuntimeRecoveryRequest) (RuntimeRecoveryIntent, error) {
	if d.Platform == "harmony" && old.Source == nil {
		return old, errors.New("RUNTIME_RECOVERY_SOURCE_REQUIRED")
	}
	if request.RoundID == "" || request.RoundID != old.RoundID || old.Stage != "preparing" || old.Status != "needs_attention" || request.RetryPreparationID != d.PreparationID {
		return old, errors.New("RUNTIME_RECOVERY_ROUND_CHANGED")
	}
	a.mu.Lock()
	busy := a.preparations["runtime-recovery/"+d.DeviceID] != nil
	a.mu.Unlock()
	if busy {
		return old, errors.New("RUNTIME_RECOVERY_IN_PROGRESS")
	}
	if _, err := a.runtimeOwner(ctx, old, true); err != nil {
		return old, err
	}
	var replacement contracts.PreparationRecord
	if _, err := a.Store.GetScoped(ctx, "preparation", d.PreparationID, old.WorkspaceID, &replacement); err != nil {
		return old, err
	}
	if d.PreparationID == old.SourcePreparation.PreparationID {
		absent, err := a.runtimeReplacementAbsent(ctx, old)
		if err != nil {
			return old, err
		}
		if !absent || replacement.State != "resources_closed" || a.validateRuntimeBoundaries(ctx, old) != nil {
			return old, errors.New("RUNTIME_RECOVERY_REPLACEMENT_REQUIRED")
		}
	} else if replacement.Kind != "boot" || !replacement.KeepFenced || !preparationOwns(replacement, d) || replacement.State == "preparing" || replacement.State == "closing" || replacement.State == "completed" || replacement.State == "resources_closed" || !runtimeUnknownPreparation(replacement) || replacement.Parameters["runtimeRecoveryIntentId"] != old.IntentID || replacement.Parameters["runtimeRecoveryRoundId"] != old.RoundID || replacement.Parameters["runtimeRecoveryBoundaryProofId"] != old.BoundaryProofID {
		return old, errors.New("RUNTIME_RECOVERY_REPLACEMENT_REQUIRED")
	}
	if old.Subject == "preparation" && request.PreparationID != old.SourcePreparation.PreparationID {
		return old, errors.New("RUNTIME_RECOVERY_PREPARATION_CHANGED")
	}
	adapter, ok := a.providers[d.Platform].(providers.RuntimeRecoveryAdapter)
	if !ok {
		return old, errors.New("RUNTIME_RECOVERY_UNSUPPORTED")
	}
	if d.Platform == "harmony" {
		if _, ok := adapter.(providers.RuntimePublicationAdapter); !ok {
			return old, errors.New("PREPARATION_RUNTIME_RECOVERY_UNSUPPORTED")
		}
	}
	var snapshot providers.RuntimeSnapshot
	var source *providers.SimulatorRuntimeSource
	var sourceBoundary string
	var err error
	if d.PreparationID == old.SourcePreparation.PreparationID && old.Source != nil {
		// No new preparation was created. Its already-verified VM publication,
		// not a fabricated native binding, is the next round's durable source.
		reader, ok := adapter.(providers.RuntimeSourceAdapter)
		if !ok {
			return old, errors.New("RUNTIME_RECOVERY_SOURCE_UNSUPPORTED")
		}
		published := runtimeDispatchSource(old)
		published.Runtime = old.After
		published.ProviderInstance, published.JournalInstanceID, published.ControllerBinding, published.ConnectionGeneration = "", "", "", ""
		snapshot, err = reader.InspectRuntimeSource(ctx, d, published)
		if err != nil || !snapshot.RunnerAbsent || !(snapshot.State == "Booted" && snapshot.Instance == old.After || snapshot.ProvesStopped(published)) {
			return old, errors.New("RUNTIME_RECOVERY_BASELINE_UNCONFIRMED")
		}
		source, sourceBoundary = old.Source, old.BoundaryProofID
	} else {
		snapshot, source, err = recoveryPreparationBaseline(ctx, adapter, d, replacement, old.Subject)
		if err != nil {
			return old, err
		}
	}
	prep.WorkspaceID = old.WorkspaceID
	material, err := adapter.PlanRuntimeRecoveryMaterial(ctx, d, prep)
	if err != nil {
		return old, err
	}
	revision, err := a.Store.GetScoped(ctx, "runtime_recovery_intent", old.IntentID, old.WorkspaceID, &old)
	if err != nil {
		return old, err
	}
	if old.RoundID != request.RoundID || old.Stage != "preparing" || old.Status != "needs_attention" {
		return old, errors.New("RUNTIME_RECOVERY_ROUND_CHANGED")
	}
	next := old
	next.RoundID = store.ID("runtime_round")
	next.PreviousRounds = append(append([]string{}, old.PreviousRounds...), old.RoundID)
	next.SourceDevice = d
	next.SourcePreparation = replacement
	next.Before = snapshot.Instance
	next.Source = source
	next.SourceBoundaryID = sourceBoundary
	next.StoppedSource = nil
	if source != nil {
		if sourceBoundary == "" {
			next.Before = source.Runtime
		} else {
			next.Before = old.After
		}
		if snapshot.State == "Shutdown" {
			next.StoppedSource = &snapshot
		}
	}
	next.After = providers.SimulatorRuntime{}
	next.Material = material
	next.BoundaryProofID = ""
	next.NewPreparationID = ""
	next.Stage = "planned"
	next.Status = "ready"
	next.ErrorCode = ""
	next.UpdatedAt = store.Now()
	err = a.Store.Batch(ctx, []store.Doc{{Kind: "runtime_recovery_round", ID: old.RoundID, Workspace: old.WorkspaceID, Value: old, CreateOnly: true}, {Kind: "runtime_recovery_intent", ID: old.IntentID, Workspace: old.WorkspaceID, Value: next, Expected: &revision}}, "input.runtime_recovery_replanned", d.DeviceID, map[string]any{"intentId": old.IntentID, "previousRoundId": old.RoundID, "roundId": next.RoundID, "deviceReset": false})
	return next, err
}

// Cancellation is limited to plans with no dispatched reset/producer closure.
// The exact current round is required; cancellation never releases a device,
// hold or unknown input.
func (a *Authority) CancelRuntimeRecoveryPlan(ctx context.Context, workspace, id, round string) (RuntimeRecoveryIntent, error) {
	var intent RuntimeRecoveryIntent
	if _, err := a.Store.GetScoped(ctx, "runtime_recovery_intent", id, workspace, &intent); err != nil {
		return intent, err
	}
	lock := a.lane(intent.DeviceID)
	lock.Lock()
	defer lock.Unlock()
	revision, err := a.Store.GetScoped(ctx, "runtime_recovery_intent", id, workspace, &intent)
	if err != nil {
		return intent, err
	}
	if round == "" || (intent.Subject != "native_inputs" && intent.Subject != "preparation") || intent.Stage != "planned" || intent.RoundID != round || len(intent.PreviousRounds) != 0 || len(intent.BoundaryProofIDs) != 0 || intent.BoundaryProofID != "" || intent.NewPreparationID != "" || intent.ProofID != "" {
		return intent, errors.New("UNDISPATCHED_RUNTIME_RECOVERY_PLAN_REQUIRED")
	}
	a.mu.Lock()
	busy := a.preparations["runtime-recovery/"+intent.DeviceID] != nil
	a.mu.Unlock()
	if busy {
		return intent, errors.New("RUNTIME_RECOVERY_IN_PROGRESS")
	}
	var owner runtimeRecoveryOwner
	ownerRevision, err := a.Store.GetScoped(ctx, "runtime_recovery_owner", intent.DeviceID, workspace, &owner)
	if err != nil || owner.IntentID != id {
		return intent, errors.New("RUNTIME_RECOVERY_OWNER_CHANGED")
	}
	intent.Stage = "cancelled"
	intent.Status = "cancelled"
	intent.UpdatedAt = store.Now()
	err = a.Store.Batch(ctx, []store.Doc{{Kind: "runtime_recovery_intent", ID: id, Workspace: workspace, Value: intent, Expected: &revision}, {Kind: "runtime_recovery_owner", ID: intent.DeviceID, Workspace: workspace, Expected: &ownerRevision, Delete: true}}, "input.runtime_recovery_plan_cancelled", intent.DeviceID, map[string]any{"intentId": id, "roundId": round, "deviceReset": false, "unknownEffectsUnchanged": true})
	return intent, err
}

func (a *Authority) closeRuntimeSource(ctx context.Context, intent *RuntimeRecoveryIntent, boundary bool) error {
	if _, err := a.runtimeOwner(ctx, *intent, false); err != nil {
		return err
	}
	r, err := a.closePreparationMode(ctx, intent.WorkspaceID, intent.SourcePreparation.PreparationID, intent.OldHold.HoldID, map[string]bool{}, nil, &runtimePreparationRetirement{intent: *intent, boundary: boundary})
	if err != nil {
		return err
	}
	if runtimePreparationSnapshot(r) != runtimePreparationSnapshot(intent.SourcePreparation) {
		return errors.New("RUNTIME_RECOVERY_PREPARATION_CHANGED")
	}
	if _, err = runtimeHostClosures(r, *intent); err != nil {
		return err
	}
	if boundary && r.State != "resources_closed" {
		return errors.New("RUNTIME_RECOVERY_SOURCE_NOT_CLOSED")
	}
	if r.State == "resources_closed" && intent.SourcePreparation.PreparationID == intent.OldDevice.PreparationID {
		intent.OldProducerClosure = "preparation-resources-closed:" + r.PreparationID
	}
	return nil
}

func (a *Authority) confirmRuntimeBoundary(ctx context.Context, intent *RuntimeRecoveryIntent, adapter providers.RuntimeRecoveryAdapter) error {
	if _, err := a.runtimeOwner(ctx, *intent, false); err != nil {
		return err
	}
	before, err := inspectRecoveryRuntime(ctx, adapter, intent.SourceDevice, *intent)
	if err != nil || before.State != "Booted" || before.Instance != intent.After || !before.OldInstanceAbsent || !before.RunnerAbsent || intent.Before == intent.After {
		return errors.New("RUNTIME_RECOVERY_NEW_INSTANCE_CHANGED")
	}
	publication := providers.RuntimePublicationBarrier{Kind: "simulator_runtime"}
	if intent.SourceDevice.Platform == "harmony" {
		publisher, ok := adapter.(providers.RuntimePublicationAdapter)
		if !ok {
			return errors.New("RUNTIME_RECOVERY_PUBLICATION_UNSUPPORTED")
		}
		publication, err = publisher.VerifyRuntimePublication(ctx, intent.SourceDevice, intent.Before, intent.After)
		if err != nil {
			return err
		}
		if !publication.ValidHarmony(intent.SourceDevice, intent.After) {
			return errors.New("RUNTIME_RECOVERY_PUBLICATION_UNCONFIRMED")
		}
	}
	var source contracts.PreparationRecord
	if _, err = a.Store.GetScoped(ctx, "preparation", intent.SourcePreparation.PreparationID, intent.WorkspaceID, &source); err != nil {
		return err
	}
	hash, err := runtimeHostClosures(source, *intent)
	if err != nil {
		return err
	}
	if runtimePreparationSnapshot(source) != runtimePreparationSnapshot(intent.SourcePreparation) {
		return errors.New("RUNTIME_RECOVERY_PREPARATION_CHANGED")
	}
	proof := RuntimeRecoveryBoundary{ProofID: store.ID("runtime_boundary_proof"), IntentID: intent.IntentID, RoundID: intent.RoundID, WorkspaceID: intent.WorkspaceID, DeviceID: intent.DeviceID, Subject: intent.Subject, SourceDevice: intent.SourceDevice, PreparationID: source.PreparationID, PreparationHash: runtimePreparationSnapshot(source), HostClosuresHash: hash, Before: intent.Before, After: intent.After, Publication: publication, At: store.Now()}
	var current RuntimeRecoveryIntent
	revision, err := a.Store.GetScoped(ctx, "runtime_recovery_intent", intent.IntentID, intent.WorkspaceID, &current)
	if err != nil {
		return err
	}
	if current.RoundID != intent.RoundID || current.Stage != "boot_confirmed" || current.BoundaryProofID != "" {
		return errors.New("RUNTIME_RECOVERY_STATE_CHANGED")
	}
	next := *intent
	next.BoundaryProofID = proof.ProofID
	next.BoundaryProofIDs = append(append([]string{}, intent.BoundaryProofIDs...), proof.ProofID)
	next.Stage = "boundary_observed"
	next.UpdatedAt = store.Now()
	if err = a.Store.Batch(ctx, []store.Doc{{Kind: "runtime_recovery_boundary", ID: proof.ProofID, Workspace: intent.WorkspaceID, Value: proof, CreateOnly: true}, {Kind: "runtime_recovery_intent", ID: intent.IntentID, Workspace: intent.WorkspaceID, Value: next, Expected: &revision}}, "input.runtime_recovery_boundary_observed", intent.DeviceID, map[string]any{"intentId": intent.IntentID, "roundId": intent.RoundID, "boundaryProofId": proof.ProofID, "originalEffectsRemainUnknown": true}); err != nil {
		return err
	}
	*intent = next
	return a.completeRuntimeBoundary(ctx, intent)
}
func (a *Authority) runtimeBoundary(ctx context.Context, intent RuntimeRecoveryIntent) (RuntimeRecoveryBoundary, error) {
	var proof RuntimeRecoveryBoundary
	if !runtimeSourceMatches(intent) || intent.StoppedSource != nil && !runtimeStoppedSource(intent) {
		return proof, errors.New("RUNTIME_RECOVERY_SOURCE_CHANGED")
	}
	if err := a.runtimeSourceAnchor(ctx, intent); err != nil {
		return proof, err
	}
	if _, err := a.Store.GetScoped(ctx, "runtime_recovery_boundary", intent.BoundaryProofID, intent.WorkspaceID, &proof); err != nil {
		return proof, err
	}
	if intent.SourceDevice.DeviceID != intent.DeviceID || intent.SourceDevice.Platform != intent.OldDevice.Platform || intent.SourceDevice.PlatformIdentityRef != intent.OldDevice.PlatformIdentityRef || intent.SourceDevice.DebugTarget != intent.OldDevice.DebugTarget || proof.ProofID != intent.BoundaryProofID || proof.IntentID != intent.IntentID || proof.RoundID != intent.RoundID || proof.WorkspaceID != intent.WorkspaceID || proof.DeviceID != intent.DeviceID || proof.Subject != intent.Subject || !reflect.DeepEqual(proof.SourceDevice, intent.SourceDevice) || proof.PreparationID != intent.SourcePreparation.PreparationID || proof.PreparationHash != runtimePreparationSnapshot(intent.SourcePreparation) || proof.Before != intent.Before || proof.After != intent.After || proof.Before == proof.After || proof.Before.Validate(intent.SourceDevice) != nil || proof.After.Validate(intent.SourceDevice) != nil {
		return proof, errors.New("RUNTIME_RECOVERY_BOUNDARY_MISMATCH")
	}
	if intent.SourceDevice.Platform == "harmony" {
		if !proof.Publication.ValidHarmony(intent.SourceDevice, intent.After) {
			return proof, errors.New("RUNTIME_RECOVERY_PUBLICATION_UNCONFIRMED")
		}
	} else if proof.Publication.Kind != "simulator_runtime" {
		return proof, errors.New("RUNTIME_RECOVERY_PUBLICATION_UNCONFIRMED")
	}
	var source contracts.PreparationRecord
	if _, err := a.Store.GetScoped(ctx, "preparation", proof.PreparationID, intent.WorkspaceID, &source); err != nil {
		return proof, err
	}
	hash, err := runtimeHostClosures(source, intent)
	if err != nil || hash != proof.HostClosuresHash || runtimePreparationSnapshot(source) != proof.PreparationHash {
		return proof, errors.New("RUNTIME_RECOVERY_SOURCE_PROOF_CHANGED")
	}
	return proof, nil
}
func (a *Authority) completeRuntimeBoundary(ctx context.Context, intent *RuntimeRecoveryIntent) error {
	if _, err := a.runtimeBoundary(ctx, *intent); err != nil {
		return err
	}
	if err := a.closeRuntimeSource(ctx, intent, true); err != nil {
		return err
	}
	return a.saveRuntimeRecovery(ctx, intent, "boundary_confirmed", "ready", "")
}
func (a *Authority) validateRuntimeBoundaries(ctx context.Context, intent RuntimeRecoveryIntent) error {
	rounds := []RuntimeRecoveryIntent{}
	for _, id := range intent.PreviousRounds {
		var old RuntimeRecoveryIntent
		if _, err := a.Store.GetScoped(ctx, "runtime_recovery_round", id, intent.WorkspaceID, &old); err != nil {
			return err
		}
		if old.RoundID != id || old.IntentID != intent.IntentID || old.Subject != intent.Subject || old.WorkspaceID != intent.WorkspaceID || old.DeviceID != intent.DeviceID || !reflect.DeepEqual(old.OldDevice, intent.OldDevice) || !reflect.DeepEqual(old.OldHold, intent.OldHold) || !reflect.DeepEqual(old.Inputs, intent.Inputs) || old.Stage != "preparing" || old.Status != "needs_attention" {
			return errors.New("RUNTIME_RECOVERY_ROUND_CHANGED")
		}
		rounds = append(rounds, old)
	}
	rounds = append(rounds, intent)
	if len(rounds) != len(intent.BoundaryProofIDs) {
		return errors.New("RUNTIME_RECOVERY_BOUNDARY_CHAIN_INCOMPLETE")
	}
	seen := map[string]bool{}
	installations := map[string]map[string]bool{}
	for i, round := range rounds {
		if !reflect.DeepEqual(round.PreviousRounds, intent.PreviousRounds[:i]) || !reflect.DeepEqual(round.BoundaryProofIDs, intent.BoundaryProofIDs[:i+1]) {
			return errors.New("RUNTIME_RECOVERY_BOUNDARY_CHAIN_CHANGED")
		}
		if round.BoundaryProofID != intent.BoundaryProofIDs[i] || seen[round.RoundID] {
			return errors.New("RUNTIME_RECOVERY_BOUNDARY_CHAIN_CHANGED")
		}
		seen[round.RoundID] = true
		proof, err := a.runtimeBoundary(ctx, round)
		if err != nil {
			return err
		}
		var source contracts.PreparationRecord
		if _, err = a.Store.GetScoped(ctx, "preparation", proof.PreparationID, intent.WorkspaceID, &source); err != nil {
			return err
		}
		if source.State != "resources_closed" {
			return errors.New("RUNTIME_RECOVERY_SOURCE_NOT_CLOSED")
		}
		if installations[source.PreparationID] == nil {
			installations[source.PreparationID] = map[string]bool{}
		}
		installations[source.PreparationID][proof.ProofID] = true
		for _, resource := range source.Resources {
			if resource.Status != "closed" || resource.ProofRef == "" {
				return errors.New("RUNTIME_RECOVERY_SOURCE_NOT_CLOSED")
			}
			// A completed installation receipt remains valid. An unknown installation
			// can close only with this exact source-retirement boundary.
			if runtimeInstallResource(resource) && runtimeResourceUnknown(source, resource.ResourceID) && !installations[source.PreparationID][resource.ProofRef] {
				return errors.New("RUNTIME_RECOVERY_INSTALLATION_PROOF_CHANGED")
			}
		}
		if i > 0 {
			previous := rounds[i-1]
			if round.SourcePreparation.PreparationID == previous.SourcePreparation.PreparationID {
				absent, e := a.runtimeReplacementAbsent(ctx, previous)
				if e != nil {
					return e
				}
				if !absent || runtimePreparationSnapshot(round.SourcePreparation) != runtimePreparationSnapshot(previous.SourcePreparation) {
					return errors.New("RUNTIME_RECOVERY_REPLACEMENT_CHANGED")
				}
			} else if round.SourcePreparation.Kind != "boot" || !round.SourcePreparation.KeepFenced || round.SourcePreparation.Parameters["runtimeRecoveryIntentId"] != intent.IntentID || round.SourcePreparation.Parameters["runtimeRecoveryRoundId"] != previous.RoundID || round.SourcePreparation.Parameters["runtimeRecoveryBoundaryProofId"] != previous.BoundaryProofID {
				return errors.New("RUNTIME_RECOVERY_REPLACEMENT_CHANGED")
			}
		}
	}
	return nil
}
func runtimeResourceUnknown(r contracts.PreparationRecord, id string) bool {
	for _, step := range r.Steps {
		for _, resource := range step.ResourceIDs {
			if resource == id {
				return step.State == "unknown" || step.State == "dispatching"
			}
		}
	}
	return false
}

// The Authority resolves durable evidence before passing this narrow, internal
// authorization to the pure lifecycle claim. Untrusted request parameters alone
// cannot authorize a hold-free boot preparation.
func (a *Authority) runtimePreparationClaim(ctx context.Context, r contracts.PreparationRecord, d contracts.Device) (*lifecycle.BootRecoveryAuthorization, error) {
	id, _ := r.Parameters["runtimeRecoveryIntentId"].(string)
	if id == "" || d.HoldID != "" {
		return nil, nil
	}
	var intent RuntimeRecoveryIntent
	if _, err := a.Store.GetScoped(ctx, "runtime_recovery_intent", id, r.WorkspaceID, &intent); err != nil {
		return nil, err
	}
	if intent.Subject != "preparation" || intent.Stage != "preparing" || r.Parameters["runtimeRecoveryRoundId"] != intent.RoundID || r.Parameters["runtimeRecoveryBoundaryProofId"] != intent.BoundaryProofID || r.Parameters["oldProducerClosure"] != "preparation-resources-closed:"+intent.SourcePreparation.PreparationID || !runtimePreparationMaterialMatches(r, intent.Material) {
		return nil, errors.New("RUNTIME_RECOVERY_CLAIM_MISMATCH")
	}
	if _, err := a.runtimeOwner(ctx, intent, false); err != nil {
		return nil, err
	}
	if err := a.validateRuntimeBoundaries(ctx, intent); err != nil {
		return nil, err
	}
	return &lifecycle.BootRecoveryAuthorization{IntentID: id, RoundID: intent.RoundID, PreparationID: intent.SourcePreparation.PreparationID, BoundaryProofID: intent.BoundaryProofID}, nil
}
func (a *Authority) finishPreparationRuntimeRecovery(ctx context.Context, intent *RuntimeRecoveryIntent, current contracts.Device, record contracts.PreparationRecord, preparationRevision, deviceRevision int64) (RuntimeRecoveryIntent, error) {
	if err := a.validateRuntimeBoundaries(ctx, *intent); err != nil {
		return *intent, err
	}
	if err := a.runtimeNoInputOwner(ctx, current); err != nil {
		return *intent, err
	}
	var stored RuntimeRecoveryIntent
	revision, err := a.Store.GetScoped(ctx, "runtime_recovery_intent", intent.IntentID, intent.WorkspaceID, &stored)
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
	proof := RuntimeRecoveryProof{Subject: "preparation", RoundID: intent.RoundID, BoundaryProofIDs: append([]string{}, intent.BoundaryProofIDs...), ProofID: store.ID("runtime_reset_proof"), IntentID: intent.IntentID, WorkspaceID: intent.WorkspaceID, DeviceID: intent.DeviceID, OldDevice: intent.OldDevice, NewDevice: current, Inputs: []RuntimeRecoveryInput{}, Before: intent.Before, After: intent.After, OldProducerClosure: intent.OldProducerClosure, At: store.Now()}
	next := current
	next.Fenced = false
	completed := *intent
	completed.NewPreparationID = record.PreparationID
	completed.Stage = "completed"
	completed.Status = "completed"
	completed.ErrorCode = ""
	completed.ProofID = proof.ProofID
	completed.UpdatedAt = store.Now()
	err = a.Store.Batch(ctx, []store.Doc{{Kind: "runtime_recovery_proof", ID: proof.ProofID, Workspace: intent.WorkspaceID, Value: proof, CreateOnly: true}, {Kind: "preparation", ID: record.PreparationID, Workspace: intent.WorkspaceID, Expected: &preparationRevision, ReadOnly: true}, {Kind: "runtime_recovery_owner", ID: intent.DeviceID, Workspace: intent.WorkspaceID, Expected: &ownerRevision, Delete: true}, {Kind: "runtime_recovery_intent", ID: intent.IntentID, Workspace: intent.WorkspaceID, Value: completed, Expected: &revision}, {Kind: "device", ID: next.DeviceID, Value: next, Expected: &deviceRevision}}, "input.runtime_recovered", intent.DeviceID, map[string]any{"intentId": intent.IntentID, "roundId": intent.RoundID, "subject": "preparation", "proofId": proof.ProofID, "originalEffectsRemainUnknown": true})
	if err == nil {
		*intent = completed
	}
	return completed, err
}
