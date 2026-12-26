package orchestrator

import (
	"context"
	"errors"
	"math"
	"strings"

	"github.com/vilox-io/vilox/engine/internal/model"
)

func (o *Orchestrator) visionGround(ctx context.Context, c *cellRun, params map[string]any) stepOutcome {
	evidenceID := getString(params, "evidenceId")
	query := strings.TrimSpace(getString(params, "query"))
	if evidenceID == "" || query == "" || len(query) > 2000 {
		return stepOutcome{Err: errors.New("GROUNDING_PARAMETERS_INVALID")}
	}
	if !c.hasEvidence(evidenceID) {
		return stepOutcome{Err: errors.New("GROUNDING_EVIDENCE_OUT_OF_SCOPE")}
	}
	maxResults := model.MaxVisionGroundMatches
	if raw, exists := params["maxResults"]; exists {
		number, ok := raw.(float64)
		if !ok || number != math.Trunc(number) || number < 1 || number > model.MaxVisionGroundMatches {
			return stepOutcome{Err: errors.New("GROUNDING_PARAMETERS_INVALID")}
		}
		maxResults = int(number)
	}
	var region *model.NormalizedBox
	if raw, exists := params["region"]; exists && raw != nil {
		object, ok := raw.(map[string]any)
		if !ok {
			return stepOutcome{Err: errors.New("GROUNDING_PARAMETERS_INVALID")}
		}
		box := model.NormalizedBox{}
		var valid [4]bool
		for key, target := range map[string]*float64{
			"x1": &box.X1, "y1": &box.Y1, "x2": &box.X2, "y2": &box.Y2,
		} {
			number, ok := object[key].(float64)
			if !ok || math.IsNaN(number) || math.IsInf(number, 0) || number < 0 || number > 1 {
				return stepOutcome{Err: errors.New("GROUNDING_PARAMETERS_INVALID")}
			}
			*target = number
			valid[indexOfAxis(key)] = true
		}
		if !valid[0] || !valid[1] || !valid[2] || !valid[3] || box.X1 >= box.X2 || box.Y1 >= box.Y2 {
			return stepOutcome{Err: errors.New("GROUNDING_PARAMETERS_INVALID")}
		}
		region = &box
	}
	if o.Model == nil {
		return stepOutcome{Err: errors.New("MODEL_UNAVAILABLE")}
	}
	result, err := o.Model.GroundScreen(ctx, c.workspaceID, c.attemptID, evidenceID, model.VisionGroundRequest{
		Query: query, Region: region, MaxResults: maxResults,
	})
	if err != nil {
		return stepOutcome{Err: err}
	}
	matches := make([]map[string]any, 0, len(result.Matches))
	for _, match := range result.Matches {
		x1 := match.Box[0]
		y1 := match.Box[1]
		x2 := match.Box[2]
		y2 := match.Box[3]
		px1 := float64(result.Width) * x1
		py1 := float64(result.Height) * y1
		px2 := float64(result.Width) * x2
		py2 := float64(result.Height) * y2
		pointX := int(math.Round((px1 + px2) / 2))
		pointY := int(math.Round((py1 + py2) / 2))
		matches = append(matches, map[string]any{
			"label": match.Label,
			"normalized": map[string]any{
				"x1": x1, "y1": y1, "x2": x2, "y2": y2,
			},
			"pixels": map[string]any{
				"x1": int(math.Round(px1)), "y1": int(math.Round(py1)),
				"x2": int(math.Round(px2)), "y2": int(math.Round(py2)),
			},
			"point": map[string]any{"x": pointX, "y": pointY},
		})
	}
	return stepOutcome{Value: map[string]any{
		"evidenceRef": result.EvidenceRef,
		"image":       map[string]any{"width": result.Width, "height": result.Height},
		"matches":     matches,
	}, Target: "vision.ground"}
}

func (c *cellRun) hasEvidence(id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, candidate := range c.evidence {
		if candidate == id {
			return true
		}
	}
	return false
}

func indexOfAxis(key string) int {
	switch key {
	case "x1":
		return 0
	case "y1":
		return 1
	case "x2":
		return 2
	default:
		return 3
	}
}
