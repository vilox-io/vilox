package orchestrator

import (
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/workersup"
	"encoding/json"
	"errors"
	"io"
	"math"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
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
		if err != nil || existing == nil || base["caseId"] != existing["caseId"] || draft["caseId"] != existing["caseId"] || !sameVerificationSnapshot(base["revision"], existing["revision"]) || existing["sourceKind"] != "flow" {
			return errDraftIteration
		}
		baseline, err = iterationObject(map[string]any{
			"caseId": existing["caseId"], "revision": existing["revision"], "source": existing["source"],
			"inputs": existing["inputs"], "mockScopes": existing["mockScopes"],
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
		"sourceKind": draft["sourceKind"], "source": draft["source"], "inputs": draft["inputs"], "mockScopes": draft["mockScopes"],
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

type iterationCheckKey struct {
	id         string
	occurrence int64
}
type iterationCheck struct {
	condition any
	prefix    string
	step      int
}
type iterationFlow struct {
	inputs, requires, environment map[string]any
	checks                        map[iterationCheckKey]iterationCheck
}

// Project JSON-shaped YAML without first converting decimal literals through
// yaml.v3's scalar coercions. Numeric values deliberately follow Worker's finite
// JavaScript Number semantics; this does not claim arbitrary decimal precision.
func iterationYAMLValue(node *yaml.Node) (any, error) {
	invalid := errors.New("CASE_ITERATION_FLOW_UNAVAILABLE")
	switch node.Kind {
	case yaml.DocumentNode:
		if len(node.Content) == 1 {
			return iterationYAMLValue(node.Content[0])
		}
	case yaml.MappingNode:
		if node.Tag != "!!map" || len(node.Content)%2 != 0 {
			return nil, invalid
		}
		value := map[string]any{}
		for index := 0; index < len(node.Content); index += 2 {
			key := node.Content[index]
			if key.Kind != yaml.ScalarNode || key.Tag != "!!str" {
				return nil, invalid
			}
			if _, exists := value[key.Value]; exists {
				return nil, invalid
			}
			child, err := iterationYAMLValue(node.Content[index+1])
			if err != nil {
				return nil, err
			}
			value[key.Value] = child
		}
		return value, nil
	case yaml.SequenceNode:
		if node.Tag != "!!seq" {
			return nil, invalid
		}
		value := make([]any, 0, len(node.Content))
		for _, child := range node.Content {
			item, err := iterationYAMLValue(child)
			if err != nil {
				return nil, err
			}
			value = append(value, item)
		}
		return value, nil
	case yaml.ScalarNode:
		switch node.Tag {
		case "!!str":
			return node.Value, nil
		case "!!null":
			if node.Value == "" || node.Value == "~" || node.Value == "null" || node.Value == "Null" || node.Value == "NULL" {
				return nil, nil
			}
		case "!!bool":
			switch node.Value {
			case "true", "True", "TRUE":
				return true, nil
			case "false", "False", "FALSE":
				return false, nil
			}
		case "!!int", "!!float":
			if node.Tag == "!!int" && strings.ContainsAny(node.Value, ".eE") {
				return nil, invalid
			}
			// JSON's complete-number grammar rejects legacy octal, hex,
			// underscores, .inf/.nan and partial numeric prefixes.
			decoder := json.NewDecoder(strings.NewReader(node.Value))
			decoder.UseNumber()
			var number json.Number
			var extra any
			if decoder.Decode(&number) != nil || decoder.Decode(&extra) != io.EOF {
				return nil, invalid
			}
			value, err := number.Float64()
			if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || math.Trunc(value) == value && math.Abs(value) > 9007199254740991 {
				return nil, invalid
			}
			if value == 0 {
				value = 0 // Match JavaScript JSON serialization of negative zero.
			}
			return value, nil
		}
	}
	// Aliases, timestamps, custom tags and non-JSON structures are not silently
	// guessed. A caller may still explicitly trial them with the actual compiler.
	return nil, invalid
}

// This extracts declared structure only. Worker remains the full Flow compiler;
// unknown fields are retained so they cannot disappear from a comparison.
func parseIterationFlow(source string) (iterationFlow, error) {
	invalid := errors.New("CASE_ITERATION_FLOW_UNAVAILABLE")
	decoder := yaml.NewDecoder(strings.NewReader(source))
	var document, extra yaml.Node
	if decoder.Decode(&document) != nil || decoder.Decode(&extra) != io.EOF {
		return iterationFlow{}, invalid
	}
	value, err := iterationYAMLValue(&document)
	flow, isObject := value.(map[string]any)
	if err != nil || !isObject {
		return iterationFlow{}, invalid
	}
	steps, stepsOK := flow["steps"].([]any)
	requires, requiresOK := flow["requires"].(map[string]any)
	if !stepsOK || !requiresOK || len(steps) > 1000 {
		return iterationFlow{}, invalid
	}
	inputs := map[string]any{}
	if value, present := flow["inputs"]; present {
		var ok bool
		inputs, ok = value.(map[string]any)
		if !ok {
			return iterationFlow{}, invalid
		}
	}
	environment := map[string]any{}
	for key, value := range flow {
		if key != "case" && key != "inputs" && key != "requires" && key != "steps" {
			environment[key] = value
		}
	}
	result := iterationFlow{inputs: inputs, requires: requires, environment: environment, checks: map[iterationCheckKey]iterationCheck{}}
	prefix, _ := iterationHash("vilox.case-iteration.actions", []any{})
	counts := map[string]int64{}
	for index, step := range steps {
		operation, isMap := step.(map[string]any)
		if check, present := operation["check"]; isMap && present {
			condition, ok := check.(map[string]any)
			id, hasID := condition["id"].(string)
			if len(operation) != 1 || !ok || !hasID || id == "" {
				return iterationFlow{}, invalid
			}
			counts[id]++
			result.checks[iterationCheckKey{id, counts[id]}] = iterationCheck{condition: condition, prefix: prefix, step: index}
		} else {
			prefix, err = iterationHash("vilox.case-iteration.actions", []any{prefix, step})
			if err != nil {
				return iterationFlow{}, invalid
			}
		}
	}
	return result, nil
}

func compareDraftCriteria(baseline, draft map[string]any) ([]map[string]any, error) {
	if draft["sourceKind"] != "flow" {
		return nil, errors.New("CASE_ITERATION_SOURCE_KIND_UNAVAILABLE")
	}
	beforeSource, _ := baseline["source"].(string)
	afterSource, _ := draft["source"].(string)
	before, err := parseIterationFlow(beforeSource)
	if err != nil {
		return nil, err
	}
	after, err := parseIterationFlow(afterSource)
	if err != nil {
		return nil, err
	}
	changes := []map[string]any{}
	diffMap := func(category string, old, next map[string]any) {
		keys := map[string]bool{}
		for key := range old {
			keys[key] = true
		}
		for key := range next {
			keys[key] = true
		}
		ordered := make([]string, 0, len(keys))
		for key := range keys {
			ordered = append(ordered, key)
		}
		sort.Strings(ordered)
		for _, key := range ordered {
			prior, had := old[key]
			current, has := next[key]
			if had && has && sameVerificationSnapshot(prior, current) {
				continue
			}
			operation := "modify"
			if !had {
				operation = "add"
			} else if !has {
				operation = "remove"
			}
			change := map[string]any{"category": category, "operation": operation, "id": key}
			if had {
				change["before"] = prior
			}
			if has {
				change["after"] = current
			}
			changes = append(changes, change)
		}
	}
	diffMap("input_declaration", before.inputs, after.inputs)
	diffMap("obligation", before.requires, after.requires)
	oldInputs, err := iterationObject(baseline["inputs"])
	if err != nil {
		return nil, err
	}
	nextInputs, err := iterationObject(draft["inputs"])
	if err != nil {
		return nil, err
	}
	diffMap("input_value", oldInputs, nextInputs)
	environmentStart := len(changes)
	diffMap("check_dependency", before.environment, after.environment)
	for _, change := range changes[environmentStart:] {
		change["id"] = "flow." + change["id"].(string)
		if len(before.checks) > 0 && change["operation"] == "add" {
			// A newly installed default Mock/network environment can change
			// existing checks even when their own declarations are unchanged.
			change["operation"] = "modify"
		}
	}
	oldMock, err := iterationObject(baseline["mockScopes"])
	if err != nil {
		return nil, err
	}
	nextMock, err := iterationObject(draft["mockScopes"])
	if err != nil {
		return nil, err
	}
	mockStart := len(changes)
	diffMap("check_dependency", oldMock, nextMock)
	priorNetwork, _ := before.environment["network"].(map[string]any)
	priorScope, _ := priorNetwork["scope"].(string)
	for _, change := range changes[mockStart:] {
		if change["operation"] == "add" && change["id"] == priorScope && len(before.checks) > 0 {
			// Even an incomplete old draft can already select this scope.
			// Supplying it changes the old checks' shared environment.
			change["operation"] = "modify"
		}
		change["id"] = "mockScopes." + change["id"].(string)
	}
	keys := map[iterationCheckKey]bool{}
	for key := range before.checks {
		keys[key] = true
	}
	for key := range after.checks {
		keys[key] = true
	}
	ordered := make([]iterationCheckKey, 0, len(keys))
	for key := range keys {
		ordered = append(ordered, key)
	}
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].id == ordered[j].id {
			return ordered[i].occurrence < ordered[j].occurrence
		}
		return ordered[i].id < ordered[j].id
	})
	for _, key := range ordered {
		old, had := before.checks[key]
		next, has := after.checks[key]
		if !had || !has || !sameVerificationSnapshot(old.condition, next.condition) {
			operation := "modify"
			if !had {
				operation = "add"
			} else if !has {
				operation = "remove"
			}
			change := map[string]any{"category": "check", "operation": operation, "id": key.id, "occurrence": key.occurrence}
			if had {
				change["before"] = old.condition
			}
			if has {
				change["after"] = next.condition
			}
			changes = append(changes, change)
		}
		if had && has && old.prefix != next.prefix {
			changes = append(changes, map[string]any{"category": "check_position", "operation": "modify", "id": key.id, "occurrence": key.occurrence,
				"before": map[string]any{"actionPrefix": old.prefix, "step": old.step}, "after": map[string]any{"actionPrefix": next.prefix, "step": next.step}})
		}
	}
	if len(changes) > maxIterationChanges {
		return nil, errors.New("CASE_ITERATION_DIFF_LIMIT")
	}
	return changes, nil
}

// Canonical validation applies to the complete stored object before the smaller
// collection projection is decoded. DecodeJSON alone allows unknown fields.
func validateCollectionDraft(snapshot map[string]any) error {
	if snapshot["sourceRefs"] == nil || snapshot["knowledgeRoots"] == nil {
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
