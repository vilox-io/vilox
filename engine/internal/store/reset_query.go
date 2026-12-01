package store

import (
	"context"
	"encoding/json"
)

// ResetDocument is the exact current row a startup reset needs. Revision is
// carried with the body so startup can CAS the reset without another read.
type ResetDocument struct {
	ID        string
	Workspace string
	Revision  int64
	Body      json.RawMessage
}

const resetHoldsSQL = `SELECT id,workspace,revision,body FROM docs INDEXED BY docs_workspace
 WHERE kind='hold' AND coalesce(json_extract(body,'$.state'),'')!='released'
 ORDER BY created,id`

func (s *Store) HoldsForReset(ctx context.Context) ([]ResetDocument, error) {
	return s.resetDocuments(ctx, resetHoldsSQL)
}

const resetAppOperationsSQL = `SELECT id,workspace,revision,body FROM docs INDEXED BY docs_workspace
 WHERE kind='app_operation' AND json_extract(body,'$.state') IN ('preparing','dispatching','unknown','failed')
 ORDER BY created,id`

func (s *Store) AppOperationsForReset(ctx context.Context) ([]ResetDocument, error) {
	return s.resetDocuments(ctx, resetAppOperationsSQL)
}

const resetRunsSQL = `SELECT id,workspace,revision,body FROM docs INDEXED BY docs_runtime_active
 WHERE (` + activeRuntimePredicate + `) AND kind='run'
 ORDER BY created,id`

func (s *Store) UnsealedRunsForReset(ctx context.Context) ([]ResetDocument, error) {
	return s.resetDocuments(ctx, resetRunsSQL)
}

const resetAttemptsSQL = `SELECT id,workspace,revision,body FROM docs INDEXED BY docs_workspace
 WHERE kind='attempt' AND coalesce(json_extract(body,'$.sealedAt'),'')=''
 ORDER BY created,id`

func (s *Store) UnsealedAttemptsForReset(ctx context.Context) ([]ResetDocument, error) {
	return s.resetDocuments(ctx, resetAttemptsSQL)
}

const resetInputsSQL = `SELECT id,workspace,revision,body FROM docs INDEXED BY docs_workspace
 WHERE kind='input' AND json_extract(body,'$.settlement') IN ('running','interrupted')
 ORDER BY created,id`

func (s *Store) UnsettledInputsForReset(ctx context.Context) ([]ResetDocument, error) {
	return s.resetDocuments(ctx, resetInputsSQL)
}

func (s *Store) resetDocuments(ctx context.Context, query string) ([]ResetDocument, error) {
	rows, err := s.reader(ctx).QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []ResetDocument{}
	for rows.Next() {
		var document ResetDocument
		if err := rows.Scan(&document.ID, &document.Workspace, &document.Revision, &document.Body); err != nil {
			return nil, err
		}
		result = append(result, document)
	}
	return result, rows.Err()
}
