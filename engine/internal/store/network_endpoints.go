package store

import (
	"context"
	"encoding/json"
	"errors"
)

const openEndpoint = `kind='network_endpoint' AND COALESCE(json_extract(body,'$.state'),'')!='closed'`

func (s *Store) installEndpointIndexes(ctx context.Context) error {
	_, err := s.DB.ExecContext(ctx, `
DROP INDEX IF EXISTS docs_endpoint_unretired;
CREATE INDEX IF NOT EXISTS docs_endpoint_attempt ON docs(json_extract(body,'$.attemptId')) WHERE kind='network_endpoint';
CREATE INDEX IF NOT EXISTS docs_endpoint_run ON docs(json_extract(body,'$.runId'),workspace,json_extract(body,'$.deviceId'),created,id) WHERE kind='network_endpoint'`)
	return err
}

// Earlier builds closed endpoints with bare json_set, which returns TEXT and
// silently changed the column type. Normalize those rows before anything reads
// them; every other docs.body writer stores a BLOB.
func (s *Store) RepairNetworkEndpointBodies(ctx context.Context) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE docs SET body=CAST(body AS BLOB)
 WHERE kind='network_endpoint' AND typeof(body)='text'`)
	return err
}

// The previous Engine process is gone, so no listener from it can still own an
// endpoint. Close every leftover row before this process admits new work.
func (s *Store) CloseInterruptedNetworkEndpoints(ctx context.Context) error {
	if err := s.RepairNetworkEndpointBodies(ctx); err != nil {
		return err
	}
	_, err := s.DB.ExecContext(ctx, `UPDATE docs SET body=CAST(json_set(body,'$.state','closed','$.closedAt',?) AS BLOB),revision=revision+1
 WHERE kind='network_endpoint' AND COALESCE(json_extract(body,'$.state'),'')!='closed'`, Now())
	return err
}

func (s *Store) RunNetworkEndpoints(ctx context.Context, workspace, run, device string) ([]json.RawMessage, error) {
	if workspace == "" || run == "" || device == "" {
		return nil, errors.New("NETWORK_ENDPOINT_SCOPE_REQUIRED")
	}
	return s.endpointRows(ctx, `SELECT body FROM docs INDEXED BY docs_endpoint_run WHERE kind='network_endpoint' AND json_extract(body,'$.runId')=? AND workspace=? AND json_extract(body,'$.deviceId')=? ORDER BY created,id`, run, workspace, device)
}

func (s *Store) endpointRows(ctx context.Context, query string, args ...any) ([]json.RawMessage, error) {
	rows, err := s.reader(ctx).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []json.RawMessage{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		out = append(out, json.RawMessage(raw))
	}
	return out, rows.Err()
}
