package api

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/orchestrator"
)

func (s *Server) caseBaselineOperation(ctx context.Context, r contracts.APIRequest, attempt int) (any, error) {
	x := r.Params
	action := strings.ToLower(strings.TrimSpace(str(x, "action")))
	if action == "" {
		action = "capture"
	}
	switch action {
	case "capture":
		rawStep, exists := x["step"]
		if !exists {
			return nil, errors.New("CASE_BASELINE_STEP_REQUIRED")
		}
		step, err := decodeParams[int](rawStep)
		if err != nil {
			return nil, errors.New("CASE_BASELINE_STEP_INVALID")
		}
		opts := orchestrator.BaselineCaptureOptions{BaselineRef: str(x, "baseline")}
		if raw, exists := x["requireStable"]; exists && raw != nil {
			decoded, decodeErr := decodeParams[bool](raw)
			if decodeErr != nil {
				return nil, errors.New("BASELINE_REQUIRE_STABLE_INVALID")
			}
			opts.RequireStable = &decoded
		}
		if raw, exists := x["maxDiffRatio"]; exists && raw != nil {
			decoded, decodeErr := decodeParams[float64](raw)
			if decodeErr != nil {
				return nil, errors.New("BASELINE_MAX_DIFF_RATIO_INVALID")
			}
			opts.MaxDiffRatio = &decoded
		}
		opts.SecondRunID = str(x, "secondRunId")
		if raw, exists := x["secondAttempt"]; exists && raw != nil {
			decoded, decodeErr := decodeParams[int](raw)
			if decodeErr != nil || decoded < 1 {
				return nil, errors.New("CASE_BASELINE_ATTEMPT_INVALID")
			}
			opts.SecondAttempt = decoded
		}
		if target := object(x, "target"); len(target) != 0 {
			if selector, ok := target["selector"]; ok {
				raw, marshalErr := json.Marshal(selector)
				if marshalErr != nil {
					return nil, errors.New("VISUAL_TARGET_INVALID")
				}
				opts.Selector = raw
			}
			if expand, ok := target["expand"]; ok {
				decoded, decodeErr := decodeParams[[]float64](expand)
				if decodeErr != nil {
					return nil, errors.New("VISUAL_TARGET_EXPAND_INVALID")
				}
				opts.Expand = decoded
			}
		}
		candidate, err := s.Orchestrator.CaptureCaseBaseline(
			ctx, r.WorkspaceID, str(x, "path"), str(x, "runId"), str(x, "cellId"), attempt, step, opts,
		)
		if err != nil {
			return nil, err
		}
		manifestPath := candidate.ManifestPath()
		return map[string]any{
			"file":        manifestPath,
			"candidateId": candidate.CandidateID,
			"status":      "candidate",
			"manifest":    manifestPath,
			"profileKey":  candidate.ProfileKey,
			"profile":     candidate.Profile,
			"sha256":      candidate.SHA256,
			"source":      candidate.Source,
		}, nil
	case "list":
		entries, err := s.Orchestrator.ListCaseBaselines(ctx, r.WorkspaceID, str(x, "path"))
		if err != nil {
			return nil, err
		}
		if entries == nil {
			entries = []orchestrator.BaselineCandidateListEntry{}
		}
		return map[string]any{"candidates": entries, "action": "list"}, nil
	case "approve":
		candidateID := str(x, "candidateId")
		replace := boolean(x, "replace")
		if rawReplace, exists := x["replace"]; exists && rawReplace != nil {
			decoded, err := decodeParams[bool](rawReplace)
			if err != nil {
				return nil, errors.New("CASE_BASELINE_REPLACE_INVALID")
			}
			replace = decoded
		}
		targetRef := str(x, "baseline")
		candidate, err := s.Orchestrator.ApproveCaseBaseline(ctx, r.WorkspaceID, str(x, "path"), candidateID, replace, targetRef)
		if err != nil {
			return nil, err
		}
		result := map[string]any{
			"candidateId":     candidate.CandidateID,
			"sourceCandidate": candidate.SourceCandidate,
			"status":          candidate.Status,
			"approvedAt":      candidate.ApprovedAt,
			"profileKey":      candidate.ProfileKey,
			"manifest":        candidate.ManifestPath(),
		}
		if candidate.Published != nil {
			result["manifestPath"] = candidate.Published.ManifestPath
			result["imagePath"] = candidate.Published.ImagePath
			result["variant"] = candidate.Published.Variant
			result["file"] = candidate.Published.ManifestPath
			if candidate.Published.Replaced {
				result["replaced"] = true
				result["replacedBackup"] = candidate.Published.ReplacedBackup
			}
		}
		return result, nil
	case "reject":
		candidateID := str(x, "candidateId")
		candidate, err := s.Orchestrator.RejectCaseBaseline(ctx, r.WorkspaceID, str(x, "path"), candidateID, str(x, "reason"))
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"candidateId": candidate.CandidateID,
			"status":      candidate.Status,
			"rejectedAt":  candidate.RejectedAt,
			"file":        candidate.ManifestPath(),
		}, nil
	default:
		return nil, errors.New("CASE_BASELINE_ACTION_UNSUPPORTED:" + action)
	}
}
