package store

import (
	"context"
	"encoding/json"
	"errors"

	"dev.vilox/engine/internal/contracts"
)

// This is a derived lookup index over canonical documents, not a second network
// owner. Its monotonic sequence prevents a deleted SQLite rowid from admitting
// newly inserted traffic into an already captured page boundary.
const networkIndexSchema = `
CREATE INDEX IF NOT EXISTS network_flow_events ON events(workspace,kind,subject,seq);
CREATE INDEX IF NOT EXISTS network_flow_events_cursor ON events(workspace,kind,seq,subject);
CREATE INDEX IF NOT EXISTS network_tcp_host_retirement_native ON events(workspace,subject,json_extract(body,'$.nativeConnectionId'),seq) WHERE kind='network.tcp_host_retired';
CREATE INDEX IF NOT EXISTS network_transport_initial_native ON events(workspace,subject,json_extract(body,'$.nativeConnectionId'),seq)
 WHERE kind='network.transport_chunk_committed' AND json_extract(body,'$.direction')='device_to_upstream' AND json_extract(body,'$.sequence')=1;
CREATE INDEX IF NOT EXISTS network_rule_application_binding ON docs(kind,workspace,json_extract(body,'$.bindingId')) WHERE kind='network_rule_application';
CREATE TABLE IF NOT EXISTS network_index(seq INTEGER PRIMARY KEY AUTOINCREMENT,kind TEXT NOT NULL,id TEXT NOT NULL,workspace TEXT NOT NULL,session_id TEXT NOT NULL,binding_id TEXT NOT NULL,flow_id TEXT NOT NULL,UNIQUE(kind,id));
CREATE INDEX IF NOT EXISTS network_session_page ON network_index(kind,workspace,session_id,seq);
CREATE INDEX IF NOT EXISTS network_binding_page ON network_index(kind,workspace,binding_id,seq);
CREATE INDEX IF NOT EXISTS network_flow_page ON network_index(kind,workspace,flow_id,seq);
CREATE INDEX IF NOT EXISTS network_workspace_page ON network_index(kind,workspace,seq);
CREATE TRIGGER IF NOT EXISTS network_doc_insert AFTER INSERT ON docs WHEN NEW.kind IN ('flow','manual_network_snapshot','network_stream_chunk') BEGIN
 INSERT INTO network_index(kind,id,workspace,session_id,binding_id,flow_id) VALUES(NEW.kind,NEW.id,NEW.workspace,COALESCE(json_extract(NEW.body,'$.sessionId'),''),COALESCE(json_extract(NEW.body,'$.bindingId'),''),COALESCE(json_extract(NEW.body,'$.flowId'),''));
END;
CREATE TRIGGER IF NOT EXISTS network_doc_delete AFTER DELETE ON docs WHEN OLD.kind IN ('flow','manual_network_snapshot','network_stream_chunk') BEGIN
 DELETE FROM network_index WHERE kind=OLD.kind AND id=OLD.id;
END;
CREATE TRIGGER IF NOT EXISTS network_doc_update AFTER UPDATE OF body,workspace ON docs WHEN NEW.kind IN ('flow','manual_network_snapshot','network_stream_chunk') BEGIN
 UPDATE network_index SET workspace=NEW.workspace,session_id=COALESCE(json_extract(NEW.body,'$.sessionId'),''),binding_id=COALESCE(json_extract(NEW.body,'$.bindingId'),''),flow_id=COALESCE(json_extract(NEW.body,'$.flowId'),'') WHERE kind=NEW.kind AND id=NEW.id;
END;
`

func (s *Store) installNetworkIndex(ctx context.Context) error {
	_, err := s.DB.ExecContext(ctx, networkIndexSchema)
	return err
}

type NetworkRow struct {
	Sequence int64
	Revision int64
	Body     json.RawMessage
}

