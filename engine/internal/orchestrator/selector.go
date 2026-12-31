package orchestrator

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/vilox-io/vilox/engine/contracts"
	uiselect "github.com/vilox-io/vilox/engine/internal/selector"
)

// resolveSelectors answers queries against one observation captured earlier in
// this same cell. It never captures another frame.
func (o *Orchestrator) resolveSelectors(ctx context.Context, c *cellRun, params map[string]any) stepOutcome {
	raw, err := json.Marshal(params)
	if err != nil {
		return stepOutcome{Err: errors.New("SELECTOR_QUERIES_INVALID")}
	}
	var request contracts.AttemptResolveParams
	if err := json.Unmarshal(raw, &request); err != nil || contracts.Validate("AttemptResolveParams", params) != nil {
		return stepOutcome{Err: errors.New("SELECTOR_QUERIES_INVALID")}
	}
	observation, err := c.storedObservation(request.ObservationID)
	if err != nil {
		return stepOutcome{Err: err}
	}
	seen := map[string]bool{}
	result := contracts.AttemptResolveResult{ObservationID: observation.ObsID, Results: []contracts.SelectorQueryResult{}}
	for _, query := range request.Queries {
		if err := ctx.Err(); err != nil {
			return stepOutcome{Err: err}
		}
		if seen[query.QueryID] {
			return stepOutcome{Err: errors.New("SELECTOR_QUERY_ID_DUPLICATE")}
		}
		seen[query.QueryID] = true
		resolved, err := uiselect.Resolve(observation, query.Selector)
		if err != nil {
			return stepOutcome{Err: err}
		}
		item := contracts.SelectorQueryResult{QueryID: query.QueryID, NodeIDs: []string{}, Complete: resolved.Complete, UnavailableReasons: resolved.UnavailableReasons}
		for _, node := range resolved.Nodes {
			item.NodeIDs = append(item.NodeIDs, node.NodeID)
		}
		result.Results = append(result.Results, item)
	}
	return stepOutcome{Value: result}
}
