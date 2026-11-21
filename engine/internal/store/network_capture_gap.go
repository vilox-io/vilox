package store

import (
	"context"
	"encoding/json"
	"errors"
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

func (s *Store) NetworkInitialTLSFailure(ctx context.Context, workspace, binding, connection string, through int64) (json.RawMessage, error) {
	rows, err := s.reader(ctx).QueryContext(ctx, `SELECT body FROM events INDEXED BY network_flow_events
 WHERE workspace=? AND kind='network.capture_gap' AND subject=? AND seq<=?
 AND json_extract(body,'$.nativeConnectionId')=? AND json_extract(body,'$.reason')='transparent_http_capture_incomplete'
 AND json_type(body,'$.tlsPreapplication.initialEOF')='object' LIMIT 2`, workspace, binding, through, connection)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var body json.RawMessage
	for rows.Next() {
		if body != nil {
			return nil, errors.New("NETWORK_TLS_PREAPPLICATION_OWNER_AMBIGUOUS")
		}
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		body = raw
	}
	return body, rows.Err()
}

// NetworkInitialTLSRetirement resolves one natural native retirement for the
// same binding, connection and destination. The caller still validates the
// capture wrapper, owner, complete ClientHello bytes and relay accounting.
func (s *Store) NetworkInitialTLSRetirement(ctx context.Context, workspace, binding, connection, destination string, through int64) (json.RawMessage, error) {
	rows, err := s.reader(ctx).QueryContext(ctx, `SELECT body FROM events INDEXED BY network_flow_events
 WHERE workspace=? AND kind='network.capture_transport' AND subject=? AND seq<=?
 AND json_extract(body,'$.transport.kind')='tcp_retired'
 AND json_extract(body,'$.transport.destination.nativeConnectionId')=?
 AND json_extract(body,'$.transport.destination.originalDestination')=? LIMIT 2`, workspace, binding, through, connection, destination)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var body json.RawMessage
	for rows.Next() {
		if body != nil {
			return nil, errors.New("NETWORK_TLS_PREAPPLICATION_RETIREMENT_AMBIGUOUS")
		}
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		body = raw
	}
	return body, rows.Err()
}

// NetworkTunnelSourceAdmission identifies one host-admitted source, not the
// time its application or native carrier first produced bytes.
type NetworkTunnelSourceAdmission struct {
	CaptureSourceID, TunnelID, NativeConnectionID string
	SessionID, DeviceID, Generation               string
}

// NetworkTunnelSourceAdmittedAfter proves this exact source entered the host
// after a closed window and before its gap was published. A late gap alone
// never proves a late source; missing or incomplete admission remains unknown.
func (s *Store) NetworkTunnelSourceAdmittedAfter(ctx context.Context, workspace, binding string, through, gapSequence int64, source NetworkTunnelSourceAdmission) (bool, error) {
	if workspace == "" || binding == "" || through < 0 || gapSequence <= through ||
		source.CaptureSourceID == "" || source.CaptureSourceID != source.TunnelID || source.NativeConnectionID == "" ||
		source.SessionID == "" || source.DeviceID == "" || source.Generation == "" {
		return false, nil
	}
	var admitted bool
	err := s.reader(ctx).QueryRowContext(ctx, `SELECT EXISTS (
 SELECT 1 FROM events INDEXED BY network_flow_events
 WHERE workspace=? AND kind='network.tunnel_opened' AND subject=? AND seq>? AND seq<?
 AND json_extract(body,'$.bindingId')=? AND json_extract(body,'$.sessionId')=?
 AND json_extract(body,'$.deviceId')=? AND json_extract(body,'$.generation')=?
 AND json_extract(body,'$.captureSourceId')=? AND json_extract(body,'$.tunnelId')=?
 AND json_extract(body,'$.nativeConnectionId')=? AND json_extract(body,'$.lifecycle')='open'
)`, workspace, binding, through, gapSequence, binding, source.SessionID, source.DeviceID, source.Generation,
		source.CaptureSourceID, source.TunnelID, source.NativeConnectionID).Scan(&admitted)
	return admitted, err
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
