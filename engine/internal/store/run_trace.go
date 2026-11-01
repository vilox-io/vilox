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
	where := ""
	args := []any{workspace, run, attempt}
	join := "inputs i JOIN docs d ON d.kind='input' AND d.id=i.id AND d.workspace=?1"
	if after != "" {
		var created string
		query := runTraceScopeSQL + " SELECT d.created FROM " + join + " WHERE i.id=?4"
		if err := s.reader(ctx).QueryRowContext(ctx, query, append(append([]any{}, args...), after)...).Scan(&created); err != nil {
			return nil, false, errors.New("TRACE_CURSOR_INVALID")
		}
		where = " WHERE d.created>?4 OR (d.created=?4 AND i.id>?5)"
		args = append(args, created, after)
	}
	args = append(args, limit+1)
	rows, err := s.reader(ctx).QueryContext(ctx, runTraceScopeSQL+" SELECT i.body FROM "+join+where+" ORDER BY d.created,i.id LIMIT ?", args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	inputs := []contracts.NativeInput{}
	for rows.Next() {
		var raw json.RawMessage
		if err := rows.Scan(&raw); err != nil {
			return nil, false, err
		}
		if len(inputs) == limit {
			return inputs, true, nil
		}
		var input contracts.NativeInput
		if err := contracts.DecodeJSON(raw, &input); err != nil {
			return nil, false, err
		}
		if input.OwnerID != run || attempt != "" && input.AttemptID != attempt {
			return nil, false, errors.New("TRACE_INPUT_SCOPE_MISMATCH")
		}
		inputs = append(inputs, input)
	}
	return inputs, false, rows.Err()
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
