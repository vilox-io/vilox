package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
)

// NetworkFlowChange addresses one accepted flow publication. The cursor moves
// past unrelated events too, so an idle attempt never rescans another run's tail.
type NetworkFlowChange struct {
	Sequence        int64
	StartedSequence int64
	Order           int64
	Body            json.RawMessage
}

func (s *Store) NetworkRuleApplications(ctx context.Context, workspace, binding string) ([]json.RawMessage, error) {
	rows, err := s.reader(ctx).QueryContext(ctx, `SELECT body FROM docs WHERE kind='network_rule_application' AND workspace=? AND json_extract(body,'$.bindingId')=? ORDER BY created,id`, workspace, binding)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []json.RawMessage{}
	for rows.Next() {
		var body json.RawMessage
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		result = append(result, body)
	}
	return result, rows.Err()
}

func (s *Store) NetworkFlowChanges(ctx context.Context, workspace, binding string, after int64, limit int) ([]NetworkFlowChange, int64, bool, error) {
	sequence, err := s.Seq(ctx)
	if err != nil {
		return nil, after, false, err
	}
	high, err := strconv.ParseInt(sequence, 10, 64)
	if err != nil {
		return nil, after, false, err
	}
	var rows *sql.Rows
	if after == 0 {
		rows, err = s.reader(ctx).QueryContext(ctx, `SELECT MAX(e.seq),MIN(e.seq),i.seq,d.body FROM network_index i
 JOIN events e ON e.workspace=i.workspace AND e.kind='flow.updated' AND e.subject=i.id AND e.seq<=?
 JOIN docs d ON d.kind='flow' AND d.id=i.id AND d.workspace=i.workspace
 WHERE i.kind='flow' AND i.workspace=? AND i.binding_id=? GROUP BY i.id ORDER BY MAX(e.seq) LIMIT ?`, high, workspace, binding, limit+1)
	} else {
		rows, err = s.reader(ctx).QueryContext(ctx, `WITH changed AS MATERIALIZED (
 SELECT subject,MAX(seq) AS seq FROM events WHERE workspace=? AND kind='flow.updated' AND seq>? AND seq<=? GROUP BY subject
 ) SELECT e.seq,(SELECT MIN(start.seq) FROM events start WHERE start.workspace=i.workspace AND start.kind='flow.updated' AND start.subject=i.id),i.seq,d.body FROM changed e
 JOIN network_index i ON i.kind='flow' AND i.workspace=? AND i.id=e.subject AND i.binding_id=?
 JOIN docs d ON d.kind='flow' AND d.id=i.id AND d.workspace=i.workspace
 ORDER BY e.seq LIMIT ?`, workspace, after, high, workspace, binding, limit+1)
	}
	if err != nil {
		return nil, after, false, err
	}
	defer rows.Close()
	changes := []NetworkFlowChange{}
	for rows.Next() {
		var change NetworkFlowChange
		if err := rows.Scan(&change.Sequence, &change.StartedSequence, &change.Order, &change.Body); err != nil {
			return nil, after, false, err
		}
		if len(changes) == limit {
			return changes, changes[len(changes)-1].Sequence, true, nil
		}
		changes = append(changes, change)
	}
	return changes, high, false, rows.Err()
}
