package store

import (
	"encoding/json"
	"errors"
	"sort"
	"time"

	"dev.vilox/engine/internal/contracts"
)

// memoryKinds are runtime documents of one Engine process. They never enter the durable docs table.
var memoryKinds = map[string]bool{"closure": true, "host_route_capture": true, "host_route_attempt": true, "host_route_run": true, "host_route_relay": true, "host_route_relay_attachment": true, "native_lifecycle_source": true, "recording_session": true, "recording_hold": true, "recording_operation": true, "network_decode_stream": true, "run_native_scope": true, "run_device_snapshot": true, "debug_checkpoint": true, "worker_process": true, "network_mock_state": true, "network_mock_generation": true}

func memoryKind(kind string) bool { return memoryKinds[kind] }

func memoryKey(kind, id string) string { return kind + "\x00" + id }

// Memory documents describe live resources of this Engine process. They never
// outlive a process and therefore never enter the durable docs table.
type memoryRow struct {
	kind      string
	id        string
	workspace string
	body      json.RawMessage
	revision  int64
	created   string
}

type closureRecord struct {
	ID string
	memoryRow
}

// memoryTxn holds the pending memory changes of one SQL transaction. The
// map is applied only after that transaction commits; a rollback discards it.
type memoryTxn struct {
	s       *Store
	changes map[string]*memoryRow
}

func (s *Store) beginMemory() *memoryTxn {
	s.memoryMu.Lock()
	return &memoryTxn{s: s, changes: map[string]*memoryRow{}}
}

func (t *memoryTxn) done() { t.s.memoryMu.Unlock() }

func (t *memoryTxn) commit() {
	for key, row := range t.changes {
		if row == nil {
			delete(t.s.memory, key)
			continue
		}
		t.s.memory[key] = *row
	}
}

// mark and restore delimit a SAVEPOINT. Rows are immutable once stored, so a
// shallow copy of the pending map is enough.
func (t *memoryTxn) mark() map[string]*memoryRow {
	copied := make(map[string]*memoryRow, len(t.changes))
	for key, row := range t.changes {
		copied[key] = row
	}
	return copied
}

func (t *memoryTxn) restore(m map[string]*memoryRow) { t.changes = m }

// lookup runs with memoryMu held by the transaction.
func (t *memoryTxn) lookup(kind, id string) (memoryRow, bool) {
	key := memoryKey(kind, id)
	if row, ok := t.changes[key]; ok {
		if row == nil {
			return memoryRow{}, false
		}
		return *row, true
	}
	row, ok := t.s.memory[key]
	return row, ok
}

func (t *memoryTxn) write(d Doc) error {
	if d.ReadOnly || d.OwnerGuard != nil {
		if d.ReadOnly && (d.Expected == nil && d.Check == nil || d.CreateOnly || d.Value != nil || d.Delete) {
			return errors.New("read-only guard requires an expected revision or condition and no mutation")
		}
		row, ok := t.lookup(d.Kind, d.ID)
		if !ok {
			return ErrConflict
		}
		if d.Expected != nil && row.revision != *d.Expected || row.workspace != d.Workspace {
			return ErrConflict
		}
		if d.Check != nil {
			if err := d.Check(row.body); err != nil {
				return &guardRejection{cause: err}
			}
		}
		if d.OwnerGuard != nil {
			if err := d.OwnerGuard.Check(row.body); err != nil {
				return &guardRejection{cause: err}
			}
		}
		if d.ReadOnly {
			return nil
		}
	}
	if d.Delete {
		if d.Expected == nil || d.CreateOnly || d.Value != nil {
			return errors.New("deletion requires an expected revision and no replacement")
		}
		row, ok := t.lookup(d.Kind, d.ID)
		if !ok || row.workspace != d.Workspace || row.revision != *d.Expected {
			return ErrConflict
		}
		t.changes[memoryKey(d.Kind, d.ID)] = nil
		return nil
	}
	body, err := json.Marshal(d.Value)
	if err != nil {
		return err
	}
	if d.CreateOnly {
		if d.Expected != nil {
			return errors.New("document cannot require creation and an existing revision")
		}
		if _, ok := t.lookup(d.Kind, d.ID); ok {
			return ErrConflict
		}
		t.changes[memoryKey(d.Kind, d.ID)] = &memoryRow{kind: d.Kind, id: d.ID, workspace: d.Workspace, body: body, revision: 1, created: time.Now().UTC().Format(documentTimeFormat)}
		return nil
	}
	current, ok := t.lookup(d.Kind, d.ID)
	if d.Expected != nil {
		if !ok || current.workspace != d.Workspace || current.revision != *d.Expected {
			return ErrConflict
		}
		next := current
		next.body, next.revision = body, current.revision+1
		t.changes[memoryKey(d.Kind, d.ID)] = &next
		return nil
	}
	if !ok {
		t.changes[memoryKey(d.Kind, d.ID)] = &memoryRow{kind: d.Kind, id: d.ID, workspace: d.Workspace, body: body, revision: 1, created: time.Now().UTC().Format(documentTimeFormat)}
		return nil
	}
	if current.workspace != d.Workspace {
		return ErrConflict
	}
	next := current
	next.body, next.revision = body, current.revision+1
	t.changes[memoryKey(d.Kind, d.ID)] = &next
	return nil
}

