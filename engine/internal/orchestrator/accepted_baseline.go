package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"errors"
	"fmt"
)

var errAcceptedBaseline = errors.New("CASE_ACCEPTED_BASELINE_INVALID")

type acceptedCaseBaseline struct {
	baseline map[string]any
	version  int64
}

// Only the Freeze owner creates this author snapshot. In particular, the
// Definition's merged config cannot reconstruct the draft's exact inputs or
// Mock scope declarations.
func sourceDraftBaseline(draft map[string]any) (map[string]any, error) {
	baseline, err := iterationObject(map[string]any{
		"caseId": draft["caseId"], "revision": draft["revision"], "source": draft["source"],
		"inputs": draft["inputs"], "mockScopes": draft["mockScopes"],
	})
	if err != nil || draft["sourceKind"] != "flow" || contracts.Validate("CaseIterationBaseline", baseline) != nil {
		return nil, errAcceptedBaseline
	}
	return baseline, nil
}

// Version rows are create-only. Validate their complete bytes and durable
// identity before using them as an accepted baseline reference.
func (o *Orchestrator) readCaseVersionSnapshot(ctx context.Context, workspace, caseID string, version int64) (map[string]any, error) {
	if version < 1 {
		return nil, errAcceptedBaseline
	}
	var snapshot map[string]any
	revision, err := o.Store.GetInWorkspace(ctx, "case_version", fmt.Sprintf("%s:%d", caseID, version), workspace, &snapshot)
	if err != nil {
		return nil, errors.Join(errAcceptedBaseline, err)
	}
	number, valid := contracts.JSONInteger(snapshot["version"])
	if contracts.Validate("CaseVersion", snapshot) != nil || revision != 1 || !valid || number != version || snapshot["caseId"] != caseID || snapshot["workspaceId"] != workspace || snapshot["draft"] != false {
		return nil, errAcceptedBaseline
	}
	if value, present := snapshot["sourceDraft"]; present {
		baseline, err := iterationObject(value)
		if err != nil || snapshot["sourceKind"] != "flow" || baseline["caseId"] != caseID {
			return nil, errAcceptedBaseline
		}
	}
	return snapshot, nil
}

func (o *Orchestrator) caseVersionSnapshots(ctx context.Context, workspace, caseID string) ([]map[string]any, error) {
	rows, err := o.Store.List(ctx, "case_version", workspace)
	if err != nil {
		return nil, err
	}
	versions := []map[string]any{}
	accepted := map[int64]any{}
	for _, raw := range rows {
		var listed map[string]any
		if contracts.DecodeJSON(raw, &listed) != nil {
			return nil, errAcceptedBaseline
		}
		if listed["caseId"] != caseID {
			continue
		}
		number, valid := contracts.JSONInteger(listed["version"])
		if !valid {
			return nil, errAcceptedBaseline
		}
		snapshot, err := o.readCaseVersionSnapshot(ctx, workspace, caseID, number)
		if err != nil {
			return nil, err
		}
		if !sameVerificationSnapshot(snapshot, listed) {
			return nil, errAcceptedBaseline
		}
		if value, present := snapshot["sourceDraft"]; present {
			baseline, _ := iterationObject(value)
			revision, _ := contracts.JSONInteger(baseline["revision"])
			if prior, exists := accepted[revision]; exists && !sameVerificationSnapshot(prior, baseline) {
				return nil, errors.New("CASE_ACCEPTED_BASELINE_CONFLICT")
			}
			accepted[revision] = baseline
		}
		versions = append(versions, snapshot)
	}
	return versions, nil
}

// The save owner holds o.mu, which also serializes Freeze publication. Model
// planning occurs before this lookup; a concurrent accepted version is therefore
// considered at the final CAS save, not guessed from the model's earlier input.
func (o *Orchestrator) acceptedBaselineForDraft(ctx context.Context, workspace, caseID string, parentRevision int64, existing map[string]any) (acceptedCaseBaseline, error) {
	if existing == nil {
		return acceptedCaseBaseline{}, nil
	}
	if err := o.validateAcceptedDraftReference(ctx, workspace, caseID, existing); err != nil {
		return acceptedCaseBaseline{}, err
	}
	versions, err := o.caseVersionSnapshots(ctx, workspace, caseID)
	if err != nil {
		return acceptedCaseBaseline{}, err
	}
	var selected acceptedCaseBaseline
	var latest int64
	for _, version := range versions {
		value, present := version["sourceDraft"]
		if !present {
			continue
		}
		baseline, _ := iterationObject(value)
		revision, _ := contracts.JSONInteger(baseline["revision"])
		number, _ := contracts.JSONInteger(version["version"])
		if revision > parentRevision {
			return acceptedCaseBaseline{}, errAcceptedBaseline
		}
		if revision > latest || revision == latest && number > selected.version {
			latest, selected = revision, acceptedCaseBaseline{baseline: baseline, version: number}
		}
	}
	if selected.version > 0 || existing["iteration"] != nil || existing["baseCase"] != nil {
		revision, valid := contracts.JSONInteger(existing["revision"])
		if !valid || revision != parentRevision || existing["caseId"] != caseID || existing["workspaceId"] != workspace {
			return acceptedCaseBaseline{}, errors.New("DRAFT_SNAPSHOT_IDENTITY_MISMATCH")
		}
	}
	return selected, nil
}

// Reads retain the baseline originally saved for that exact candidate revision.
// Later acceptance cannot rewrite its diff; it only changes future saves.
func (o *Orchestrator) validateAcceptedDraftReference(ctx context.Context, workspace, caseID string, draft map[string]any) error {
	if draft["iteration"] == nil {
		return nil
	}
	iteration, err := iterationObject(draft["iteration"])
	if err != nil {
		return err
	}
	value, present := iteration["baselineVersion"]
	if !present {
		return nil
	}
	number, valid := contracts.JSONInteger(value)
	if !valid || number < 1 {
		return errAcceptedBaseline
	}
	version, err := o.readCaseVersionSnapshot(ctx, workspace, caseID, number)
	if err != nil {
		return err
	}
	if version["sourceDraft"] == nil || !sameVerificationSnapshot(iteration["baseline"], version["sourceDraft"]) {
		return errAcceptedBaseline
	}
	return nil
}

// RawMessage preserves explicit optional zero/false/empty rule declarations.
func marshalSourceDraft(draft map[string]any) (json.RawMessage, error) {
	baseline, err := sourceDraftBaseline(draft)
	if err != nil {
		return nil, err
	}
	return json.Marshal(baseline)
}
