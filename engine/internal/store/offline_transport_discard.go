package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"

	"dev.vilox/engine/internal/contracts"
)

const OfflineTransportDiscardScope = "discard-one-invalid-network-binding-source-preserve-all-other-state-v1"

type OfflineTransportDiscardTarget struct {
	WorkspaceID string `json:"workspaceId"`
	DocumentID  string `json:"documentId"`
	Revision    int64  `json:"revision"`
	BodySHA256  string `json:"bodySha256"`
}

type OfflineTransportDiscardDocument struct {
	Kind        string `json:"kind"`
	ID          string `json:"id"`
	WorkspaceID string `json:"workspaceId"`
	Revision    int64  `json:"revision"`
	BodySHA256  string `json:"bodySha256"`
}

// This is a local history-discard plan, never a source retirement receipt.
// Bodies, credentials, device output and traffic do not enter the plan.
type OfflineTransportDiscardPlan struct {
	Scope                     string                            `json:"scope"`
	StateRoot                 string                            `json:"stateRoot"`
	StoreID                   string                            `json:"storeId"`
	Target                    OfflineTransportDiscardTarget     `json:"target"`
	Anchors                   []OfflineTransportDiscardDocument `json:"anchors"`
	ProofRefs                 []string                          `json:"proofRefs"`
	EvidenceReferenceRevision int64                             `json:"evidenceReferenceRevision"`
}

type offlineTransportDiscardReader struct {
	ctx  context.Context
	tx   *sql.Tx
	plan *OfflineTransportDiscardPlan
}

func (r offlineTransportDiscardReader) read(kind, id, workspace string, value any) error {
	if id == "" {
		return errors.New("OFFLINE_TRANSPORT_DISCARD_ANCHOR_ID_REQUIRED")
	}
	var raw []byte
	var revision int64
	err := r.tx.QueryRowContext(r.ctx, "SELECT body,revision FROM docs WHERE kind=? AND id=? AND workspace=?", kind, id, workspace).Scan(&raw, &revision)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("OFFLINE_TRANSPORT_DISCARD_ANCHOR_MISSING: kind=%s id=%s", kind, id)
	}
	if err != nil {
		return err
	}
	if revision < 1 || contracts.DecodeJSON(raw, value) != nil {
		return fmt.Errorf("OFFLINE_TRANSPORT_DISCARD_ANCHOR_INVALID: kind=%s id=%s", kind, id)
	}
	r.plan.Anchors = append(r.plan.Anchors, OfflineTransportDiscardDocument{kind, id, workspace, revision, offlineHash(raw)})
	return nil
}

func (r offlineTransportDiscardReader) closure(id, workspace, kind, scope, owner, device string) (contracts.ResourceClosure, error) {
	var resource contracts.ResourceClosure
	if err := r.read("closure", id, workspace, &resource); err != nil {
		return resource, err
	}
	if resource.ResourceID != id || resource.Kind != kind || resource.OwnerScope != scope || resource.OwnerID != owner || resource.DeviceID != device || resource.Status != "closed" || resource.ProofRef == "" {
		return resource, fmt.Errorf("OFFLINE_TRANSPORT_DISCARD_CLOSURE_UNCONFIRMED: id=%s", id)
	}
	r.plan.ProofRefs = append(r.plan.ProofRefs, resource.ProofRef)
	return resource, nil
}

// Planning does not call Open, install indexes, run recovery or start a publisher.
// Its caller holds the normal-stop/bootstrap/engine/Singleton exclusion.
func PlanOfflineTransportDiscard(ctx context.Context, root string, target OfflineTransportDiscardTarget) (OfflineTransportDiscardPlan, error) {
	db, err := offlineDB(root, false)
	if err != nil {
		return OfflineTransportDiscardPlan{}, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return OfflineTransportDiscardPlan{}, err
	}
	defer tx.Rollback()
	plan, err := offlineTransportDiscardPlan(ctx, tx, root, target)
	if err != nil {
		return plan, err
	}
	return plan, tx.Commit()
}

