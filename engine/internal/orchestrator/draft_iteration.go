package orchestrator

import (
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/workersup"
	"encoding/json"
	"errors"
	"sort"
)

const maxIterationChanges = 8192

var errDraftIteration = errors.New("CASE_ITERATION_INVALID")

// Iteration metadata describes a candidate, never approves its business oracle.
// Keep the comparison saved for that candidate. Only an explicitly frozen
// author revision can become the baseline of a subsequent CAS save.
func recomputeDraftIteration(existing, draft map[string]any, anchor acceptedCaseBaseline) error {
	if existing != nil && (existing["iteration"] != nil || existing["baseCase"] != nil || draft["baseCase"] != nil || anchor.version > 0) {
		if err := validateCollectionDraft(existing); err != nil {
			return err
		}
	}
	var baseline map[string]any
	var baselineVersion int64
	if anchor.version > 0 {
		if existing == nil {
			return errDraftIteration
		}
		baseline, baselineVersion = anchor.baseline, anchor.version
	} else if existing != nil && existing["iteration"] != nil {
		prior, err := iterationObject(existing["iteration"])
		if err != nil {
			return err
		}
		baseline, _ = prior["baseline"].(map[string]any)
		baselineVersion, _ = contracts.JSONInteger(prior["baselineVersion"])
	} else if draft["baseCase"] != nil {
		base, err := iterationObject(draft["baseCase"])
		if err != nil || existing == nil || base["caseId"] != existing["caseId"] || draft["caseId"] != existing["caseId"] || !sameVerificationSnapshot(base["revision"], existing["revision"]) || existing["sourceKind"] != "typescript" {
			return errDraftIteration
		}
		baseline, err = iterationObject(map[string]any{
			"caseId": existing["caseId"], "revision": existing["revision"], "source": existing["source"],
			"mockScopes": existing["mockScopes"],
		})
		if err != nil {
			return err
		}
	} else {
		if draft["iteration"] != nil {
			return errDraftIteration
		}
		return nil
	}
	if draft["baseCase"] != nil {
		base, err := iterationObject(draft["baseCase"])
		if err != nil || base["caseId"] != existing["caseId"] || !sameVerificationSnapshot(base["revision"], existing["revision"]) {
			return errDraftIteration
		}
	}
	draft["baseCase"] = map[string]any{"caseId": existing["caseId"], "revision": existing["revision"]}
	iteration, err := deriveDraftIteration(baseline, draft, baselineVersion)
	if err != nil {
		return err
	}
	draft["iteration"] = iteration
	return nil
}

func validateDraftIteration(draft map[string]any) error {
	if draft["iteration"] == nil {
		if draft["baseCase"] != nil {
			return errDraftIteration
		}
		return nil
	}
	if err := contracts.Validate("CaseIteration", draft["iteration"]); err != nil {
		return errDraftIteration
	}
	base, err := iterationObject(draft["baseCase"])
	if err != nil || base["caseId"] != draft["caseId"] {
		return errDraftIteration
	}
	parentRevision, parentOK := contracts.JSONInteger(base["revision"])
	candidateRevision, candidateOK := contracts.JSONInteger(draft["revision"])
	if !parentOK || !candidateOK || parentRevision < 1 || parentRevision != candidateRevision-1 {
		return errDraftIteration
	}
	stored, err := iterationObject(draft["iteration"])
	if err != nil {
		return err
	}
	baseline, _ := stored["baseline"].(map[string]any)
	baselineVersion, _ := contracts.JSONInteger(stored["baselineVersion"])
	derived, err := deriveDraftIteration(baseline, draft, baselineVersion)
	if err != nil || !sameVerificationSnapshot(stored, derived) {
		return errDraftIteration
	}
	return nil
}

func draftIterationNeedsReview(draft map[string]any) (bool, error) {
	if err := validateDraftIteration(draft); err != nil {
		return false, err
	}
	if draft["iteration"] == nil {
		return false, nil
	}
	iteration, err := iterationObject(draft["iteration"])
	if err != nil {
		return false, err
	}
	return iteration["state"] == "review_required" || iteration["state"] == "unavailable", nil
}

func iterationObject(value any) (map[string]any, error) {
	raw, err := json.Marshal(value)
	var result map[string]any
	if err != nil || contracts.DecodeJSON(raw, &result) != nil || result == nil {
		return nil, errDraftIteration
	}
	return result, nil
}

func iterationHash(domain string, value any) (string, error) {
	raw, err := json.Marshal(map[string]any{"domain": domain, "value": value})
	if err != nil {
		return "", errDraftIteration
	}
	return workersup.Hash(raw), nil
}

