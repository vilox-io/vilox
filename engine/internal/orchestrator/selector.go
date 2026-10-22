package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"errors"
)

// Read consumers need a complete answer. Unknown native facts must not become
// an empty match set, a passing negative assertion, or permission to crop.
func resolveCapturedSelector(observation contracts.Observation, selector any) ([]contracts.UINode, error) {
	resolved, err := authority.ResolveSelector(observation, selector)
	if err != nil {
		return nil, err
	}
	if !resolved.Complete {
		return nil, authority.ErrSelectorFactsUnavailable
	}
	return resolved.Nodes, nil
}

// resolveSelectors reads one already-bound attempt observation. It neither
// captures another frame nor grants permission to dispatch an input.
func (o *Orchestrator) resolveSelectors(ctx context.Context, workspace string, attempt contracts.Attempt, params map[string]any) (contracts.AttemptResolveResult, error) {
	result := contracts.AttemptResolveResult{Results: []contracts.SelectorQueryResult{}}
	if err := contracts.Validate("AttemptResolveParams", params); err != nil {
		return result, errors.New("SELECTOR_QUERIES_INVALID")
	}
	raw, err := json.Marshal(params)
	var request contracts.AttemptResolveParams
	if err != nil || json.Unmarshal(raw, &request) != nil {
		return result, errors.New("SELECTOR_QUERIES_INVALID")
	}
	observation, err := o.boundObservation(ctx, workspace, attempt, request.ObservationID)
	if err != nil {
		return result, err
	}
	seen := map[string]bool{}
	result.ObservationID = observation.ObsID
	for _, query := range request.Queries {
		if err := ctx.Err(); err != nil {
			return contracts.AttemptResolveResult{}, err
		}
		if seen[query.QueryID] {
			return contracts.AttemptResolveResult{}, errors.New("SELECTOR_QUERY_ID_DUPLICATE")
		}
		seen[query.QueryID] = true
		resolved, err := authority.ResolveSelector(observation, query.Selector)
		if err != nil {
			return contracts.AttemptResolveResult{}, err
		}
		item := contracts.SelectorQueryResult{QueryID: query.QueryID, NodeIDs: []string{}, Complete: resolved.Complete, UnavailableReasons: resolved.UnavailableReasons}
		for _, node := range resolved.Nodes {
			item.NodeIDs = append(item.NodeIDs, node.NodeID)
		}
		result.Results = append(result.Results, item)
	}
	// A concurrent admitted input, policy change or released owner invalidates
	// the whole read result. Never publish a mixed-scope partial batch.
	if err := o.Authority.CurrentObservation(ctx, workspace, attempt.HoldID, observation); err != nil {
		return contracts.AttemptResolveResult{}, err
	}
	return result, nil
}
