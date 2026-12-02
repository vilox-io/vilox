package store

import "context"

// Runtime state belongs to one Engine process. Test cases and explicit user
// configuration keep their documents; everything a run, session, capture or
// preparation produced is removed before the next process starts serving.
const startupKeepPredicate = `kind IN (
 'definition','workspace','store_identity','network_ca','device_alias','app_source',
 'case_draft','case_version','model_settings','coverage_head','coverage_revision'
) OR (kind='network_rule_revision' AND length(id)=38)`

var startupRuntimeTables = []string{
	"events",
	"evidence_index",
	"evidence_objects",
	"evidence_object_refs",
	"evidence_workspace_objects",
	"evidence_workspace_usage",
	"evidence_reference_revision",
	"network_index",
}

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
	for _, table := range startupRuntimeTables {
		if _, err = tx.ExecContext(ctx, `DELETE FROM `+table); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.memoryMu.Lock()
	s.memory = map[string]memoryRow{}
	s.memoryMu.Unlock()
	s.notify()
	return nil
}
