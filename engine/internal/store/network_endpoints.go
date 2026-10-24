package store

import (
	"context"
	"encoding/json"
	"errors"
)

// Neither a closed socket nor a status label alone proves client retirement.
// Keep uncertain rows in the active index, including rows with missing facts.
const unretiredEndpoint = `kind='network_endpoint' AND NOT (COALESCE(json_extract(body,'$.retirementStatus'),'')='reclaimable' AND COALESCE(json_extract(body,'$.state'),'')='closed' AND COALESCE(json_extract(body,'$.retirementProofRef'),'')!='')`

func (s *Store) installEndpointIndexes(ctx context.Context) error {
	_, err := s.DB.ExecContext(ctx, `
CREATE INDEX IF NOT EXISTS docs_endpoint_attempt ON docs(json_extract(body,'$.attemptId')) WHERE kind='network_endpoint';
CREATE INDEX IF NOT EXISTS docs_endpoint_run ON docs(json_extract(body,'$.runId'),workspace,json_extract(body,'$.deviceId'),created,id) WHERE kind='network_endpoint';
CREATE INDEX IF NOT EXISTS docs_endpoint_unretired ON docs(json_extract(body,'$.deviceId'),id) WHERE `+unretiredEndpoint)
	return err
}

type EndpointAdmission struct {
	AttemptExists   bool
	DeviceUnretired bool
}

const endpointAdmissionQuery = `SELECT
 EXISTS(SELECT 1 FROM docs INDEXED BY docs_endpoint_attempt WHERE kind='network_endpoint' AND json_extract(body,'$.attemptId')=?1),
 EXISTS(SELECT 1 FROM docs INDEXED BY docs_endpoint_unretired WHERE ` + unretiredEndpoint + ` AND json_extract(body,'$.deviceId')=?2 AND COALESCE(json_extract(body,'$.runId'),'')!=?3)`

func (s *Store) EndpointAdmission(ctx context.Context, attempt, device, run string) (EndpointAdmission, error) {
	var state EndpointAdmission
	if attempt == "" || device == "" || run == "" {
		return state, errors.New("NETWORK_ENDPOINT_SCOPE_REQUIRED")
	}
	err := s.reader(ctx).QueryRowContext(ctx, endpointAdmissionQuery, attempt, device, run).Scan(&state.AttemptExists, &state.DeviceUnretired)
	return state, err
}

// The current run retains its addresses until run retirement, as before.
// Other runs contribute only actually unretired endpoints. The two disjoint
// indexed sets avoid scanning all retired runs on each attempt allocation.
const endpointReservationsQuery = `SELECT body FROM docs INDEXED BY docs_endpoint_unretired WHERE ` + unretiredEndpoint + `
 UNION ALL SELECT body FROM docs INDEXED BY docs_endpoint_run WHERE kind='network_endpoint' AND json_extract(body,'$.runId')=? AND NOT (` + unretiredEndpoint + `)`

func (s *Store) ReservedNetworkEndpoints(ctx context.Context, run string) ([]json.RawMessage, error) {
	if run == "" {
		return nil, errors.New("NETWORK_ENDPOINT_SCOPE_REQUIRED")
	}
	return s.endpointRows(ctx, endpointReservationsQuery, run)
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
