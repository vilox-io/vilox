// Package lifecycle defines setup transitions without persistence or platform I/O.
package lifecycle

import (
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"errors"
	"strings"
)

var ErrState = errors.New("PREPARATION_STATE_CHANGED")
var ErrReplay = errors.New("PREPARATION_EFFECT_MUST_NOT_REPLAY")

// Copy crosses the adapter/authority boundary with no shared mutable maps or slices.
func Copy(r contracts.PreparationRecord) (contracts.PreparationRecord, error) {
	b, e := json.Marshal(r)
	if e != nil {
		return r, e
	}
	var result contracts.PreparationRecord
	e = json.Unmarshal(b, &result)
	return result, e
}
func Validate(r contracts.PreparationRecord) error {
	if r.PreparationID == "" || r.DeviceID == "" || r.BaseDevice.DeviceID != r.DeviceID || r.State != "preparing" || r.StudioInstance == "" || len(r.Steps) == 0 {
		return errors.New("INVALID_PREPARATION_PLAN")
	}
	resources := map[string]bool{}
	steps := map[string]bool{}
	for _, v := range r.Resources {
		if !strings.HasPrefix(v.ResourceID, r.PreparationID+":") || v.Status != "pending" || resources[v.ResourceID] || v.OwnerID != r.PreparationID || v.DeviceID != r.DeviceID {
			return errors.New("INVALID_PREPARATION_RESOURCE_OWNER")
		}
		resources[v.ResourceID] = true
	}
	used := map[string]bool{}
	for _, v := range r.Steps {
		if v.StepID == "" || v.Kind == "" || steps[v.StepID] || v.State != "planned" {
			return errors.New("INVALID_PREPARATION_STEP")
		}
		steps[v.StepID] = true
		for _, id := range v.ResourceIDs {
			if !resources[id] || used[id] {
				return errors.New("INVALID_PREPARATION_RESOURCE_PLAN")
			}
			used[id] = true
		}
	}
	if len(used) != len(resources) {
		return errors.New("UNOWNED_PREPARATION_RESOURCE")
	}
	return nil
}
func Begin(r contracts.PreparationRecord, index int, at string) (contracts.PreparationRecord, error) {
	next, e := Copy(r)
	if e != nil {
		return r, e
	}
	if r.State != "preparing" || index < 0 || index >= len(r.Steps) {
		return r, ErrState
	}
	for i, s := range r.Steps {
		if i < index && s.State != "completed" {
			return r, ErrReplay
		}
	}
	if r.Steps[index].State != "planned" {
		return r, ErrReplay
	}
	next.Steps[index].State = "dispatching"
	next.Steps[index].StartedAt = at
	next.UpdatedAt = at
	return next, nil
}

// StepFailure distinguishes an unconfirmed effect from a platform's explicit
// terminal failure. A terminal proof must close every resource of that step.
type StepFailure struct{ Code, Proof string }

// Receipt records a result even after interruption. It cannot make the operation usable.
func Receipt(r contracts.PreparationRecord, index int, resources []contracts.ResourceClosure, candidate contracts.Device, binding map[string]any, failure *StepFailure, at string) (contracts.PreparationRecord, error) {
	next, e := Copy(r)
	if e != nil {
		return r, e
	}
	if index < 0 || index >= len(r.Steps) || r.Steps[index].State != "dispatching" {
		return r, ErrReplay
	}
	allowed := map[string]bool{}
	for _, id := range r.Steps[index].ResourceIDs {
		allowed[id] = true
	}
	if failure != nil && failure.Code == "" {
		return r, errors.New("PREPARATION_FAILURE_CODE_REQUIRED")
	}
	if failure != nil && failure.Proof != "" {
		closed := map[string]bool{}
		for _, resource := range resources {
			if resource.Status != "closed" || resource.ProofRef != failure.Proof || closed[resource.ResourceID] {
				return r, errors.New("PREPARATION_TERMINAL_CLOSURE_UNCONFIRMED")
			}
			closed[resource.ResourceID] = true
		}
		if len(closed) != len(allowed) {
			return r, errors.New("PREPARATION_TERMINAL_CLOSURE_UNCONFIRMED")
		}
	}
	for _, v := range resources {
		if !allowed[v.ResourceID] || v.OwnerID != r.PreparationID || v.DeviceID != r.DeviceID {
			return r, errors.New("PREPARATION_RECEIPT_OWNER_MISMATCH")
		}
		for i, old := range next.Resources {
			if old.ResourceID == v.ResourceID {
				if old.Kind != v.Kind {
					return r, errors.New("PREPARATION_RESOURCE_KIND_CHANGED")
				}
				next.Resources[i] = v
			}
		}
	}
	if candidate.DeviceID != "" {
		if candidate.DeviceID != r.DeviceID {
			return r, errors.New("PREPARATION_CANDIDATE_MISMATCH")
		}
		next.CandidateDevice = candidate
	}
	if next.BindingProof == nil {
		next.BindingProof = map[string]any{}
	}
	for k, v := range binding {
		next.BindingProof[k] = v
	}
	next.Steps[index].FinishedAt = at
	next.Steps[index].State = "completed"
	if failure != nil {
		next.Steps[index].ErrorCode = failure.Code
		next.Steps[index].State = "unknown"
		if failure.Proof != "" {
			next.Steps[index].State = "failed"
		}
		next.ErrorCode = failure.Code
		if next.State == "preparing" {
			next.State = "needs_attention"
		}
	}
	next.UpdatedAt = at
	return next, nil
}
func Interrupt(r contracts.PreparationRecord, at string) (contracts.PreparationRecord, error) {
	next, e := Copy(r)
	if e != nil {
		return r, e
	}
	if next.State == "preparing" {
		next.State = "interrupted"
		next.ErrorCode = "PREPARATION_INTERRUPTED"
		next.UpdatedAt = at
	}
	return next, nil
}
func Complete(r contracts.PreparationRecord, at string) (contracts.PreparationRecord, error) {
	next, e := Copy(r)
	if e != nil {
		return r, e
	}
	if next.State != "preparing" {
		return r, ErrState
	}
	for _, s := range next.Steps {
		if s.State != "completed" {
			return r, ErrReplay
		}
	}
	if next.CandidateDevice.DeviceID != next.DeviceID {
		return r, errors.New("PREPARATION_CANDIDATE_REQUIRED")
	}
	next.State = "completed"
	next.UpdatedAt = at
	return next, nil
}

