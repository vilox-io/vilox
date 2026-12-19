package store

import "context"

// Runtime state belongs to one Engine process. Test cases, explicit user
// configuration, conversations and the observations they reference keep their
// documents; everything a run, capture or preparation produced is removed
// before the next process starts serving.
const startupKeepPredicate = `kind IN (
 'workspace','store_identity','device_alias','device_group','model_settings','process_env','agent_session','agent_evidence','case_draft','plugin_settings','plugin_accounts','storage_settings'
)`

// ResetRuntimeState removes every document and index row that belongs to a
// previous Engine process. Devices are live memory documents; aliases persist.
func (s *Store) ResetRuntimeState(ctx context.Context) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err = tx.ExecContext(ctx, `DELETE FROM docs WHERE NOT (`+startupKeepPredicate+`)`); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM events`); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.notify()
	return nil
}