// all overlays pending changes on the committed map. memoryMu is held.
func (t *memoryTxn) all() []closureRecord {
	rows := make([]closureRecord, 0, len(t.s.memory)+len(t.changes))
	for key, row := range t.s.memory {
		if pending, ok := t.changes[key]; ok {
			if pending == nil {
				continue
			}
			row = *pending
		}
		rows = append(rows, closureRecord{ID: row.id, memoryRow: row})
	}
	for key, row := range t.changes {
		if row == nil {
			continue
		}
		if _, ok := t.s.memory[key]; ok {
			continue
		}
		rows = append(rows, closureRecord{ID: row.id, memoryRow: *row})
	}
	return rows
}

func (t *memoryTxn) activeClosures(workspace string) []closureRecord {
	return activeClosureRecords(t.all(), workspace)
}

func (s *Store) getMemory(kind, id, workspace string, checkWorkspace bool, out any) (int64, error) {
	s.memoryMu.RLock()
	row, ok := s.memory[memoryKey(kind, id)]
	s.memoryMu.RUnlock()
	if !ok || checkWorkspace && row.workspace != workspace {
		return 0, ErrNotFound
	}
	return row.revision, contracts.DecodeJSON(row.body, out)
}

func (s *Store) listMemory(kind, workspace string, owners []string) []json.RawMessage {
	s.memoryMu.RLock()
	rows := make([]closureRecord, 0, len(s.memory))
	for _, row := range s.memory {
		if row.kind != kind {
			continue
		}
		if workspace != "" && row.workspace != workspace {
			continue
		}
		if len(owners) > 0 && !closureOwnedBy(row.body, owners) {
			continue
		}
		rows = append(rows, closureRecord{ID: row.id, memoryRow: row})
	}
	s.memoryMu.RUnlock()
	sortClosureRecords(rows)
	out := make([]json.RawMessage, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.body)
	}
	return out
}

func (s *Store) activeClosures(workspace string) []closureRecord {
	s.memoryMu.RLock()
	rows := make([]closureRecord, 0, len(s.memory))
	for _, row := range s.memory {
		if row.kind != "closure" {
			continue
		}
		rows = append(rows, closureRecord{ID: row.id, memoryRow: row})
	}
	s.memoryMu.RUnlock()
	return activeClosureRecords(rows, workspace)
}

// closureTraceSubjects is the in-memory replacement for run_trace_events'
// former closure index lookup. Only a closure whose body repeats its own
// document ID is a trace subject, matching the durable SQL predicate.
func (s *Store) closureTraceSubjects(workspace string) (string, error) {
	s.memoryMu.RLock()
	subjects := []map[string]string{}
	for _, row := range s.memory {
		if row.kind != "closure" || row.workspace != workspace {
			continue
		}
		body := decodeClosureBody(row.body)
		if body.ResourceID != row.id {
			continue
		}
		subjects = append(subjects, map[string]string{"id": row.id, "scope": body.OwnerScope, "owner": body.OwnerID})
	}
	s.memoryMu.RUnlock()
	sort.Slice(subjects, func(i, j int) bool { return subjects[i]["id"] < subjects[j]["id"] })
	raw, err := json.Marshal(subjects)
	return string(raw), err
}

type closureBody struct {
	ResourceID string `json:"resourceId"`
	Kind       string `json:"kind"`
	OwnerScope string `json:"ownerScope"`
	OwnerID    string `json:"ownerId"`
	RunID      string `json:"runId"`
	Critical   bool   `json:"critical"`
	Status     string `json:"status"`
	ProofRef   string `json:"proofRef"`
	DeviceID   string `json:"deviceId"`
}

func decodeClosureBody(body json.RawMessage) closureBody {
	var value closureBody
	_ = json.Unmarshal(body, &value)
	return value
}

func closureActive(body json.RawMessage) bool {
	value := decodeClosureBody(body)
	return value.Critical && value.Status != "closed" && !(value.Status == "superseded" && value.ProofRef != "")
}

func closureOwnedBy(body json.RawMessage, owners []string) bool {
	owner := decodeClosureBody(body).OwnerID
	for _, candidate := range owners {
		if owner == candidate {
			return true
		}
	}
	return false
}

func activeClosureRecords(rows []closureRecord, workspace string) []closureRecord {
	active := rows[:0]
	for _, row := range rows {
		if row.kind != "closure" {
			continue
		}
		if workspace != "" && row.workspace != workspace {
			continue
		}
		if !closureActive(row.body) {
			continue
		}
		active = append(active, row)
	}
	sortClosureRecords(active)
	return active
}

func sortClosureRecords(rows []closureRecord) {
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].created != rows[j].created {
			return rows[i].created < rows[j].created
		}
		return rows[i].ID < rows[j].ID
	})
}
