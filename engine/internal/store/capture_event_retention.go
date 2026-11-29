package store

import (
	"context"
)

// Capture-event rows are the create-only journal mirror for one capture. Their
// only readers are the journal-import dedup check and the recording-inventory
// consistency proof, both of which run only while that capture is active or
// being finalized. Once the owning capture reaches a terminal closed/removed
// state, the original events have no consumer: they are not evidence items,
// they carry no expiry, and unknown-input reconciliation never reads them.
// Without a lifecycle end they accumulate without bound, which is what filled
// the single store file. This sweep is that lifecycle end.
//
// The sweep never touches events of a capture that is not terminal. Selection
// and deletion key on the capture document's own terminal state, so an active,
// draining, or otherwise unresolved capture keeps every one of its events.

// closedCaptureEventKinds maps each capture document kind to the event kind
// holding its journal mirror. The event id always begins with the owning
// capture's id followed by a colon, so a capture id identifies exactly its own
// events and never another capture's.
var closedCaptureEventKinds = []struct {
	captureKind string
	eventKind   string
}{
	{"host_capture", "host_capture_event"},
	{"harmony_capture", "harmony_capture_event"},
	{"ios_packet_capture", "ios_packet_capture_event"},
	{"android_capture", "android_capture_event"},
	{"ios_simulator_capture", "ios_simulator_capture_event"},
}

// SweepClosedCaptureEvents removes journal events of captures that have reached
// a terminal closed/removed state. It scans a bounded page of capture documents
// on the read connection, then deletes only the matching events on the writer
// in bounded batches. The returned cursor is the last capture id examined;
// passing it back on the next tick advances the scan, and an empty cursor
// restarts from the beginning. A large backlog drains incrementally across
// ticks without one long write blocking normal capture writes.
func (s *Store) SweepClosedCaptureEvents(ctx context.Context, afterID string, captureScanLimit, deleteLimit int) (nextID string, deleted int, result error) {
	if captureScanLimit < 1 || deleteLimit < 1 {
		return afterID, 0, nil
	}
	defer func() { result = s.writeResult(ctx, result) }()
	nextID = afterID
	for _, kinds := range closedCaptureEventKinds {
		rows, err := s.readDB.QueryContext(ctx, `
			SELECT id, json_extract(body,'$.State') FROM docs
			WHERE kind=? AND id>? ORDER BY id LIMIT ?`, kinds.captureKind, nextID, captureScanLimit)
		if err != nil {
			return nextID, deleted, err
		}
		terminal := make([]string, 0, captureScanLimit)
		for rows.Next() {
			var id, state string
			if err := rows.Scan(&id, &state); err != nil {
				rows.Close()
				return nextID, deleted, err
			}
			nextID = id
			if state == "closed" || state == "removed" {
				terminal = append(terminal, id)
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nextID, deleted, err
		}
		rows.Close()

		for _, captureID := range terminal {
			if deleted >= deleteLimit {
				return nextID, deleted, nil
			}
			// Delete only events whose id begins with this exact terminal
			// capture's prefix. The trailing colon binds the match to this
			// capture, never a capture whose id merely shares a prefix.
			res, err := s.DB.ExecContext(ctx, `
				DELETE FROM docs WHERE kind=? AND id IN (
					SELECT id FROM docs WHERE kind=? AND substr(id,1,?)=? LIMIT ?
				)`, kinds.eventKind, kinds.eventKind, len(captureID)+1, captureID+":", deleteLimit-deleted)
			if err != nil {
				return nextID, deleted, err
			}
			if n, err := res.RowsAffected(); err == nil {
				deleted += int(n)
			}
		}
	}
	return nextID, deleted, nil
}
