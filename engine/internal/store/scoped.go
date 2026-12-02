package store

import (
	"context"
	"database/sql"
	"dev.vilox/engine/internal/contracts"
	"errors"
)

// GetScoped checks row scope in the same read as its bytes and revision.
func (s *Store) GetScoped(ctx context.Context, kind, id, workspace string, out any) (int64, error) {
	if workspace == "" {
		return 0, errors.New("WORKSPACE_REQUIRED")
	}
	if memoryKind(kind) {
		return s.getMemory(kind, id, workspace, true, out)
	}
	var body []byte
	var revision int64
	err := s.reader(ctx).QueryRowContext(ctx, "SELECT body,revision FROM docs WHERE kind=? AND id=? AND workspace=?", kind, id, workspace).Scan(&body, &revision)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, err
	}
	return revision, contracts.DecodeJSON(body, out)
}