// NetworkRows reads only one indexed scope. high==0 captures the first page's
// insertion boundary. It freezes membership, not the evolving facts of open
// traffic. Every returned row is charged against the encoded response budget.
func (s *Store) NetworkRows(ctx context.Context, kind, workspace, scope, id string, after, high int64, limit int, summary bool, evidenceRefs []string) ([]NetworkRow, int64, bool, error) {
	if workspace == "" || after < 0 || high < 0 || limit < 1 || limit > 100 {
		return nil, 0, false, errors.New("NETWORK_PAGE_INVALID")
	}
	if kind != "flow" && kind != "manual_network_snapshot" && kind != "network_stream_chunk" {
		return nil, 0, false, errors.New("NETWORK_PAGE_KIND_INVALID")
	}
	column := ""
	switch scope {
	case "session":
		column = "session_id"
	case "binding":
		column = "binding_id"
	case "flow":
		column = "flow_id"
	case "workspace":
	default:
		return nil, 0, false, errors.New("NETWORK_PAGE_SCOPE_INVALID")
	}
	where := "i.kind=? AND i.workspace=?"
	args := []any{kind, workspace}
	if column != "" {
		if id == "" {
			return nil, 0, false, errors.New("NETWORK_PAGE_SCOPE_REQUIRED")
		}
		where += " AND i." + column + "=?"
		args = append(args, id)
	}
	if evidenceRefs != nil {
		if kind != "network_stream_chunk" || len(evidenceRefs) > contracts.MaxNetworkStreamChunks {
			return nil, 0, false, errors.New("NETWORK_STREAM_REFS_INVALID")
		}
		encoded, err := json.Marshal(evidenceRefs)
		if err != nil {
			return nil, 0, false, err
		}
		where += " AND json_extract(d.body,'$.evidenceId') IN (SELECT value FROM json_each(?))"
		args = append(args, string(encoded))
	}
	join := "network_index i JOIN docs d ON d.kind=i.kind AND d.id=i.id AND d.workspace=i.workspace"
	if high == 0 {
		if err := s.reader(ctx).QueryRowContext(ctx, "SELECT COALESCE(MAX(i.seq),0) FROM "+join+" WHERE "+where, args...).Scan(&high); err != nil {
			return nil, 0, false, err
		}
	}
	queryArgs := append(append([]any{}, args...), after, high, limit+1)
	body := "d.body"
	if kind == "flow" && summary {
		body = flowSummarySQL("d.body")
	}
	if kind == "manual_network_snapshot" {
		body = "CAST(json_set(json_remove(d.body,'$.flows'),'$.flowCount',json_array_length(d.body,'$.flows')) AS BLOB)"
	}
	// Internal binding consumers need complete accepted metadata, not public
	// summaries. Their single-document bound is the existing metadata limit;
	// public pages keep the smaller RPC summary budget.
	budget, itemLimit := contracts.MaxNetworkPageBytes, contracts.MaxNetworkPageBytes-4096
	if kind == "flow" && !summary {
		budget, itemLimit = contracts.MaxNetworkMetadataBytes+4096+256, contracts.MaxNetworkMetadataBytes
	}
	rows, err := s.reader(ctx).QueryContext(ctx, "SELECT i.seq,d.revision,"+body+" FROM "+join+" WHERE "+where+" AND i.seq>? AND i.seq<=? ORDER BY i.seq LIMIT ?", queryArgs...)
	if err != nil {
		return nil, 0, false, err
	}
	defer rows.Close()
	out, bytes, more := []NetworkRow{}, 0, false
	for rows.Next() {
		var row NetworkRow
		if err := rows.Scan(&row.Sequence, &row.Revision, &row.Body); err != nil {
			return nil, 0, false, err
		}
		if len(row.Body) > itemLimit {
			return nil, 0, false, errors.New("NETWORK_PAGE_ITEM_TOO_LARGE")
		}
		if len(out) == limit || bytes+len(row.Body)+256 > budget-4096 {
			more = true
			break
		}
		out = append(out, row)
		bytes += len(row.Body) + 256
	}
	return out, high, more, rows.Err()
}

// SnapshotRows addresses the immutable member set of one snapshot. A sealing
// snapshot can still change; a revision change rejects the old cursor instead
// of mixing its earlier members with the later sealed result.
func (s *Store) SnapshotRows(ctx context.Context, workspace, id string, revision, after int64, limit int, summary bool) ([]NetworkRow, int64, int64, bool, error) {
	if workspace == "" || id == "" || after < 0 || limit < 1 || limit > 100 {
		return nil, 0, 0, false, errors.New("NETWORK_PAGE_INVALID")
	}
	var actual, count int64
	if err := s.reader(ctx).QueryRowContext(ctx, "SELECT revision,COALESCE(json_array_length(body,'$.flows'),0) FROM docs WHERE kind='manual_network_snapshot' AND workspace=? AND id=?", workspace, id).Scan(&actual, &count); err != nil {
		return nil, 0, 0, false, err
	}
	if revision != 0 && revision != actual {
		return nil, 0, 0, false, errors.New("NETWORK_SNAPSHOT_CHANGED")
	}
	body := "CAST(j.value AS BLOB)"
	if summary {
		body = flowSummarySQL("j.value")
	}
	rows, err := s.reader(ctx).QueryContext(ctx, "SELECT CAST(j.key AS INTEGER)+1,"+body+" FROM docs d,json_each(d.body,'$.flows') j WHERE d.kind='manual_network_snapshot' AND d.workspace=? AND d.id=? AND d.revision=? AND CAST(j.key AS INTEGER)>=? ORDER BY CAST(j.key AS INTEGER) LIMIT ?", workspace, id, actual, after, limit+1)
	if err != nil {
		return nil, 0, 0, false, err
	}
	defer rows.Close()
	out, bytes, more := []NetworkRow{}, 0, false
	for rows.Next() {
		var row NetworkRow
		if err = rows.Scan(&row.Sequence, &row.Body); err != nil {
			return nil, 0, 0, false, err
		}
		if len(row.Body) > contracts.MaxNetworkPageBytes-4096 {
			return nil, 0, 0, false, errors.New("NETWORK_PAGE_ITEM_TOO_LARGE")
		}
		if len(out) == limit || bytes+len(row.Body)+256 > contracts.MaxNetworkPageBytes-4096 {
			more = true
			break
		}
		out = append(out, row)
		bytes += len(row.Body) + 256
	}
	if err := rows.Err(); err != nil {
		return nil, 0, 0, false, err
	}
	if err := rows.Close(); err != nil {
		return nil, 0, 0, false, err
	}
	var final int64
	if err := s.reader(ctx).QueryRowContext(ctx, "SELECT revision FROM docs WHERE kind='manual_network_snapshot' AND workspace=? AND id=?", workspace, id).Scan(&final); err != nil || final != actual {
		return nil, 0, 0, false, errors.New("NETWORK_SNAPSHOT_CHANGED")
	}
	return out, actual, count, more, nil
}

func (s *Store) NetworkSnapshotSummary(ctx context.Context, workspace, id string) (NetworkRow, error) {
	var row NetworkRow
	err := s.reader(ctx).QueryRowContext(ctx, "SELECT revision,CAST(json_set(json_remove(body,'$.flows'),'$.flowCount',COALESCE(json_array_length(body,'$.flows'),0)) AS BLOB) FROM docs WHERE kind='manual_network_snapshot' AND workspace=? AND id=?", workspace, id).Scan(&row.Revision, &row.Body)
	return row, err
}
