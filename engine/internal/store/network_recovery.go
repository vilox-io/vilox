package store

import (
	"context"
	"encoding/json"
	"errors"
)

const recoveryOpenFlowPredicate = `kind='flow' AND json_extract(body,'$.lifecycle')='open'`
const recoveryBindingPredicate = `kind='binding' AND coalesce(json_extract(body,'$.state'),'')!='sealed'`

// Recovery is exhaustive. These projections exclude only the same retired
// states that Netplane.Recover skips; missing binding state remains pending.
func (s *Store) installNetworkRecoveryIndexes(ctx context.Context) error {
	_, err := s.DB.ExecContext(ctx, `
CREATE INDEX IF NOT EXISTS docs_recovery_open_flow ON docs(kind,created,id) WHERE `+recoveryOpenFlowPredicate+`;
CREATE INDEX IF NOT EXISTS docs_recovery_binding ON docs(workspace,json_extract(body,'$.sessionId'),created,id) WHERE `+recoveryBindingPredicate+`;`)
	return err
}

const sessionBindingsForRecoverySQL = `SELECT body FROM docs INDEXED BY docs_recovery_binding
 WHERE ` + recoveryBindingPredicate + ` AND workspace=? AND json_extract(body,'$.sessionId')=? ORDER BY created,id`

func (s *Store) SessionBindingsForRecovery(ctx context.Context, workspace, session string) ([]json.RawMessage, error) {
	if workspace == "" || session == "" {
		return nil, errors.New("NETWORK_RECOVERY_SESSION_SCOPE_REQUIRED")
	}
	return s.recoveryRows(ctx, sessionBindingsForRecoverySQL, workspace, session)
}
