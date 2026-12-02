package store

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"strings"
)

const actEvidenceRefsSchema = `
CREATE INDEX IF NOT EXISTS docs_act_evidence_hold ON docs(workspace,json_extract(body,'$.holdId'),id) WHERE kind='input_act_evidence';
CREATE TRIGGER IF NOT EXISTS act_evidence_references_insert AFTER INSERT ON docs WHEN NEW.kind='input_act_evidence' AND NEW.workspace!='' BEGIN
 INSERT INTO evidence_reference_revision VALUES(NEW.workspace,1) ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS act_evidence_references_update AFTER UPDATE ON docs WHEN NEW.kind='input_act_evidence' AND NEW.workspace!='' BEGIN
 INSERT INTO evidence_reference_revision VALUES(NEW.workspace,1) ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS act_evidence_references_delete AFTER DELETE ON docs WHEN OLD.kind='input_act_evidence' AND OLD.workspace!='' BEGIN
 INSERT INTO evidence_reference_revision VALUES(OLD.workspace,1) ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
END;`

type actEvidenceDoc struct {
	InputID      string            `json:"inputId"`
	HoldID       string            `json:"holdId"`
	DeviceID     string            `json:"deviceId"`
	SessionID    string            `json:"sessionId"`
	EvidenceRefs []json.RawMessage `json:"evidenceRefs"`
}

type memoryHold struct {
	doc  memoryDoc
	body contracts.Hold
}

func activeMemoryHolds(workspace string, docs []memoryDoc) map[string]memoryHold {
	holds := map[string]memoryHold{}
	for _, doc := range docs {
		if doc.Workspace != workspace {
			continue
		}
		var body contracts.Hold
		if contracts.DecodeJSON(doc.Body, &body) != nil || body.State != "active" {
			continue
		}
		holds[doc.ID] = memoryHold{doc: doc, body: body}
	}
	return holds
}

func sqlPlaceholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func textEvidenceRefs(raws []json.RawMessage) ([]string, error) {
	refs := []string{}
	for _, raw := range raws {
		var ref string
		if len(raw) == 0 || raw[0] != '"' || json.Unmarshal(raw, &ref) != nil || ref == "" {
			return nil, ErrConflict
		}
		refs = append(refs, ref)
	}
	return refs, nil
}

// liveActEvidenceRefs joins active process-scoped holds to durable act-evidence
// rows whose holdId names one of them in the same workspace.
func (s *Store) liveActEvidenceRefs(ctx context.Context, workspace string) ([]string, error) {
	holds := activeMemoryHolds(workspace, s.memoryDocuments(nil, "hold", workspace))
	refs := []string{}
	if len(holds) > 0 {
		ids := make([]string, 0, len(holds))
		args := []any{workspace}
		for id := range holds {
			ids = append(ids, id)
			args = append(args, id)
		}
		rows, err := s.reader(ctx).QueryContext(ctx, `SELECT id,workspace,body FROM docs
WHERE kind='input_act_evidence' AND workspace=? AND json_extract(body,'$.holdId') IN (`+sqlPlaceholders(len(ids))+`)
ORDER BY created,id`, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var id, scope string
			var raw []byte
			if err := rows.Scan(&id, &scope, &raw); err != nil {
				return nil, err
			}
			var capture actEvidenceDoc
			if err := contracts.DecodeJSON(raw, &capture); err != nil {
				return nil, err
			}
			hold, ok := holds[capture.HoldID]
			if !ok {
				return nil, ErrConflict
			}
			if id != capture.InputID || scope != workspace || capture.HoldID != hold.doc.ID || hold.body.HoldID != hold.doc.ID ||
				hold.body.WorkspaceID != workspace || capture.DeviceID == "" || capture.DeviceID != hold.body.DeviceID {
				return nil, ErrConflict
			}
			evidence, err := textEvidenceRefs(capture.EvidenceRefs)
			if err != nil {
				return nil, err
			}
			refs = append(refs, evidence...)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	runRefs, err := s.liveRunActEvidenceRefs(ctx, workspace)
	return append(refs, runRefs...), err
}

// liveRunActEvidenceRefs follows unsealed runs to their act inputs and durable
// act-evidence. A released hold can precede attempt/report handoff, so the hold
// itself is looked up in memory without an active-state requirement.
func (s *Store) liveRunActEvidenceRefs(ctx context.Context, workspace string) ([]string, error) {
	rows, err := s.reader(ctx).QueryContext(ctx, `SELECT id,workspace FROM docs INDEXED BY docs_runtime_active
WHERE (`+activeRuntimePredicate+`) AND kind='run' AND workspace=? ORDER BY created,id`, workspace)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type activeRun struct{ id, workspace string }
	runs := []activeRun{}
	for rows.Next() {
		var run activeRun
		if err := rows.Scan(&run.id, &run.workspace); err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	inputsByOwner := map[string][]memoryDoc{}
	for _, doc := range s.memoryDocuments(nil, "input", workspace) {
		fields := decodeInputMemory(doc.Body)
		if fields.Operation != "act" {
			continue
		}
		inputsByOwner[fields.OwnerID] = append(inputsByOwner[fields.OwnerID], doc)
	}
	holds := map[string]memoryHold{}
	for _, doc := range s.memoryDocuments(nil, "hold", workspace) {
		holds[doc.ID] = memoryHold{doc: doc}
	}
	refs := []string{}
	for _, run := range runs {
		inputs := inputsByOwner[run.id]
		if len(inputs) == 0 {
			continue
		}
		ids := make([]string, 0, len(inputs))
		args := []any{run.workspace}
		for _, input := range inputs {
			ids = append(ids, input.ID)
			args = append(args, input.ID)
		}
		evidenceRows, err := s.reader(ctx).QueryContext(ctx, `SELECT id,workspace,body FROM docs
WHERE kind='input_act_evidence' AND workspace=? AND id IN (`+sqlPlaceholders(len(ids))+`) ORDER BY created,id`, args...)
		if err != nil {
			return nil, err
		}
		captures := map[string]actEvidenceDoc{}
		for evidenceRows.Next() {
			var id, scope string
			var raw []byte
			if err := evidenceRows.Scan(&id, &scope, &raw); err != nil {
				evidenceRows.Close()
				return nil, err
			}
			var capture actEvidenceDoc
			if err := contracts.DecodeJSON(raw, &capture); err != nil {
				evidenceRows.Close()
				return nil, err
			}
			if scope != run.workspace {
				evidenceRows.Close()
				return nil, ErrConflict
			}
			captures[id] = capture
		}
		if err := evidenceRows.Err(); err != nil {
			evidenceRows.Close()
			return nil, err
		}
		if err := evidenceRows.Close(); err != nil {
			return nil, err
		}
		for _, input := range inputs {
			capture, ok := captures[input.ID]
			if !ok {
				continue
			}
			fields := decodeInputMemory(input.Body)
			hold, ok := holds[fields.HoldID]
			if !ok {
				continue
			}
			var holdBody contracts.Hold
			if err := contracts.DecodeJSON(hold.doc.Body, &holdBody); err != nil {
				return nil, err
			}
			if capture.SessionID == "" || holdBody.OwnerKind != "run" {
				return nil, ErrConflict
			}
			evidence, err := textEvidenceRefs(capture.EvidenceRefs)
			if err != nil {
				return nil, err
			}
			refs = append(refs, evidence...)
		}
	}
	return refs, nil
}
