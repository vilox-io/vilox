package store

import (
	"context"
	"database/sql"
	"encoding/json"
)

const networkRuleReportSchema = `
CREATE INDEX IF NOT EXISTS events_rule_snapshot_binding ON events(workspace,json_extract(body,'$.bindingId'),seq) WHERE kind='network.attempt_rules_changed';`

func (s *Store) installNetworkRuleReportIndexes(ctx context.Context) error {
	_, err := s.DB.ExecContext(ctx, networkRuleReportSchema)
	return err
}

type NetworkRuleSnapshotRecord struct {
	Version     string
	Sequence    int64
	Body        json.RawMessage
	Publication json.RawMessage
	AttemptID   string
}

// Each immutable version and its publication event committed together. Seek
// only the requested binding; event sequence is the application/removal order,
// independently of timestamp ties, clock changes, or random version IDs.
const networkRuleSnapshotRecordsQuery = `SELECT json_extract(e.body,'$.version'),d.body,e.seq,e.subject,e.body
FROM events e INDEXED BY events_rule_snapshot_binding
LEFT JOIN docs d ON d.kind='network_attempt_rule_snapshot' AND d.id=json_extract(e.body,'$.version') AND d.workspace=e.workspace
WHERE e.kind='network.attempt_rules_changed' AND e.workspace=? AND json_extract(e.body,'$.bindingId')=?
ORDER BY e.seq`

func (s *Store) NetworkRuleSnapshotRecords(ctx context.Context, workspace, binding string) ([]NetworkRuleSnapshotRecord, error) {
	rows, err := s.reader(ctx).QueryContext(ctx, networkRuleSnapshotRecordsQuery, workspace, binding)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []NetworkRuleSnapshotRecord{}
	seen := map[string]bool{}
	for rows.Next() {
		var record NetworkRuleSnapshotRecord
		var body []byte
		var sequence sql.NullInt64
		var attempt, version sql.NullString
		if err := rows.Scan(&version, &body, &sequence, &attempt, &record.Publication); err != nil {
			return nil, err
		}
		if !sequence.Valid || sequence.Int64 < 1 || !attempt.Valid || attempt.String == "" || !version.Valid || version.String == "" || len(body) == 0 || seen[version.String] {
			return nil, ErrConflict
		}
		record.Body = body
		record.Version, record.Sequence, record.AttemptID = version.String, sequence.Int64, attempt.String
		seen[record.Version] = true
		result = append(result, record)
	}
	return result, rows.Err()
}
