package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/vilox-io/vilox-device/providers"
	"github.com/vilox-io/vilox/engine/internal/layout"
)

func layoutFactsJSON(facts layout.Facts) []byte {
	encoded, _ := json.Marshal(facts)
	return encoded
}

func layoutSnapshotEvidenceJSON(node *layout.SnapshotNode) []byte {
	if node == nil {
		return nil
	}
	encoded, _ := json.Marshal(node)
	return encoded
}

func (o *Orchestrator) checkLayout(ctx context.Context, c *cellRun, params map[string]any) stepOutcome {
	id := getString(params, "obligationId")
	request, err := layout.DecodeRequest(params)
	assertionExpected, _ := json.Marshal(params)
	assertion := rundirAssertion(id, "layout", json.RawMessage(assertionExpected), "")
	target := operationTarget("check.layout", params)
	if err != nil || id == "" {
		if err == nil {
			err = errors.New("LAYOUT_PARAMETERS_INVALID:obligationId")
		}
		assertion.Actual = err.Error()
		return stepOutcome{Target: target, Assertion: assertion, Err: err}
	}
	// One frame feeds the deterministic check and the step evidence archive,
	// matching check.ui: success and failure both record this exact capture.
	observation, raw, err := c.observeUIFrame(ctx, providers.CaptureOptions{})
	if err != nil {
		err = fmt.Errorf("LAYOUT_OBSERVATION_UNAVAILABLE:%v", err)
		assertion.Actual = err.Error()
		return stepOutcome{Target: target, Assertion: assertion, Err: err}
	}
	var evaluation layout.Evaluation
	if len(request.Rules) != 0 {
		evaluation = layout.EvaluateRules(observation, request)
	} else {
		expectedRaw := request.Snapshot
		if request.ExpectedSnapshotPath != "" {
			var readErr error
			expectedRaw, readErr = readLayoutSnapshotFile(c, request.ExpectedSnapshotPath)
			if readErr != nil {
				evaluation = layout.UnavailableSnapshot(observation, request.CoordinateSpace, readErr)
			} else {
				evaluation = layout.EvaluateSnapshot(observation, request, expectedRaw)
			}
		} else {
			evaluation = layout.EvaluateSnapshot(observation, request, expectedRaw)
		}
	}
	if c != nil && c.device.Platform != "" {
		evaluation.Facts.RenderProfile = profileFromObservation(string(c.device.Platform), observation.Viewport, nil).key()
	}
	factsJSON := layoutFactsJSON(evaluation.Facts)
	assertion.Actual = string(factsJSON)
	evidenceRefs := []string{}
	if c != nil && c.o != nil && c.o.Evidence != nil {
		if item, putErr := c.putEvidence("layout-facts", factsJSON); putErr == nil {
			evidenceRefs = append(evidenceRefs, item.EvidenceID)
			evaluation.Facts.ObservationFacts = map[string]any{"factsEvidenceId": item.EvidenceID}
		}
		if evaluation.Facts.ActualSnapshot != nil {
			if body := layoutSnapshotEvidenceJSON(evaluation.Facts.ActualSnapshot); len(body) != 0 {
				if item, putErr := c.putEvidence("layout-snapshot", body); putErr == nil {
					evidenceRefs = append(evidenceRefs, item.EvidenceID)
				}
			}
		}
		if evaluation.Facts.ObservationFacts != nil {
			factsJSON = layoutFactsJSON(evaluation.Facts)
			assertion.Actual = string(factsJSON)
		}
	}
	if evaluation.Err != nil {
		result := typedCheckResult(c, id, "layout", "deterministic", "logical-tree", "fail")
		result.Message = evaluation.Err.Error()
		result.EvidenceRefs = evidenceRefs
		return stepOutcome{Target: target, Assertion: assertion, RawObservation: &raw, Err: failedCheckResultError{err: evaluation.Err, result: result}}
	}
	result := typedCheckResult(c, id, "layout", "deterministic", "logical-tree", "pass")
	result.EvidenceRefs = evidenceRefs
	return stepOutcome{Value: result, Target: target, Assertion: assertion, RawObservation: &raw}
}

func readLayoutSnapshotFile(c *cellRun, name string) ([]byte, error) {
	if c == nil || strings.TrimSpace(name) == "" {
		return nil, errors.New("LAYOUT_SNAPSHOT_PATH_INVALID")
	}
	candidates := []string{}
	if relative, err := workspacePath(c.inputsRoot, name); err == nil {
		candidates = append(candidates, filepath.Join(c.inputsRoot, filepath.FromSlash(relative)))
		if c.casePath != "" {
			caseRelative, caseErr := workspacePath(c.inputsRoot, filepath.ToSlash(filepath.Join(filepath.Dir(c.casePath), name)))
			if caseErr == nil {
				candidates = append(candidates, filepath.Join(c.inputsRoot, filepath.FromSlash(caseRelative)))
			}
		}
	}
	if len(candidates) == 0 {
		return nil, errors.New("LAYOUT_SNAPSHOT_PATH_ESCAPES_ROOT")
	}
	var lastErr error
	for _, path := range candidates {
		body, err := os.ReadFile(path)
		if err == nil {
			return body, nil
		}
		lastErr = err
	}
	if errors.Is(lastErr, os.ErrNotExist) {
		return nil, errors.New("LAYOUT_SNAPSHOT_NOT_FOUND")
	}
	return nil, errors.New("LAYOUT_SNAPSHOT_UNAVAILABLE")
}
