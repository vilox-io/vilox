package store

import (
	"context"
	"dev.vilox/engine/internal/contracts"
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
END;
CREATE TRIGGER IF NOT EXISTS act_input_references_insert AFTER INSERT ON docs WHEN NEW.kind='input' AND json_extract(NEW.body,'$.operation')='act' AND NEW.workspace!='' BEGIN
 INSERT INTO evidence_reference_revision VALUES(NEW.workspace,1) ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS act_input_references_update AFTER UPDATE ON docs WHEN NEW.kind='input' AND json_extract(NEW.body,'$.operation')='act' AND NEW.workspace!='' BEGIN
 INSERT INTO evidence_reference_revision VALUES(NEW.workspace,1) ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS act_input_references_delete AFTER DELETE ON docs WHEN OLD.kind='input' AND json_extract(OLD.body,'$.operation')='act' AND OLD.workspace!='' BEGIN
 INSERT INTO evidence_reference_revision VALUES(OLD.workspace,1) ON CONFLICT(workspace) DO UPDATE SET revision=revision+1;
END;`

const liveActEvidenceRefsQuery = `SELECT a.id,json_extract(a.body,'$.inputId'),a.workspace,json_extract(a.body,'$.holdId'),json_extract(a.body,'$.deviceId'),
h.id,json_extract(h.body,'$.holdId'),json_extract(h.body,'$.deviceId'),json_extract(h.body,'$.workspaceId'),r.value,r.type
FROM (SELECT id,workspace,body FROM docs INDEXED BY docs_runtime_active WHERE (` + activeRuntimePredicate + `) AND kind='hold' AND workspace=?) h
CROSS JOIN docs a INDEXED BY docs_act_evidence_hold JOIN json_each(a.body,'$.evidenceRefs') r
WHERE a.kind='input_act_evidence' AND a.workspace=h.workspace AND json_extract(a.body,'$.holdId')=+h.id`

func (s *Store) liveActEvidenceRefs(ctx context.Context, workspace string) ([]string, error) {
	rows, err := s.reader(ctx).QueryContext(ctx, liveActEvidenceRefsQuery, workspace)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	refs := []string{}
	for rows.Next() {
		var id, bodyID, scope, hold, device, holdID, bodyHold, holdDevice, holdWorkspace, ref, kind string
		if err := rows.Scan(&id, &bodyID, &scope, &hold, &device, &holdID, &bodyHold, &holdDevice, &holdWorkspace, &ref, &kind); err != nil {
			return nil, err
		}
		if id != bodyID || scope != workspace || hold != holdID || bodyHold != holdID || holdWorkspace != workspace || device == "" || device != holdDevice || kind != "text" || ref == "" {
			return nil, ErrConflict
		}
		refs = append(refs, ref)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	runRefs, err := s.liveRunActEvidenceRefs(ctx, workspace)
	return append(refs, runRefs...), err
}

// Unary + removes the TEXT affinity of docs.id, allowing SQLite to search
// the JSON expression index using the exact string identity.
// A released hold can precede attempt/report handoff. Follow only unsealed
// runs and their indexed original inputs; sealed history gains no GC pin.
const liveRunActEvidenceRefsQuery = `SELECT u.id,u.body,i.id,i.body,a.id,a.body,h.body,r.value,r.type
FROM (SELECT id,workspace,body FROM docs INDEXED BY docs_runtime_active WHERE (` + activeRuntimePredicate + `) AND kind='run' AND workspace=?) u
CROSS JOIN docs i INDEXED BY docs_input_owner
JOIN docs a ON a.kind='input_act_evidence' AND a.id=i.id AND a.workspace=u.workspace
JOIN docs h ON h.kind='hold' AND h.id=json_extract(i.body,'$.holdId') AND h.workspace=u.workspace
JOIN json_each(a.body,'$.evidenceRefs') r
WHERE i.kind='input' AND json_extract(i.body,'$.ownerId')=+u.id AND i.workspace=u.workspace AND json_extract(i.body,'$.operation')='act'`

func (s *Store) liveRunActEvidenceRefs(ctx context.Context, workspace string) ([]string, error) {
	rows, err := s.reader(ctx).QueryContext(ctx, liveRunActEvidenceRefsQuery, workspace)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	refs := []string{}
	for rows.Next() {
		var runID, inputID, captureID, ref, kind string
		var runRaw, inputRaw, captureRaw, holdRaw []byte
		if err := rows.Scan(&runID, &runRaw, &inputID, &inputRaw, &captureID, &captureRaw, &holdRaw, &ref, &kind); err != nil {
			return nil, err
		}
		var run contracts.Run
		var input contracts.NativeInput
		var hold contracts.Hold
		var capture struct {
			InputID   string `json:"inputId"`
			HoldID    string `json:"holdId"`
			DeviceID  string `json:"deviceId"`
			SessionID string `json:"sessionId"`
		}
		for _, target := range []struct {
			raw   []byte
			value any
		}{{runRaw, &run}, {inputRaw, &input}, {captureRaw, &capture}, {holdRaw, &hold}} {
			if err := contracts.DecodeJSON(target.raw, target.value); err != nil {
				return nil, err
			}
		}
		deviceAllowed := false
		for _, id := range run.DeviceIDs {
			if id == input.DeviceID {
				deviceAllowed = true
			}
		}
		if run.RunID != runID || run.WorkspaceID != workspace || run.SealedAt != "" || input.InputID != inputID || input.OwnerID != runID || input.Operation != "act" || captureID != inputID || capture.InputID != inputID || capture.HoldID != input.HoldID || capture.DeviceID != input.DeviceID || capture.SessionID == "" || capture.SessionID != input.SessionID || hold.HoldID != input.HoldID || hold.WorkspaceID != workspace || hold.OwnerKind != "run" || hold.OwnerID != runID || hold.DeviceID != input.DeviceID || hold.Epoch != input.Epoch || !deviceAllowed || kind != "text" || ref == "" {
			return nil, ErrConflict
		}
		refs = append(refs, ref)
	}
	return refs, rows.Err()
}