func offlineTransportDiscardPlan(ctx context.Context, tx *sql.Tx, root string, target OfflineTransportDiscardTarget) (OfflineTransportDiscardPlan, error) {
	plan := OfflineTransportDiscardPlan{Scope: OfflineTransportDiscardScope, StateRoot: root, Target: target}
	hash, err := hex.DecodeString(target.BodySHA256)
	if target.WorkspaceID == "" || target.DocumentID == "" || target.Revision < 1 || err != nil || len(hash) != 32 || hex.EncodeToString(hash) != target.BodySHA256 {
		return plan, errors.New("OFFLINE_TRANSPORT_DISCARD_TARGET_INVALID")
	}
	r := offlineTransportDiscardReader{ctx, tx, &plan}
	var raw map[string]json.RawMessage
	if err = r.read("network_binding_source", target.DocumentID, target.WorkspaceID, &raw); err != nil {
		return plan, err
	}
	actual := plan.Anchors[0]
	if actual.Revision != target.Revision || actual.BodySHA256 != target.BodySHA256 {
		return plan, errors.New("OFFLINE_TRANSPORT_DISCARD_TARGET_CHANGED")
	}
	// The old object supplies locators only. It never becomes a current source
	// or supplies an execution/retirement fact, including through an inferred kind.
	if _, present := raw["sourceKind"]; present {
		return plan, errors.New("OFFLINE_TRANSPORT_DISCARD_TARGET_NOT_SUPPORTED")
	}
	locators := map[string]string{}
	for _, field := range []string{"workspaceId", "bindingId", "sessionId", "deviceId", "ownerScope", "ownerId", "attemptId", "sourceId", "sourceBindingId", "rulesGeneration", "sourceRulesGeneration", "sourceGeneration", "captureId", "state", "retiredAt", "tunnelId", "nativeConnectionId"} {
		value, exists := raw[field]
		var text string
		if !exists || bytes.Equal(bytes.TrimSpace(value), []byte("null")) || json.Unmarshal(value, &text) != nil {
			return plan, errors.New("OFFLINE_TRANSPORT_DISCARD_TARGET_NOT_SUPPORTED")
		}
		locators[field] = text
	}
	if locators["workspaceId"] != target.WorkspaceID || locators["ownerScope"] != "run" || locators["state"] != "active" || locators["retiredAt"] != "" || locators["tunnelId"] != "" || locators["nativeConnectionId"] != "" || target.DocumentID != NetworkBindingSourceID(target.WorkspaceID, locators["bindingId"], locators["sourceId"]) {
		return plan, errors.New("OFFLINE_TRANSPORT_DISCARD_TARGET_NOT_SUPPORTED")
	}
	var identity struct {
		ID string `json:"id"`
	}
	if err = r.read("store_identity", "active", "", &identity); err != nil {
		return plan, err
	}
	if identity.ID == "" {
		return plan, errors.New("STORE_IDENTITY_MISSING")
	}
	plan.StoreID = identity.ID
	var workspace contracts.Workspace
	if err = r.read("workspace", target.WorkspaceID, target.WorkspaceID, &workspace); err != nil {
		return plan, err
	}
	if workspace.WorkspaceID != target.WorkspaceID || workspace.RetiredInto != "" {
		return plan, errors.New("OFFLINE_TRANSPORT_DISCARD_WORKSPACE_INVALID")
	}
	var record struct {
		Capture   contracts.AndroidNetworkCapture `json:"capture"`
		Pending   *bool                           `json:"pending"`
		Ownership struct {
			Kind      string `json:"kind"`
			RunID     string `json:"runId"`
			AttemptID string `json:"attemptId"`
			BindingID string `json:"bindingId"`
		} `json:"ownership"`
		SourceRetirement *struct {
			SourceResourceID      string         `json:"sourceResourceId"`
			ProofRef              string         `json:"proofRef"`
			ProofBasis            string         `json:"proofBasis"`
			TerminationDispatched *bool          `json:"terminationDispatched"`
			Hold                  contracts.Hold `json:"hold"`
		} `json:"sourceRetirement"`
	}
	if err = r.read("android_capture", locators["captureId"], target.WorkspaceID, &record); err != nil {
		return plan, err
	}
	c, q := record.Capture, record.SourceRetirement
	if c.CaptureID != locators["captureId"] || c.WorkspaceID != target.WorkspaceID || c.State != "closed" || c.ProofRef == "" || record.Pending == nil || *record.Pending {
		return plan, errors.New("OFFLINE_TRANSPORT_DISCARD_CAPTURE_UNCONFIRMED")
	}
	if record.Ownership.Kind != "attempt" || record.Ownership.RunID != locators["ownerId"] || record.Ownership.AttemptID != locators["attemptId"] || record.Ownership.BindingID != locators["bindingId"] || c.BindingID != locators["bindingId"] || c.SessionID != locators["sessionId"] || c.Owner.CaptureID != c.CaptureID || c.Owner.DeviceID != locators["deviceId"] || c.Owner.NetworkSessionID != c.SessionID {
		return plan, errors.New("OFFLINE_TRANSPORT_DISCARD_CAPTURE_OWNER_CHANGED")
	}
	if c.Owner.PreparationID == "" || c.Owner.Generation == "" || c.Owner.Generation != locators["sourceGeneration"] || c.ResourceID != c.CaptureID+":vpn" || locators["sourceId"] != c.CaptureID+":"+c.Owner.Generation || q == nil || q.ProofRef != c.ProofRef || q.SourceResourceID != c.Owner.PreparationID+":android_native_process" || q.TerminationDispatched == nil {
		return plan, errors.New("OFFLINE_TRANSPORT_DISCARD_SOURCE_PROOF_UNCONFIRMED")
	}
	if !(q.ProofBasis == "already_exited" && !*q.TerminationDispatched || q.ProofBasis == "force_stopped" && *q.TerminationDispatched) {
		return plan, errors.New("OFFLINE_TRANSPORT_DISCARD_SOURCE_PROOF_UNCONFIRMED")
	}
	vpn, err := r.closure(c.ResourceID, target.WorkspaceID, "android_vpn_capture", "attempt", locators["attemptId"], c.Owner.DeviceID)
	if err != nil {
		return plan, err
	}
	source, err := r.closure(q.SourceResourceID, target.WorkspaceID, "android_native_process", "studio", c.Owner.PreparationID, c.Owner.DeviceID)
	if err != nil {
		return plan, err
	}
	if vpn.ProofRef != c.ProofRef || source.ProofRef != c.ProofRef {
		return plan, errors.New("OFFLINE_TRANSPORT_DISCARD_SOURCE_PROOF_CHANGED")
	}
	var preparation contracts.PreparationRecord
	if err = r.read("preparation", c.Owner.PreparationID, target.WorkspaceID, &preparation); err != nil {
		return plan, err
	}
	if preparation.PreparationID != c.Owner.PreparationID || preparation.WorkspaceID != target.WorkspaceID || preparation.DeviceID != c.Owner.DeviceID || preparation.BaseDevice.Platform != "android" || preparation.State != "resources_closed" {
		return plan, errors.New("OFFLINE_TRANSPORT_DISCARD_PREPARATION_UNCONFIRMED")
	}
	found := 0
	for _, resource := range preparation.Resources {
		if resource.Status != "closed" || resource.ProofRef == "" {
			return plan, errors.New("OFFLINE_TRANSPORT_DISCARD_PREPARATION_UNCONFIRMED")
		}
		if resource.ResourceID == source.ResourceID {
			found++
			if resource.Kind != source.Kind || resource.OwnerScope != source.OwnerScope || resource.OwnerID != source.OwnerID || resource.DeviceID != source.DeviceID || resource.ProofRef != source.ProofRef {
				return plan, errors.New("OFFLINE_TRANSPORT_DISCARD_SOURCE_PROOF_CHANGED")
			}
		}
	}
	if found != 1 {
		return plan, errors.New("OFFLINE_TRANSPORT_DISCARD_SOURCE_PROOF_UNCONFIRMED")
	}
	var hold contracts.Hold
	if err = r.read("hold", q.Hold.HoldID, target.WorkspaceID, &hold); err != nil {
		return plan, err
	}
	if hold.HoldID != q.Hold.HoldID || hold.WorkspaceID != target.WorkspaceID || hold.OwnerKind != "run" || hold.OwnerID != locators["ownerId"] || hold.DeviceID != c.Owner.DeviceID || hold.State != "released" || hold.ReleaseProof == "" {
		return plan, errors.New("OFFLINE_TRANSPORT_DISCARD_HOLD_UNCONFIRMED")
	}
	holdClosure, err := r.closure(hold.HoldID, target.WorkspaceID, "device_hold", "run", hold.OwnerID, hold.DeviceID)
	if err != nil {
		return plan, err
	}
	if holdClosure.ProofRef != hold.ReleaseProof {
		return plan, errors.New("OFFLINE_TRANSPORT_DISCARD_HOLD_UNCONFIRMED")
	}
	var session contracts.NetworkSession
	if err = r.read("network_session", c.SessionID, target.WorkspaceID, &session); err != nil {
		return plan, err
	}
	if session.SessionID != c.SessionID || session.WorkspaceID != target.WorkspaceID || session.DeviceID != c.Owner.DeviceID || session.State != "ended" {
		return plan, errors.New("OFFLINE_TRANSPORT_DISCARD_SESSION_UNCONFIRMED")
	}
	var binding contracts.Binding
	if err = r.read("binding", c.BindingID, target.WorkspaceID, &binding); err != nil {
		return plan, err
	}
	if binding.BindingID != c.BindingID || binding.SessionID != c.SessionID || binding.DeviceID != c.Owner.DeviceID || binding.OwnerScope != "run" || binding.OwnerID != hold.OwnerID || binding.AttemptID != locators["attemptId"] || binding.State != "sealed" || binding.Revision == "" || binding.Revision != locators["rulesGeneration"] || locators["sourceBindingId"] != binding.BindingID || locators["sourceRulesGeneration"] != binding.Revision {
		return plan, errors.New("OFFLINE_TRANSPORT_DISCARD_BINDING_UNCONFIRMED")
	}
	var run contracts.Run
	if err = r.read("run", hold.OwnerID, target.WorkspaceID, &run); err != nil {
		return plan, err
	}
	var attempt contracts.Attempt
	if err = r.read("attempt", binding.AttemptID, target.WorkspaceID, &attempt); err != nil {
		return plan, err
	}
	if run.RunID != hold.OwnerID || run.WorkspaceID != target.WorkspaceID || run.SealedAt == "" || run.Lifecycle != "finished" || !slices.Contains(run.AttemptIDs, attempt.AttemptID) || !slices.Contains(run.DeviceIDs, c.Owner.DeviceID) || attempt.AttemptID != binding.AttemptID || attempt.RunID != run.RunID || attempt.DeviceID != c.Owner.DeviceID || attempt.HoldID != hold.HoldID || attempt.SealedAt == "" {
		return plan, errors.New("OFFLINE_TRANSPORT_DISCARD_RUN_UNCONFIRMED")
	}
	var owner struct {
		DeviceID    string `json:"deviceId"`
		CaptureID   string `json:"captureId"`
		WorkspaceID string `json:"workspaceId"`
	}
	if err = r.read("android_capture_owner", c.Owner.DeviceID, "", &owner); err != nil {
		return plan, err
	}
	// A replacement capture on this device has its own owner. It is retained;
	// only a current claim to the original capture contradicts its closed proof.
	if owner.DeviceID != c.Owner.DeviceID || owner.CaptureID == c.CaptureID || (owner.CaptureID == "") != (owner.WorkspaceID == "") {
		return plan, errors.New("OFFLINE_TRANSPORT_DISCARD_CAPTURE_OWNER_UNCONFIRMED")
	}
	var evidence contracts.EvidenceItem
	if err = r.read("evidence", c.ProofRef, target.WorkspaceID, &evidence); err != nil {
		return plan, err
	}
	size, sizeErr := strconv.ParseInt(evidence.Size, 10, 64)
	if evidence.EvidenceID != c.ProofRef || evidence.WorkspaceID != target.WorkspaceID || evidence.Kind != "capture-source-termination" || sizeErr != nil {
		return plan, errors.New("OFFLINE_TRANSPORT_DISCARD_EVIDENCE_INVALID")
	}
	if err = verifyEvidenceObject(ctx, tx, evidence.Hash, size, nil); err != nil {
		return plan, err
	}
	refs := []string{target.DocumentID, c.CaptureID, locators["sourceId"], binding.BindingID, session.SessionID, run.RunID, attempt.AttemptID, hold.HoldID, preparation.PreparationID, source.ResourceID}
	if err = offlineTransportDiscardReferences(ctx, tx, target, c.CaptureID, locators["sourceId"], refs); err != nil {
		return plan, err
	}
	if err = tx.QueryRowContext(ctx, "SELECT revision FROM evidence_reference_revision WHERE workspace=?", target.WorkspaceID).Scan(&plan.EvidenceReferenceRevision); err != nil {
		return plan, err
	}
	if plan.EvidenceReferenceRevision < 1 {
		return plan, errors.New("OFFLINE_TRANSPORT_DISCARD_EVIDENCE_REVISION_INVALID")
	}
	sort.Slice(plan.Anchors, func(i, j int) bool {
		a, b := plan.Anchors[i], plan.Anchors[j]
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.ID < b.ID
	})
	sort.Strings(plan.ProofRefs)
	plan.ProofRefs = slices.Compact(plan.ProofRefs)
	return plan, nil
}

