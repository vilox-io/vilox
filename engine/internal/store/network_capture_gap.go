package store

import (
	"context"
	"encoding/json"
)

// NetworkCaptureGap reports whether an undecoded source interval overlaps
// (after, through]. Only an exact source's historical retirement at or before
// after ends its effect on a future window. Retirement within the window never
// retroactively makes that window complete. Unattributed gaps remain open.
const networkCaptureGapWhere = `g.workspace=? AND g.kind='network.capture_gap' AND g.subject=? AND g.seq<=?
 AND NOT EXISTS (
  SELECT 1 FROM events c WHERE c.workspace=g.workspace AND c.subject=g.subject
  AND c.seq>=g.seq AND c.seq<=?
  AND json_extract(g.body,'$.bindingId')=g.subject
  AND json_extract(c.body,'$.bindingId')=g.subject
  AND json_type(g.body,'$.captureSourceId')='text'
  AND json_extract(g.body,'$.captureSourceId')<>''
  AND json_type(c.body,'$.captureSourceId')='text'
  AND json_extract(c.body,'$.captureSourceId')=json_extract(g.body,'$.captureSourceId')
  AND json_type(c.body,'$.captureSourceRetired')='true'
 )`

func (s *Store) NetworkCaptureGap(ctx context.Context, workspace, binding string, after, through int64) (bool, error) {
	var gap bool
	err := s.reader(ctx).QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM events g WHERE `+networkCaptureGapWhere+`)`, workspace, binding, through, after).Scan(&gap)
	return gap, err
}

type NetworkCaptureGapEvent struct {
	Sequence int64
	Body     json.RawMessage
}

// Page the same unresolved source intervals, retaining their original facts.
// Consumers may reduce relevance to their protocol domain, never erase loss.
func (s *Store) NetworkCaptureGapPage(ctx context.Context, workspace, binding string, after, through, cursor int64) ([]NetworkCaptureGapEvent, error) {
	rows, err := s.reader(ctx).QueryContext(ctx, `SELECT g.seq,g.body FROM events g WHERE `+networkCaptureGapWhere+` AND g.seq>? ORDER BY g.seq LIMIT 100`, workspace, binding, through, after, cursor)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []NetworkCaptureGapEvent{}
	for rows.Next() {
		var event NetworkCaptureGapEvent
		if err := rows.Scan(&event.Sequence, &event.Body); err != nil {
			return nil, err
		}
		result = append(result, event)
	}
	return result, rows.Err()
}
