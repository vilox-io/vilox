package store

import "context"

// NetworkCaptureGap reports whether an undecoded source interval overlaps
// (after, through]. Only an exact source's historical retirement at or before
// after ends its effect on a future window. Retirement within the window never
// retroactively makes that window complete. Unattributed gaps remain open.
const networkCaptureGapQuery = `SELECT EXISTS(
 SELECT 1 FROM events g
 WHERE g.workspace=? AND g.kind='network.capture_gap' AND g.subject=? AND g.seq<=?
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
 ))`

func (s *Store) NetworkCaptureGap(ctx context.Context, workspace, binding string, after, through int64) (bool, error) {
	var gap bool
	err := s.reader(ctx).QueryRowContext(ctx, networkCaptureGapQuery, workspace, binding, through, after).Scan(&gap)
	return gap, err
}