// Reuse the existing current-ledger predicates and indexes. Old source fields
// and historical input settlement labels never create or retire an owner.
const offlineTransportDiscardReferencesSQL = `WITH resources(kind,id,workspace,body) AS (
 SELECT kind,id,workspace,body FROM docs INDEXED BY docs_runtime_active WHERE ` + activeRuntimePredicate + `
 UNION ALL SELECT kind,id,workspace,body FROM docs INDEXED BY docs_recovery_closure WHERE ` + recoveryClosurePredicate + `
 UNION ALL SELECT kind,id,workspace,body FROM docs INDEXED BY docs_recovery_worker WHERE ` + workerRecoveryPredicate + `
 UNION ALL SELECT kind,id,workspace,body FROM docs INDEXED BY docs_input_pending WHERE kind='input' AND json_extract(body,'$.settlement') IN ('running')
 UNION ALL SELECT kind,id,workspace,body FROM docs INDEXED BY docs_recovery_principal WHERE ` + recoveryPrincipalPredicate + `
 UNION ALL SELECT kind,id,workspace,body FROM docs INDEXED BY docs_recovery_binding WHERE ` + recoveryBindingPredicate + `
 UNION ALL SELECT kind,id,workspace,body FROM docs INDEXED BY docs_endpoint_unretired WHERE ` + unretiredEndpoint + `
 UNION ALL SELECT kind,id,workspace,body FROM docs INDEXED BY docs_recovery_open_flow WHERE ` + recoveryOpenFlowPredicate + `
) SELECT r.kind,r.id FROM resources r,json_tree(r.body) ref
 WHERE ref.type='text' AND ref.value IN (SELECT value FROM json_each(?)) LIMIT 1`

