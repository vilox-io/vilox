package store

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
)

// memoryDoc is one process-scoped document with the ordering and revision keys
// that SQL reads used to expose.
type memoryDoc struct {
	ID        string
	Workspace string
	Body      json.RawMessage
	Revision  int64
	Created   string
}

// memoryDocuments snapshots one memory kind ordered by created,id. A non-nil
// txn is the active Batch transaction; its caller already holds memoryMu.
func (s *Store) memoryDocuments(txn *memoryTxn, kind, workspace string) []memoryDoc {
	var rows []closureRecord
	if txn != nil {
		rows = txn.all()
	} else {
		s.memoryMu.RLock()
		rows = make([]closureRecord, 0, len(s.memory))
		for _, row := range s.memory {
			rows = append(rows, closureRecord{ID: row.id, memoryRow: row})
		}
		s.memoryMu.RUnlock()
	}
	out := make([]memoryDoc, 0, len(rows))
	for _, row := range rows {
		if row.kind != kind || workspace != "" && row.workspace != workspace {
			continue
		}
		out = append(out, memoryDoc{ID: row.id, Workspace: row.workspace, Body: row.body, Revision: row.revision, Created: row.created})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Created != out[j].Created {
			return out[i].Created < out[j].Created
		}
		return out[i].ID < out[j].ID
	})
	return out
}

type inputMemoryFields struct {
	OwnerID    string          `json:"ownerId"`
	DeviceID   string          `json:"deviceId"`
	SessionID  string          `json:"sessionId"`
	Operation  string          `json:"operation"`
	Settlement string          `json:"settlement"`
	HoldID     string          `json:"holdId"`
	Payload    json.RawMessage `json:"payload"`
}

func decodeInputMemory(body json.RawMessage) inputMemoryFields {
	var fields inputMemoryFields
	_ = json.Unmarshal(body, &fields)
	return fields
}

type InputState struct {
	Revision   int64
	AfterInput string
	Pending    bool
}

// InputState summarizes the process-scoped inputs of one owner/device. Callers
// use Revision as a change token (struct equality and observedInputHash), so it
// is the sum of the input row revisions plus their count. Rows are ordered by
// created,id and the last match is the most recent input.
func (s *Store) InputState(ctx context.Context, owner, device string) (InputState, error) {
	var state InputState
	if owner == "" || device == "" {
		return state, errors.New("INPUT_STATE_SCOPE_REQUIRED")
	}
	for _, doc := range s.memoryDocuments(nil, "input", "") {
		fields := decodeInputMemory(doc.Body)
		if fields.OwnerID != owner || fields.DeviceID != device {
			continue
		}
		state.Revision += doc.Revision + 1
		if fields.Settlement == "running" {
			state.Pending = true
		}
		state.AfterInput = doc.ID
	}
	return state, nil
}

// SessionInputs lists input bodies for one workspace/device/session in
// created,id order.
func (s *Store) SessionInputs(ctx context.Context, workspace, device, session string) ([]json.RawMessage, error) {
	result := []json.RawMessage{}
	for _, doc := range s.memoryDocuments(nil, "input", "") {
		if doc.Workspace != workspace {
			continue
		}
		fields := decodeInputMemory(doc.Body)
		if fields.DeviceID != device || fields.SessionID != session {
			continue
		}
		result = append(result, doc.Body)
	}
	return result, nil
}
