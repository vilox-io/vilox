package store

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
)

var ErrPrincipalTokenAmbiguous = errors.New("PRINCIPAL_TOKEN_AMBIGUOUS")

// The token lookup is derived from the authoritative principal document.
// SQLite updates this index in the same transaction as rotation or revocation;
// no cached authentication result or separate credential ledger is involved.
func (s *Store) installPrincipalIndex(ctx context.Context) error {
	_, err := s.DB.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS docs_principal_token ON docs(CASE WHEN json_valid(body) THEN json_extract(body,'$.tokenHash') END) WHERE kind='principal';`)
	return err
}

const principalByTokenSQL = `SELECT body,revision FROM docs INDEXED BY docs_principal_token WHERE kind='principal' AND (CASE WHEN json_valid(body) THEN json_extract(body,'$.tokenHash') END)=? LIMIT 2`

// PrincipalByTokenHash reads at most two matching documents, preserving the
// caller's read snapshot. Ambiguous hashes never select an arbitrary principal.
func (s *Store) PrincipalByTokenHash(ctx context.Context, hash string, out any) (int64, error) {
	rows, err := s.reader(ctx).QueryContext(ctx, principalByTokenSQL, hash)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return 0, err
		}
		return 0, ErrNotFound
	}
	var body []byte
	var revision int64
	if err := rows.Scan(&body, &revision); err != nil {
		return 0, err
	}
	if rows.Next() {
		return 0, ErrPrincipalTokenAmbiguous
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	return revision, contracts.DecodeJSON(body, out)
}