func offlineTransportDiscardReferences(ctx context.Context, tx *sql.Tx, target OfflineTransportDiscardTarget, capture, source string, refs []string) error {
	raw, err := json.Marshal(refs)
	if err != nil {
		return err
	}
	var kind, id string
	err = tx.QueryRowContext(ctx, offlineTransportDiscardReferencesSQL, string(raw)).Scan(&kind, &id)
	if err == nil {
		return fmt.Errorf("OFFLINE_TRANSPORT_DISCARD_ACTIVE_REFERENCE: kind=%s id=%s", kind, id)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	// Enumerate the source index's workspace keys (including an orphan scope),
	// then seek the exact source/capture without scanning historical bodies.
	rows, err := tx.QueryContext(ctx, "SELECT DISTINCT workspace FROM docs INDEXED BY docs_network_binding_source_capture WHERE kind='network_binding_source' ORDER BY workspace")
	if err != nil {
		return err
	}
	var workspaces []string
	for rows.Next() {
		var workspace string
		if err = rows.Scan(&workspace); err != nil {
			rows.Close()
			return err
		}
		workspaces = append(workspaces, workspace)
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, workspace := range workspaces {
		for _, query := range []struct{ field, index, value string }{{"captureId", "docs_network_binding_source_capture", capture}, {"sourceId", "docs_network_binding_source_source", source}} {
			err = tx.QueryRowContext(ctx, "SELECT id FROM docs INDEXED BY "+query.index+" WHERE kind='network_binding_source' AND workspace=? AND json_extract(body,'$."+query.field+"')=? AND id!=? AND coalesce(json_extract(body,'$.state'),'')!='retired' LIMIT 1", workspace, query.value, target.DocumentID).Scan(&id)
			if err == nil {
				return fmt.Errorf("OFFLINE_TRANSPORT_DISCARD_SOURCE_REFERENCE_ACTIVE: id=%s", id)
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
	}
	return nil
}

// Apply never rewrites a closed fact, releases a resource, emits an execution
// event, or removes evidence/files. The caller has frozen the stopped instance.
func ApplyOfflineTransportDiscard(ctx context.Context, approved OfflineTransportDiscardPlan) error {
	if approved.Scope != OfflineTransportDiscardScope {
		return errors.New("OFFLINE_TRANSPORT_DISCARD_SCOPE_INVALID")
	}
	db, err := offlineDB(approved.StateRoot, true)
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	current, err := offlineTransportDiscardPlan(ctx, tx, approved.StateRoot, approved.Target)
	if err != nil {
		return err
	}
	a, _ := json.Marshal(approved)
	b, _ := json.Marshal(current)
	if !bytes.Equal(a, b) {
		return errors.New("OFFLINE_TRANSPORT_DISCARD_PLAN_CHANGED")
	}
	var before int64
	if err = tx.QueryRowContext(ctx, "SELECT total_changes()").Scan(&before); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, "DELETE FROM docs WHERE kind='network_binding_source' AND id=? AND workspace=? AND revision=?", approved.Target.DocumentID, approved.Target.WorkspaceID, approved.Target.Revision)
	if err != nil {
		return err
	}
	deleted, err := result.RowsAffected()
	if err != nil || deleted != 1 {
		return errors.Join(err, errors.New("OFFLINE_TRANSPORT_DISCARD_TARGET_CHANGED"))
	}
	var after, revision int64
	if err = tx.QueryRowContext(ctx, "SELECT total_changes()").Scan(&after); err != nil {
		return err
	}
	if err = tx.QueryRowContext(ctx, "SELECT revision FROM evidence_reference_revision WHERE workspace=?", approved.Target.WorkspaceID).Scan(&revision); err != nil {
		return err
	}
	// SQLite includes trigger writes in total_changes: precisely one document
	// delete and its existing source evidence-reference revision update are allowed.
	if after-before != 2 || revision != approved.EvidenceReferenceRevision+1 {
		return errors.New("OFFLINE_TRANSPORT_DISCARD_UNEXPECTED_WRITE")
	}
	for _, anchor := range approved.Anchors {
		if anchor.Kind == "network_binding_source" && anchor.ID == approved.Target.DocumentID {
			continue
		}
		var raw []byte
		var rev int64
		if err = tx.QueryRowContext(ctx, "SELECT body,revision FROM docs WHERE kind=? AND id=? AND workspace=?", anchor.Kind, anchor.ID, anchor.WorkspaceID).Scan(&raw, &rev); err != nil {
			return err
		}
		if rev != anchor.Revision || offlineHash(raw) != anchor.BodySHA256 {
			return errors.New("OFFLINE_TRANSPORT_DISCARD_ANCHOR_CHANGED")
		}
	}
	return tx.Commit()
}
