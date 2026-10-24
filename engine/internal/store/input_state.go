package store

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"errors"
)

// Input generations are an index of canonical input documents, not an input
// journal or an execution owner. Triggers advance them in the document's own
// transaction, including deletions, so a changed-and-restored row cannot revive
// an observation. History remains available separately for recovery/reporting.
const inputStateSchema = `
CREATE TABLE IF NOT EXISTS input_generation(owner TEXT NOT NULL,device TEXT NOT NULL,revision INTEGER NOT NULL CHECK(typeof(revision)='integer' AND revision>0),PRIMARY KEY(owner,device));
CREATE INDEX IF NOT EXISTS docs_input_device ON docs(json_extract(body,'$.ownerId'),json_extract(body,'$.deviceId'),created,id) WHERE kind='input';
CREATE INDEX IF NOT EXISTS docs_input_pending ON docs(json_extract(body,'$.ownerId'),json_extract(body,'$.deviceId')) WHERE kind='input' AND json_extract(body,'$.settlement') IN ('running');
CREATE INDEX IF NOT EXISTS docs_input_session ON docs(json_extract(body,'$.deviceId'),json_extract(body,'$.sessionId'),created,id) WHERE kind='input';
CREATE TRIGGER IF NOT EXISTS input_generation_insert AFTER INSERT ON docs WHEN NEW.kind='input' BEGIN
 INSERT INTO input_generation(owner,device,revision) VALUES(COALESCE(json_extract(NEW.body,'$.ownerId'),''),COALESCE(json_extract(NEW.body,'$.deviceId'),''),1) ON CONFLICT(owner,device) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS input_generation_delete AFTER DELETE ON docs WHEN OLD.kind='input' BEGIN
 INSERT INTO input_generation(owner,device,revision) VALUES(COALESCE(json_extract(OLD.body,'$.ownerId'),''),COALESCE(json_extract(OLD.body,'$.deviceId'),''),1) ON CONFLICT(owner,device) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS input_generation_update AFTER UPDATE OF body,workspace ON docs WHEN NEW.kind='input' BEGIN
 INSERT INTO input_generation(owner,device,revision) VALUES(COALESCE(json_extract(NEW.body,'$.ownerId'),''),COALESCE(json_extract(NEW.body,'$.deviceId'),''),1) ON CONFLICT(owner,device) DO UPDATE SET revision=revision+1;
 INSERT INTO input_generation(owner,device,revision)
 SELECT COALESCE(json_extract(OLD.body,'$.ownerId'),''),COALESCE(json_extract(OLD.body,'$.deviceId'),''),1
 WHERE COALESCE(json_extract(OLD.body,'$.ownerId'),'')!=COALESCE(json_extract(NEW.body,'$.ownerId'),'') OR COALESCE(json_extract(OLD.body,'$.deviceId'),'')!=COALESCE(json_extract(NEW.body,'$.deviceId'),'')
 ON CONFLICT(owner,device) DO UPDATE SET revision=revision+1;
END;
INSERT OR IGNORE INTO input_generation(owner,device,revision)
 SELECT COALESCE(json_extract(body,'$.ownerId'),''),COALESCE(json_extract(body,'$.deviceId'),''),1 FROM docs WHERE kind='input' GROUP BY json_extract(body,'$.ownerId'),json_extract(body,'$.deviceId');`

func (s *Store) installInputState(ctx context.Context) error {
	_, err := s.DB.ExecContext(ctx, inputStateSchema)
	return err
}

type InputState struct {
	Revision   int64
	AfterInput string
	Pending    bool
}

// A single SQLite read snapshot binds the generation, pending effects and last
// input. Indexed seeks do not deserialize or hash historical input payloads.
const inputStateQuery = `SELECT
 COALESCE((SELECT revision FROM input_generation WHERE owner=?1 AND device=?2),0),
 EXISTS(SELECT 1 FROM docs INDEXED BY docs_input_pending WHERE kind='input' AND json_extract(body,'$.settlement') IN ('running') AND json_extract(body,'$.ownerId')=?1 AND json_extract(body,'$.deviceId')=?2),
 COALESCE((SELECT id FROM docs INDEXED BY docs_input_device WHERE kind='input' AND json_extract(body,'$.ownerId')=?1 AND json_extract(body,'$.deviceId')=?2 ORDER BY created DESC,id DESC LIMIT 1),'')`

func (s *Store) InputState(ctx context.Context, owner, device string) (InputState, error) {
	var state InputState
	if owner == "" || device == "" {
		return state, errors.New("INPUT_STATE_SCOPE_REQUIRED")
	}
	err := s.reader(ctx).QueryRowContext(ctx, inputStateQuery, owner, device).Scan(&state.Revision, &state.Pending, &state.AfterInput)
	return state, err
}

// RunningInputs is a startup snapshot of active calls. It never scans or
// rewrites terminal historical steps, and keeps each document's original scope.
func (s *Store) RunningInputs(ctx context.Context) ([]Doc, error) {
	rows, err := s.reader(ctx).QueryContext(ctx, "SELECT id,workspace,body,revision FROM docs INDEXED BY docs_input_pending WHERE kind='input' AND json_extract(body,'$.settlement') IN ('running')")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	docs := []Doc{}
	for rows.Next() {
		var doc Doc
		var raw []byte
		var revision int64
		if err := rows.Scan(&doc.ID, &doc.Workspace, &raw, &revision); err != nil {
			return nil, err
		}
		var input contracts.NativeInput
		if err := contracts.DecodeJSON(raw, &input); err != nil {
			return nil, err
		}
		doc.Kind, doc.Value, doc.Expected = "input", input, &revision
		docs = append(docs, doc)
	}
	return docs, rows.Err()
}

func (s *Store) SessionInputs(ctx context.Context, workspace, device, session string) ([]json.RawMessage, error) {
	rows, err := s.reader(ctx).QueryContext(ctx, "SELECT body FROM docs INDEXED BY docs_input_session WHERE kind='input' AND workspace=? AND json_extract(body,'$.deviceId')=? AND json_extract(body,'$.sessionId')=? ORDER BY created,id", workspace, device, session)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []json.RawMessage{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		result = append(result, raw)
	}
	return result, rows.Err()
}
