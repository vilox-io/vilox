package store

import (
	"encoding/json"
	"errors"
	"sort"
	"time"

	"dev.vilox/engine/internal/contracts"
)

// Closure documents describe live resources of this Engine process. They never
// outlive a process and therefore never enter the durable docs table.
type closureRow struct {
	workspace string
	body      json.RawMessage
	revision  int64
	created   string
}

type closureRecord struct {
	ID string
	closureRow
}

// closureTxn holds the pending closure changes of one SQL transaction. The
// map is applied only after that transaction commits; a rollback discards it.
type closureTxn struct {
	s       *Store
	changes map[string]*closureRow
}

func (s *Store) beginClosures() *closureTxn {
	s.closureMu.Lock()
	return &closureTxn{s: s, changes: map[string]*closureRow{}}
}

func (t *closureTxn) done() { t.s.closureMu.Unlock() }

func (t *closureTxn) commit() {
	for id, row := range t.changes {
		if row == nil {
			delete(t.s.closures, id)
			continue
		}
		t.s.closures[id] = *row
	}
}

// mark and restore delimit a SAVEPOINT. Rows are immutable once stored, so a
// shallow copy of the pending map is enough.
func (t *closureTxn) mark() map[string]*closureRow {
	copied := make(map[string]*closureRow, len(t.changes))
	for id, row := range t.changes {
		copied[id] = row
	}
	return copied
}

func (t *closureTxn) restore(m map[string]*closureRow) { t.changes = m }

// lookup runs with closureMu held by the transaction.
func (t *closureTxn) lookup(id string) (closureRow, bool) {
	if row, ok := t.changes[id]; ok {
		if row == nil {
			return closureRow{}, false
		}
		return *row, true
	}
	row, ok := t.s.closures[id]
	return row, ok
}

func (t *closureTxn) write(d Doc) error {
	if d.ReadOnly || d.OwnerGuard != nil {
		if d.ReadOnly && (d.Expected == nil && d.Check == nil || d.CreateOnly || d.Value != nil || d.Delete) {
			return errors.New("read-only guard requires an expected revision or condition and no mutation")
		}
		row, ok := t.lookup(d.ID)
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
		row, ok := t.lookup(d.ID)
		if !ok || row.workspace != d.Workspace || row.revision != *d.Expected {
			return ErrConflict
		}
		t.changes[d.ID] = nil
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
		if _, ok := t.lookup(d.ID); ok {
			return ErrConflict
		}
		t.changes[d.ID] = &closureRow{workspace: d.Workspace, body: body, revision: 1, created: time.Now().UTC().Format(documentTimeFormat)}
		return nil
	}
	current, ok := t.lookup(d.ID)
	if d.Expected != nil {
		if !ok || current.workspace != d.Workspace || current.revision != *d.Expected {
			return ErrConflict
		}
		next := current
		next.body, next.revision = body, current.revision+1
		t.changes[d.ID] = &next
		return nil
	}
	if !ok {
		t.changes[d.ID] = &closureRow{workspace: d.Workspace, body: body, revision: 1, created: time.Now().UTC().Format(documentTimeFormat)}
		return nil
	}
	if current.workspace != d.Workspace {
		return ErrConflict
	}
	next := current
	next.body, next.revision = body, current.revision+1
	t.changes[d.ID] = &next
	return nil
}

// all overlays pending changes on the committed map. closureMu is held.
func (t *closureTxn) all() []closureRecord {
	rows := make([]closureRecord, 0, len(t.s.closures)+len(t.changes))
	for id, row := range t.s.closures {
		if pending, ok := t.changes[id]; ok {
			if pending == nil {
				continue
			}
			row = *pending
		}
		rows = append(rows, closureRecord{ID: id, closureRow: row})
	}
	for id, row := range t.changes {
		if row == nil {
			continue
		}
		if _, ok := t.s.closures[id]; ok {
			continue
		}
		rows = append(rows, closureRecord{ID: id, closureRow: *row})
	}
	return rows
}

func (t *closureTxn) active(workspace string) []closureRecord {
	return activeClosureRecords(t.all(), workspace)
}

func (s *Store) getClosure(id, workspace string, checkWorkspace bool, out any) (int64, error) {
	s.closureMu.RLock()
	row, ok := s.closures[id]
	s.closureMu.RUnlock()
	if !ok || checkWorkspace && row.workspace != workspace {
		return 0, ErrNotFound
	}
	return row.revision, contracts.DecodeJSON(row.body, out)
}

func (s *Store) listClosures(workspace string, owners []string) []json.RawMessage {
	s.closureMu.RLock()
	rows := make([]closureRecord, 0, len(s.closures))
	for id, row := range s.closures {
		if workspace != "" && row.workspace != workspace {
			continue
		}
		if len(owners) > 0 && !closureOwnedBy(row.body, owners) {
			continue
		}
		rows = append(rows, closureRecord{ID: id, closureRow: row})
	}
	s.closureMu.RUnlock()
	sortClosureRecords(rows)
	out := make([]json.RawMessage, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.body)
	}
	return out
}

func (s *Store) activeClosures(workspace string) []closureRecord {
	s.closureMu.RLock()
	rows := make([]closureRecord, 0, len(s.closures))
	for id, row := range s.closures {
		rows = append(rows, closureRecord{ID: id, closureRow: row})
	}
	s.closureMu.RUnlock()
	return activeClosureRecords(rows, workspace)
}

// closureTraceSubjects is the in-memory replacement for run_trace_events'
// former closure index lookup. Only a closure whose body repeats its own
// document ID is a trace subject, matching the durable SQL predicate.
func (s *Store) closureTraceSubjects(workspace string) (string, error) {
	s.closureMu.RLock()
	subjects := []map[string]string{}
	for id, row := range s.closures {
		if row.workspace != workspace {
			continue
		}
		body := decodeClosureBody(row.body)
		if body.ResourceID != id {
			continue
		}
		subjects = append(subjects, map[string]string{"id": id, "scope": body.OwnerScope, "owner": body.OwnerID})
	}
	s.closureMu.RUnlock()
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