func deriveDraftIteration(baseline, draft map[string]any, baselineVersion int64) (map[string]any, error) {
	if baselineVersion < 0 {
		return nil, errDraftIteration
	}
	if baseline == nil || baseline["caseId"] != draft["caseId"] || contracts.Validate("CaseIterationBaseline", baseline) != nil {
		return nil, errDraftIteration
	}
	baseRevision, validBase := contracts.JSONInteger(baseline["revision"])
	revision, validRevision := contracts.JSONInteger(draft["revision"])
	if !validBase || !validRevision || revision <= baseRevision {
		return nil, errDraftIteration
	}
	baselineHash, err := iterationHash("vilox.case-iteration.baseline", baseline)
	if err != nil {
		return nil, err
	}
	candidateHash, err := iterationHash("vilox.case-iteration.candidate", map[string]any{
		"workspaceId": draft["workspaceId"], "caseId": draft["caseId"], "revision": draft["revision"],
		"sourceKind": draft["sourceKind"], "source": draft["source"], "mockScopes": draft["mockScopes"],
	})
	if err != nil {
		return nil, err
	}
	changes, diffErr := compareDraftCriteria(baseline, draft)
	state := "unchanged"
	if diffErr != nil {
		state, changes = "unavailable", []map[string]any{}
	} else if len(changes) > 0 {
		state = "additive"
		for _, change := range changes {
			if change["operation"] != "add" {
				state = "review_required"
				break
			}
		}
	}
	result := map[string]any{"baseline": baseline, "baselineHash": baselineHash, "candidateHash": candidateHash, "state": state, "changes": changes}
	if diffErr != nil {
		result["error"] = diffErr.Error()
	}
	hashInput := map[string]any{
		"baselineHash": baselineHash, "candidateHash": candidateHash, "state": state, "changes": changes, "error": result["error"],
	}
	if baselineVersion > 0 {
		result["baselineVersion"], hashInput["baselineVersion"] = baselineVersion, baselineVersion
	}
	changesHash, err := iterationHash("vilox.case-iteration.changes", hashInput)
	if err != nil {
		return nil, err
	}
	result["changesHash"] = changesHash
	if err := contracts.Validate("CaseIteration", result); err != nil {
		return nil, errDraftIteration
	}
	return result, nil
}

// Arbitrary TypeScript is executable code. Changed source requires explicit
// review; textual similarity cannot prove that an existing oracle is preserved.
func compareDraftCriteria(baseline, draft map[string]any) ([]map[string]any, error) {
	if draft["sourceKind"] != "typescript" {
		return nil, errors.New("CASE_ITERATION_SOURCE_KIND_UNAVAILABLE")
	}
	if baseline["source"] != draft["source"] {
		return nil, errors.New("CASE_ITERATION_TYPESCRIPT_REVIEW_REQUIRED")
	}
	before, err := iterationObject(baseline["mockScopes"])
	if err != nil {
		return nil, err
	}
	after, err := iterationObject(draft["mockScopes"])
	if err != nil {
		return nil, err
	}
	keys := map[string]bool{}
	for key := range before {
		keys[key] = true
	}
	for key := range after {
		keys[key] = true
	}
	ordered := make([]string, 0, len(keys))
	for key := range keys {
		ordered = append(ordered, key)
	}
	sort.Strings(ordered)
	changes := []map[string]any{}
	for _, key := range ordered {
		old, had := before[key]
		next, has := after[key]
		if had && has && sameVerificationSnapshot(old, next) {
			continue
		}
		operation := "modify"
		if !has {
			operation = "remove"
		}
		// Even an added scope can change an authored selection. Require review.
		change := map[string]any{"category": "check_dependency", "operation": operation, "id": "mockScopes." + key}
		if had {
			change["before"] = old
		}
		if has {
			change["after"] = next
		}
		changes = append(changes, change)
	}
	if len(changes) > maxIterationChanges {
		return nil, errors.New("CASE_ITERATION_DIFF_LIMIT")
	}
	return changes, nil
}

// Canonical validation applies to the complete stored object before the smaller
// collection projection is decoded. DecodeJSON alone allows unknown fields.
func validateCollectionDraft(snapshot map[string]any) error {
	if snapshot["documentRefs"] == nil {
		return errors.New("CASE_CONTEXT_DECLARATIONS_REQUIRED")
	}
	if err := contracts.Validate("CaseDraft", snapshot); err != nil {
		return errors.New("DRAFT_SNAPSHOT_INVALID")
	}
	return validateDraftIteration(snapshot)
}

// Avoid an implicit approval from model text or UI state: automatic admission
// checks the same persisted candidate that collection and the CAS guard bind.
func validateAutomaticDraft(snapshot map[string]any) error {
	review, err := draftIterationNeedsReview(snapshot)
	if err != nil {
		return err
	}
	if review {
		return errors.New("CASE_ITERATION_REVIEW_REQUIRED")
	}
	return nil
}
