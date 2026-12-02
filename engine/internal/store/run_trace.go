package store

import (
	"context"
	"encoding/json"
	"errors"

	"dev.vilox/engine/internal/contracts"
)

// TraceInputPage reads current input facts in stable admission-document order.
// Updates retain their original position. The caller's read snapshot supplies
// asOf; this never presents a current settlement as a historical event payload.
func (s *Store) TraceInputPage(ctx context.Context, workspace, run, attempt, after string, limit int) ([]contracts.NativeInput, bool, error) {
	if workspace == "" || run == "" || limit < 1 || limit > 100 {
		return nil, false, errors.New("STUDIO_PAGE_INVALID")
	}
	attempts, err := s.runTraceAttempts(ctx, workspace, run, attempt)
	if err != nil {
		return nil, false, err
	}
	holds, err := s.runTraceHolds(workspace, run, attempt, attempts)
	if err != nil {
		return nil, false, err
	}
	inputs, err := s.runTraceInputs(workspace, run, attempt, attempts, holds)
	if err != nil {
		return nil, false, err
	}
	start := 0
	if after != "" {
		start = -1
		for index, input := range inputs {
			if input.InputID == after {
				start = index + 1
				break
			}
		}
		if start < 0 {
			return nil, false, errors.New("TRACE_CURSOR_INVALID")
		}
	}
	end := len(inputs)
	more := len(inputs)-start > limit
	if more {
		end = start + limit
	}
	return append([]contracts.NativeInput{}, inputs[start:end]...), more, nil
}

// EvidenceAfterInputs uses explicit producer linkage, never a temporal join.
func (s *Store) EvidenceAfterInputs(ctx context.Context, workspace string, ids []string) (map[string][]contracts.EvidenceItem, error) {
	encoded, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := s.reader(ctx).QueryContext(ctx, `SELECT body FROM docs WHERE kind='evidence' AND workspace=? AND json_extract(body,'$.afterInput') IN (SELECT value FROM json_each(?)) ORDER BY created,id`, workspace, string(encoded))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[string][]contracts.EvidenceItem{}
	for rows.Next() {
		var raw json.RawMessage
		var item contracts.EvidenceItem
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err := contracts.DecodeJSON(raw, &item); err != nil {
			return nil, err
		}
		result[item.AfterInput] = append(result[item.AfterInput], item)
	}
	return result, rows.Err()
}
