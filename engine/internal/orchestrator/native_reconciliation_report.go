package orchestrator

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"sort"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/store"
)

type reportActReconciliation struct {
	Proof        contracts.InputReconciliation  `json:"proof"`
	OriginalHash string                         `json:"originalHash"`
	Query        contracts.NativeActQueryResult `json:"query"`
}

type reportActEvidence struct {
	InputID      string   `json:"inputId"`
	HoldID       string   `json:"holdId"`
	DeviceID     string   `json:"deviceId"`
	SessionID    string   `json:"sessionId"`
	EvidenceRefs []string `json:"evidenceRefs"`
}

// Late device facts are a new, independently hashed document. The original
// input and sealed verdict remain the facts known when the run was sealed.
func (o *Orchestrator) withNativeReconciliation(ctx context.Context, workspace, runID string, report map[string]any) (map[string]any, error) {
	raw, err := base64.StdEncoding.DecodeString(report["sealedPayloadBase64"].(string))
	if err != nil {
		return nil, err
	}
	var sealed struct {
		Run         contracts.Run       `json:"run"`
		NativeScope RunNativeScope      `json:"nativeScope"`
		Inputs      []json.RawMessage   `json:"nativeInputs"`
		Origins     []NativeInputOrigin `json:"nativeInputOrigins"`
	}
	if err = contracts.DecodeJSON(raw, &sealed); err != nil {
		return nil, err
	}
	originals := []contracts.NativeInput{}
	seen := map[string]bool{}
	for _, original := range sealed.Inputs {
		var input contracts.NativeInput
		if err = contracts.DecodeJSON(original, &input); err != nil {
			return nil, err
		}
		if input.Operation != "act" || input.CertaintyMode != "native_rpc" || input.StudioState != "dispatching" || (input.Settlement != "interrupted" && input.Settlement != "running") {
			continue
		}
		if sealed.Run.WorkspaceID != workspace || !contains(sealed.Run.DeviceIDs, input.DeviceID) || seen[input.InputID] || !originalReportActScope(workspace, runID, sealed.NativeScope, sealed.Origins, input) {
			return nil, errors.New("NATIVE_RECONCILIATION_ORIGINAL_SCOPE_MISMATCH")
		}
		seen[input.InputID] = true
		originals = append(originals, input)
	}
	// Never reuse an outer, previously persisted supplement as fresh authority.
	view := make(map[string]any, len(report)+1)
	for key, value := range report {
		if key != "nativeReconciliationSupplement" {
			view[key] = value
		}
	}
	if len(originals) == 0 {
		return view, nil
	}
	value, asOf, err := o.Store.Snapshot(ctx, func(scope context.Context) (any, error) {
		supplement := contracts.NativeReconciliationSupplement{WorkspaceID: workspace, RunID: runID, OriginalManifestHash: report["manifestHash"].(string), Inputs: []contracts.NativeReconciliationEntry{}, EvidenceManifest: []contracts.EvidenceItem{}, MissingEvidenceRefs: []string{}}
		evidenceIDs := map[string]bool{}
		for _, input := range originals {
			var record reportActReconciliation
			if _, err := o.Store.GetInWorkspace(scope, "input_reconciliation", input.InputID, workspace, &record); errors.Is(err, store.ErrNotFound) {
				continue
			} else if err != nil {
				return nil, err
			}
			if err := validateReportActReconciliation(input, record); err != nil {
				return nil, err
			}
			supplement.Inputs = append(supplement.Inputs, contracts.NativeReconciliationEntry{InputID: input.InputID, HoldID: input.HoldID, DeviceID: input.DeviceID, SessionID: input.SessionID, ActionID: input.InputID, PayloadHash: input.PayloadHash, Proof: publicActReconciliationProof(record.Proof)})
			if len(record.Proof.EvidenceRefs) == 0 {
				continue
			}
			var capture reportActEvidence
			if _, err := o.Store.GetInWorkspace(scope, "input_act_evidence", input.InputID, workspace, &capture); err != nil {
				return nil, err
			}
			if capture.InputID != input.InputID || capture.HoldID != input.HoldID || capture.DeviceID != input.DeviceID || capture.SessionID != input.SessionID || !sameReportJSON(capture.EvidenceRefs, record.Proof.EvidenceRefs) {
				return nil, errors.New("NATIVE_RECONCILIATION_EVIDENCE_SCOPE_MISMATCH")
			}
			for _, id := range record.Proof.EvidenceRefs {
				var item contracts.EvidenceItem
				if _, err := o.Store.GetInWorkspace(scope, "evidence", id, workspace, &item); errors.Is(err, store.ErrNotFound) {
					if !evidenceIDs[id] {
						supplement.MissingEvidenceRefs = append(supplement.MissingEvidenceRefs, id)
						evidenceIDs[id] = true
					}
					continue
				} else if err != nil {
					return nil, err
				}
				after := record.Query.Result.After
				if item.EvidenceID != id || item.WorkspaceID != workspace || item.AfterInput != input.InputID || item.CaptureSeq == "" || item.CaptureSeq != after.CaptureSeq || item.AppContext != after.AppContext || (item.Kind != "screenshot" && item.Kind != "act_tree_diff") {
					return nil, errors.New("NATIVE_RECONCILIATION_EVIDENCE_SCOPE_MISMATCH")
				}
				if evidenceIDs[id] {
					continue
				}
				evidenceIDs[id] = true
				supplement.EvidenceManifest = append(supplement.EvidenceManifest, item)
				if item.Availability != "available" {
					supplement.MissingEvidenceRefs = append(supplement.MissingEvidenceRefs, id)
				}
			}
		}
		sort.Slice(supplement.EvidenceManifest, func(i, j int) bool {
			return supplement.EvidenceManifest[i].EvidenceID < supplement.EvidenceManifest[j].EvidenceID
		})
		sort.Strings(supplement.MissingEvidenceRefs)
		return supplement, nil
	})
	if err != nil {
		return nil, err
	}
	supplement := value.(contracts.NativeReconciliationSupplement)
	if len(supplement.Inputs) == 0 {
		return view, nil
	}
	supplement.AsOf, supplement.CheckedAt = asOf, store.Now()
	if err = evidence.SealNativeReconciliationSupplement(&supplement); err != nil {
		return nil, err
	}
	view["nativeReconciliationSupplement"] = supplement
	return view, nil
}

