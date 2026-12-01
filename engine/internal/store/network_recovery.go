package store

import (
	"context"
)

// Old recovery projections are dropped so existing databases no longer carry
// indexes for resources that cannot outlive a process.
func (s *Store) installNetworkRecoveryIndexes(ctx context.Context) error {
	_, err := s.DB.ExecContext(ctx, `
DROP INDEX IF EXISTS docs_recovery_open_flow;
DROP INDEX IF EXISTS docs_recovery_binding;`)
	return err
}