// BootRecoveryAuthorization is resolved from the Authority's durable runtime
// boundary; caller-supplied preparation parameters cannot create it.
type BootRecoveryAuthorization struct {
	IntentID        string
	RoundID         string
	PreparationID   string
	BoundaryProofID string
}

// Claim defines the permitted predecessor for every setup mode. A second boot
// recovery cannot supersede a preparing/completed replacement that has not been closed.
func Claim(r contracts.PreparationRecord, d contracts.Device, prior *contracts.PreparationRecord, recovery *BootRecoveryAuthorization) (contracts.PreparationRecord, contracts.Device, error) {
	copied, copyErr := Copy(r)
	if copyErr != nil {
		return r, d, copyErr
	}
	r = copied
	if d.PreparationID != "" && (prior == nil || prior.PreparationID != d.PreparationID || prior.DeviceID != d.DeviceID) {
		return r, d, errors.New("PREPARATION_OWNER_RECORD_REQUIRED")
	}
	closed := prior != nil && prior.State == "resources_closed"
	switch r.Kind {
	case "native":
		if d.HoldID != "" || d.ActiveInputID != "" || d.Fenced && !closed || prior != nil && !closed {
			return r, d, errors.New("DEVICE_BINDING_MUST_CLOSE_OR_IS_BUSY")
		}
	case "wireless":
		if d.HoldID != "" || d.ActiveInputID != "" || d.Fenced || prior == nil || prior.State != "completed" {
			return r, d, errors.New("READY_PREPARATION_REQUIRED_FOR_WIRELESS")
		}
		r.Dependencies = []string{prior.PreparationID}
		if r.BindingProof == nil {
			return r, d, errors.New("EXISTING_BINDING_REQUIRED")
		}
		r.BindingProof["preparationId"] = r.PreparationID
	case "boot":
		if !closed || !d.Fenced || r.Parameters["oldProducerClosure"] != "preparation-resources-closed:"+prior.PreparationID {
			return r, d, errors.New("CLOSED_OWNED_BOOT_RECOVERY_REQUIRED")
		}
		if d.HoldID == "" && (d.ActiveInputID != "" || recovery == nil || recovery.IntentID == "" || recovery.RoundID == "" || recovery.BoundaryProofID == "" || recovery.PreparationID != prior.PreparationID || r.Parameters["runtimeRecoveryIntentId"] != recovery.IntentID || r.Parameters["runtimeRecoveryRoundId"] != recovery.RoundID || r.Parameters["runtimeRecoveryBoundaryProofId"] != recovery.BoundaryProofID) {
			return r, d, errors.New("CLOSED_OWNED_BOOT_RECOVERY_REQUIRED")
		}
	default:
		return r, d, errors.New("UNKNOWN_PREPARATION_KIND")
	}
	if r.KeepFenced != (r.Kind == "boot") {
		return r, d, errors.New("INVALID_PREPARATION_FENCE_POLICY")
	}
	d.Fenced = true
	d.PreparationID = r.PreparationID
	r.BaseDevice = d
	return r, d, nil
}
