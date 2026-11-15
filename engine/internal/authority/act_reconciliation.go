package authority

import (
	"context"
	"errors"
	"reflect"
	"time"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

type actReconciliationRecord struct {
	Proof          contracts.InputReconciliation  `json:"proof"`
	OriginalHash   string                         `json:"originalHash"`
	ConnectionHash string                         `json:"connectionHash"`
	Query          contracts.NativeActQueryResult `json:"query"`
}

var errActReconciliationSessionChanged = errors.New("INPUT_RECONCILIATION_SESSION_CHANGED")

type actQuerier interface {
	QueryAct(context.Context, contracts.Device, contracts.NativeActQuery) (contracts.NativeActQueryResult, error)
}

// ReconcileInput reads the original action ledger. A proof is separate from the
// interrupted input: neither a repeated author request nor this API replays it.
func (a *Authority) ReconcileInput(ctx context.Context, workspace, principalID, id string, waitMs int64) (contracts.InputReconciliation, error) {
	var input contracts.NativeInput
	var empty contracts.InputReconciliation
	if _, err := a.Store.GetInWorkspace(ctx, "input", id, workspace, &input); err != nil {
		return empty, err
	}
	if input.Operation != "act" || input.CertaintyMode != "native_rpc" || input.StudioState != "dispatching" || (input.Settlement != "interrupted" && input.Settlement != "running") {
		return empty, errors.New("INPUT_RECONCILIATION_NOT_REQUIRED")
	}
	originalHash, err := actOriginalHash(input)
	if err != nil {
		return empty, err
	}
	var holder contracts.Hold
	if _, err := a.Store.GetInWorkspace(ctx, "hold", input.HoldID, workspace, &holder); err != nil {
		return empty, err
	}
	if _, err := a.authorizeInputReconciliation(ctx, workspace, principalID, input, holder); err != nil {
		return empty, err
	}
	query := contracts.NativeActQuery{ActionID: input.InputID, SessionID: input.SessionID, WaitMs: waitMs}
	if contracts.Validate("NativeActQuery", query) != nil {
		return empty, errors.New("INPUT_RECONCILIATION_INVALID")
	}
	lock := a.lane(input.DeviceID)
	if err := lock.LockContext(ctx); err != nil {
		return empty, err
	}
	var record actReconciliationRecord
	revision, readErr := a.Store.GetInWorkspace(ctx, "input_reconciliation", id, workspace, &record)
	if readErr != nil && !errors.Is(readErr, store.ErrNotFound) {
		lock.Unlock()
		return empty, readErr
	}
	if readErr == nil && (record.OriginalHash == "" || record.OriginalHash != originalHash) {
		lock.Unlock()
		return empty, errors.New("INPUT_RECONCILIATION_ORIGINAL_UNVERIFIABLE")
	}
	expected, err := a.Device(ctx, input.DeviceID)
	if err != nil {
		lock.Unlock()
		return empty, err
	}
	resolved := readErr == nil && validActReconciliation(input, record)
	generation := expected.SessionID == input.SessionID && expected.HoldID == input.HoldID && expected.Epoch == input.Epoch && (readErr != nil || record.ConnectionHash == observationOrigin(expected, input.HoldID).ConnectionHash)
	if resolved && !generation {
		lock.Unlock()
		return record.Proof, nil
	}
	if !generation {
		lock.Unlock()
		return empty, errActReconciliationSessionChanged
	}
	if resolved && record.Proof.EvidenceFailure == "" {
		err = a.persistActReconciliationLocked(ctx, workspace, principalID, input, expected, record, revision)
		lock.Unlock()
		return record.Proof, err
	}
	if resolved {
		var closure contracts.ResourceClosure
		_, closureErr := a.Store.Get(ctx, "closure", sessionResourceID(input.DeviceID, input.SessionID), &closure)
		if holder.State != "active" || closureErr == nil {
			lock.Unlock()
			return record.Proof, nil
		}
		if !errors.Is(closureErr, store.ErrNotFound) {
			lock.Unlock()
			return record.Proof, closureErr
		}
	}
	lock.Unlock()
	provider, ok := a.providers[expected.Platform].(actQuerier)
	if !ok {
		if resolved {
			return record.Proof, nil
		}
		return empty, errors.New("NATIVE_ACT_QUERY_UNAVAILABLE")
	}
	result, err := provider.QueryAct(ctx, expected, query)
	if err != nil {
		if resolved {
			return record.Proof, nil
		}
		return empty, err
	}
	if contracts.Validate("NativeActQueryResult", result) != nil || result.ActionID != id {
		if resolved {
			return record.Proof, nil
		}
		return empty, errors.New("NATIVE_ACT_QUERY_IDENTITY_MISMATCH")
	}
	if resolved {
		// A retry can publish only the original terminal capture. A different
		// ledger answer cannot erase the effect already committed to SQLite.
		if result.Status != "finished" || !reflect.DeepEqual(actResultMetadata(result.Result), *record.Proof.Result) {
			return record.Proof, nil
		}
		return a.publishReconciledActEvidence(ctx, workspace, principalID, input, expected, record, revision, result.Result)
	}
	proof := contracts.InputReconciliation{InputID: id, ActionID: id, DeviceID: input.DeviceID, SessionID: input.SessionID, Status: result.Status, CheckedAt: store.Now()}
	if result.Status == "finished" {
		if contracts.Validate("NativeActResult", result.Result) != nil || result.Result.ActionID != id || result.Result.SessionID != input.SessionID {
			return empty, errors.New("NATIVE_ACT_QUERY_IDENTITY_MISMATCH")
		}
		proof.Status = "unknown"
		if result.Result.Effect != "unknown" {
			metadata := actResultMetadata(result.Result)
			proof.Status, proof.Result = "resolved", &metadata
			if actHasCapture(result.Result) {
				proof.EvidenceFailure = "ACT_EVIDENCE_FAILED"
			}
		}
	}
	wireResult := result.Result
	result.Result = actResultMetadata(result.Result)
	record = actReconciliationRecord{Proof: proof, OriginalHash: originalHash, ConnectionHash: observationOrigin(expected, input.HoldID).ConnectionHash, Query: result}
	if err := lock.LockContext(ctx); err != nil {
		return empty, err
	}
	err = a.persistActReconciliationLocked(ctx, workspace, principalID, input, expected, record, revision)
	lock.Unlock()
	if err != nil || proof.EvidenceFailure == "" {
		return proof, err
	}
	return a.publishReconciledActEvidence(ctx, workspace, principalID, input, expected, record, revision+1, wireResult)
}

// The effect proof has already committed. Keep its explicit capture failure
// until both formal Evidence and the separate reference update are durable.
func (a *Authority) publishReconciledActEvidence(ctx context.Context, workspace, principalID string, input contracts.NativeInput, device contracts.Device, record actReconciliationRecord, revision int64, wire contracts.NativeActResult) (contracts.InputReconciliation, error) {
	refs, release, err := a.retainActEvidence(ctx, workspace, input, device, wire)
	defer release()
	if err != nil {
		return record.Proof, nil
	}
	updated := record
	updated.Proof.EvidenceFailure, updated.Proof.EvidenceRefs = "", refs
	updated.Proof.CheckedAt = store.Now()
	lock := a.lane(input.DeviceID)
	if err := lock.LockContext(ctx); err != nil {
		return record.Proof, err
	}
	defer lock.Unlock()
	if err := a.persistActReconciliationLocked(ctx, workspace, principalID, input, device, updated, revision); err != nil {
		if errors.Is(err, errActReconciliationSessionChanged) {
			return record.Proof, nil
		}
		return record.Proof, err
	}
	return updated.Proof, nil
}

func validActReconciliation(input contracts.NativeInput, record actReconciliationRecord) bool {
	p := record.Proof
	hash, err := actOriginalHash(input)
	return err == nil && record.OriginalHash != "" && record.OriginalHash == hash && p.Status == "resolved" && p.InputID == input.InputID && p.ActionID == input.InputID && p.DeviceID == input.DeviceID && p.SessionID == input.SessionID && p.Result != nil && p.Result.ActionID == input.InputID && p.Result.SessionID == input.SessionID && (p.Result.Effect == "applied" || p.Result.Effect == "not_applied") && contracts.Validate("InputReconciliation", p) == nil
}

func (a *Authority) actReleaseResolved(ctx context.Context, input contracts.NativeInput) bool {
	if input.Operation != "act" {
		return false
	}
	var record actReconciliationRecord
	var holder contracts.Hold
	if _, err := a.Store.Get(ctx, "hold", input.HoldID, &holder); err != nil {
		return false
	}
	_, err := a.Store.GetInWorkspace(ctx, "input_reconciliation", input.InputID, holder.WorkspaceID, &record)
	return err == nil && validActReconciliation(input, record)
}

// Called under the device lane. The proof and any lane release share a FULL
// commit. Stop's durable session closure wins even if it began before the query.
func (a *Authority) persistActReconciliationLocked(ctx context.Context, workspace, principalID string, input contracts.NativeInput, expected contracts.Device, record actReconciliationRecord, proofRevision int64) error {
	var current contracts.Device
	deviceRevision, err := a.Store.Get(ctx, "device", input.DeviceID, &current)
	if err != nil {
		return err
	}
	if !sameRecoveryGeneration(expected, current) || !sameControlConnection(expected, current) || current.Epoch != input.Epoch || current.SessionID != input.SessionID {
		return errActReconciliationSessionChanged
	}
	var original contracts.NativeInput
	inputRevision, err := a.Store.GetInWorkspace(ctx, "input", input.InputID, workspace, &original)
	if err != nil {
		return err
	}
	originalHash, err := actOriginalHash(original)
	if err != nil {
		return err
	}
	if originalHash != record.OriginalHash {
		return errors.New("INPUT_RECONCILIATION_IDENTITY_CHANGED")
	}
	var holder contracts.Hold
	holdRevision, err := a.Store.GetInWorkspace(ctx, "hold", input.HoldID, workspace, &holder)
	if err != nil {
		return err
	}
	principalGuards, err := a.authorizeInputReconciliation(ctx, workspace, principalID, input, holder)
	if err != nil {
		return err
	}
	proofDoc := store.Doc{Kind: "input_reconciliation", ID: input.InputID, Workspace: workspace, Value: record}
	if proofRevision == 0 {
		proofDoc.CreateOnly = true
	} else {
		proofDoc.Expected = &proofRevision
	}
	docs := []store.Doc{proofDoc, {Kind: "device", ID: current.DeviceID, Expected: &deviceRevision, ReadOnly: true}, {Kind: "input", ID: input.InputID, Workspace: workspace, Expected: &inputRevision, ReadOnly: true}, {Kind: "hold", ID: holder.HoldID, Workspace: workspace, Expected: &holdRevision, ReadOnly: true}}

	docs = append(docs, principalGuards...)
	mayRelease := validActReconciliation(input, record) && original.Settlement == "interrupted" && current.Fenced && current.ActiveInputID == input.InputID && holder.State == "active" && holder.Epoch == input.Epoch && holder.SessionID == input.SessionID
	a.mu.Lock()
	live := a.live[input.DeviceID][input.InputID] != nil
	a.mu.Unlock()
	mayRelease = mayRelease && !live
	var closure contracts.ResourceClosure
	_, closureErr := a.Store.Get(ctx, "closure", sessionResourceID(input.DeviceID, input.SessionID), &closure)
	if closureErr == nil {
		mayRelease = false
	} else if !errors.Is(closureErr, store.ErrNotFound) {
		return closureErr
	}
	if mayRelease {
		rows, err := a.Store.SessionInputs(ctx, workspace, input.DeviceID, input.SessionID)
		if err != nil {
			return err
		}
		for _, raw := range rows {
			var other contracts.NativeInput
			if err := contracts.DecodeJSON(raw, &other); err != nil {
				return err
			}
			if other.InputID != input.InputID && (other.Settlement == "running" || other.Settlement == "interrupted") && !a.releaseResolved(ctx, other) {
				mayRelease = false
				break
			}
		}
	}
	if mayRelease {
		current.Fenced, current.ActiveInputID = false, ""
		current.Control = readyControl(current, "original action ledger returned a terminal effect")
		docs[1] = store.Doc{Kind: "device", ID: current.DeviceID, Value: current, Expected: &deviceRevision}
	}
	return a.Store.Batch(ctx, docs, "input.reconciled", input.InputID, record.Proof)
}

func (a *Authority) authorizeInputReconciliation(ctx context.Context, workspace, principalID string, input contracts.NativeInput, holder contracts.Hold) ([]store.Doc, error) {
	forbidden := errors.New("INPUT_RECONCILIATION_FORBIDDEN")
	if principalID == "" || holder.DeviceID != input.DeviceID || holder.OwnerID != input.OwnerID {
		return nil, forbidden
	}
	var principal authz.Principal
	revision, err := a.Store.Get(ctx, "principal", principalID, &principal)
	if err != nil {
		return nil, err
	}
	if principal.Revoked {
		return nil, forbidden
	}
	if principal.ExpiresAt != "" {
		expiry, err := time.Parse(time.RFC3339Nano, principal.ExpiresAt)
		if err != nil || !time.Now().Before(expiry) {
			return nil, forbidden
		}
	}
	guards := []store.Doc{{Kind: "principal", ID: principalID, Expected: &revision, ReadOnly: true}}
	if principal.ParentID != "" {
		var parent authz.Principal
		parentRevision, err := a.Store.Get(ctx, "principal", principal.ParentID, &parent)
		if err != nil {
			return nil, err
		}
		if parent.Revoked || principal.Kind == "program" && !parent.Has("control.manual", workspace) {
			return nil, forbidden
		}
		guards = append(guards, store.Doc{Kind: "principal", ID: principal.ParentID, Expected: &parentRevision, ReadOnly: true})
	}
	// Only the configuration owner constructs this context while querying a
	// finished phase. Public input.reconcile keeps its manual/Run boundary.
	if _, configuration := ctx.Value(iosProxyReconciliationKey{}).(iosProxyReconciliationContext); configuration {
		if !principal.Has("control.manual", workspace) || !principal.Has("network.manual", workspace) {
			return nil, forbidden
		}
		configurationGuards, err := a.iosProxyReconciliationGuards(ctx, workspace, principalID, input, holder)
		if err != nil {
			return nil, err
		}
		return append(guards, configurationGuards...), nil
	}
	manual := holder.OwnerKind == "manual" && holder.PrincipalID == principalID && principal.Has("control.manual", workspace)
	run := holder.OwnerKind == "run" && (principal.IsOperator() && principal.Has("run", workspace) || principal.Kind == "worker" && input.AttemptID != "" && principal.AttemptID == input.AttemptID && principal.Has("attempt", workspace))
	if manual || run {
		// Guard the exact principal version that granted access, so revocation
		// during a ledger read cannot publish a proof or reopen the lane.
		return guards, nil
	}
	return nil, forbidden
}
