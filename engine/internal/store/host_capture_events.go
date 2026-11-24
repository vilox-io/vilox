package store

import (
	"context"
	"encoding/json"
	"errors"
)

// VerifyHostCaptureEventPage compares the original events with their
// independent, create-only documents. Both are serialized from the same
// event data map when the journal page is imported.
func (s *Store) VerifyHostCaptureEventPage(ctx context.Context, workspace string, events map[string]map[string]any) error {
	if len(events) == 0 {
		return nil
	}
	expected, err := json.Marshal(events)
	if err != nil {
		return err
	}
	var changed bool
	err = s.reader(ctx).QueryRowContext(ctx, `SELECT EXISTS (
 SELECT 1 FROM json_each(?) AS expected
 LEFT JOIN docs ON docs.kind='host_capture_event' AND docs.id=expected.key AND docs.workspace=?
 WHERE docs.body IS NULL OR CAST(docs.body AS TEXT)<>expected.value
)`, string(expected), workspace).Scan(&changed)
	if err != nil {
		return err
	}
	if changed {
		return errors.New("HOST_CAPTURE_EVENT_CHANGED")
	}
	return nil
}