func originalReportActScope(workspace, runID string, scope RunNativeScope, origins []NativeInputOrigin, input contracts.NativeInput) bool {
	if input.InputID == "" || input.OwnerID != runID || input.HoldID == "" || input.DeviceID == "" || input.SessionID == "" || input.Epoch == "" || input.PayloadHash == "" || scope.WorkspaceID != workspace || scope.RunID != runID {
		return false
	}
	held := false
	for _, hold := range scope.Holds {
		if hold.HoldID == input.HoldID && hold.DeviceID == input.DeviceID && hold.Epoch == input.Epoch {
			held = true
		}
	}
	if !held {
		return false
	}
	for _, origin := range origins {
		if origin.InputID == input.InputID && origin.RunID == runID && origin.HoldID == input.HoldID && origin.DeviceID == input.DeviceID && origin.AttemptID == input.AttemptID {
			return true
		}
	}
	return false
}

func validateReportActReconciliation(input contracts.NativeInput, record reportActReconciliation) error {
	if record.OriginalHash == "" {
		return errors.New("NATIVE_RECONCILIATION_ORIGINAL_UNVERIFIABLE")
	}
	// Authority hashes this generated struct with its exact JSON-number payloads.
	// Re-encoding a generic map would change the identity field order.
	original, err := json.Marshal(input)
	if err != nil {
		return err
	}
	if digest.Hash(original) != record.OriginalHash {
		return errors.New("NATIVE_RECONCILIATION_ORIGINAL_MISMATCH")
	}
	p, q := record.Proof, record.Query
	if err := contracts.Validate("InputReconciliation", p); err != nil {
		return err
	}
	if err := contracts.Validate("NativeActQueryResult", q); err != nil {
		return err
	}
	if p.InputID != input.InputID || p.ActionID != input.InputID || p.DeviceID != input.DeviceID || p.SessionID != input.SessionID || q.ActionID != input.InputID {
		return errors.New("NATIVE_RECONCILIATION_IDENTITY_MISMATCH")
	}
	switch p.Status {
	case "resolved":
		if p.Result == nil || q.Status != "finished" || !sameReportJSON(*p.Result, q.Result) || (q.Result.Effect != "applied" && q.Result.Effect != "not_applied") {
			return errors.New("NATIVE_RECONCILIATION_PROOF_MISMATCH")
		}
	case "running":
		if p.Result != nil || q.Status != "running" {
			return errors.New("NATIVE_RECONCILIATION_PROOF_MISMATCH")
		}
	case "unknown":
		if p.Result != nil || (q.Status != "unknown" && !(q.Status == "finished" && q.Result.Effect == "unknown")) {
			return errors.New("NATIVE_RECONCILIATION_PROOF_MISMATCH")
		}
	}
	if q.Status == "finished" && (q.Result.ActionID != input.InputID || q.Result.SessionID != input.SessionID) {
		return errors.New("NATIVE_RECONCILIATION_IDENTITY_MISMATCH")
	}
	if p.Status != "resolved" && len(p.EvidenceRefs) > 0 {
		return errors.New("NATIVE_RECONCILIATION_PROOF_MISMATCH")
	}
	return nil
}

func sameReportJSON(a, b any) bool {
	left, e1 := json.Marshal(a)
	right, e2 := json.Marshal(b)
	return e1 == nil && e2 == nil && bytes.Equal(left, right)
}

// Captures have their own quota, expiry and evidence identity. Publishing raw
// capture bodies here would resurrect expired evidence from the private ledger.
func publicActReconciliationProof(proof contracts.InputReconciliation) contracts.InputReconciliation {
	if proof.Result != nil {
		result := *proof.Result
		result.After.Screenshot = ""
		result.After.TreeDiff = nil
		result.After.TreeDiffTruncated = false
		proof.Result = &result
	}
	return proof
}
