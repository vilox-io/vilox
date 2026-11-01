package api

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
)

func (s *Server) runTrace(ctx context.Context, r contracts.APIRequest) (any, error) {
	limit := int64(50)
	if raw, ok := r.Params["limit"]; ok {
		var valid bool
		limit, valid = contracts.JSONInteger(raw)
		if !valid || limit < 1 || limit > 100 {
			return nil, errors.New("STUDIO_PAGE_INVALID")
		}
	}
	runID, attemptID := str(r.Params, "runId"), str(r.Params, "attemptId")
	value, seq, err := s.Store.Snapshot(ctx, func(ctx context.Context) (any, error) {
		var run contracts.Run
		if _, err := s.Store.GetInWorkspace(ctx, "run", runID, r.WorkspaceID, &run); err != nil {
			return nil, err
		}
		if run.RunID != runID || run.WorkspaceID != r.WorkspaceID {
			return nil, errors.New("FORBIDDEN")
		}
		if attemptID != "" {
			var attempt contracts.Attempt
			if _, err := s.Store.GetInWorkspace(ctx, "attempt", attemptID, r.WorkspaceID, &attempt); err != nil {
				return nil, err
			}
			if attempt.RunID != runID || attempt.AttemptID != attemptID {
				return nil, errors.New("FORBIDDEN")
			}
		}
		inputs, more, err := s.Store.TraceInputPage(ctx, r.WorkspaceID, runID, attemptID, str(r.Params, "inputAfter"), int(limit))
		if err != nil {
			return nil, err
		}
		ids := make([]string, 0, len(inputs))
		for _, input := range inputs {
			ids = append(ids, input.InputID)
		}
		evidence, err := s.Store.EvidenceAfterInputs(ctx, r.WorkspaceID, ids)
		if err != nil {
			return nil, err
		}
		page := contracts.RunTracePage{RunID: runID, AttemptID: attemptID, Entries: []contracts.RunTraceEntry{}}
		for _, input := range inputs {
			items := evidence[input.InputID]
			if items == nil {
				items = []contracts.EvidenceItem{}
			}
			page.Entries = append(page.Entries, contracts.RunTraceEntry{Input: input, Evidence: items})
		}
		if more {
			page.InputNext = inputs[len(inputs)-1].InputID
		}
		asOf, err := s.Store.Seq(ctx)
		if err != nil {
			return nil, err
		}
		events, eventMore, err := s.Store.TraceEventPage(ctx, r.WorkspaceID, runID, attemptID, str(r.Params, "after"), asOf, int(limit))
		if err != nil {
			return nil, err
		}
		page.Events = events
		if eventMore {
			page.Next = events[len(events)-1].Seq
		}
		return page, nil
	})
	if err != nil {
		return nil, err
	}
	page := value.(contracts.RunTracePage)
	page.AsOf = seq
	return page, nil
}
