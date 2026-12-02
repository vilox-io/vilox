package store

import (
	"context"
	"dev.vilox/engine/internal/contracts"
)

type observationRefBody struct {
	ObsID  string `json:"obsId"`
	Origin struct {
		HoldID string `json:"holdId"`
	} `json:"origin"`
	DeviceID      string `json:"deviceId"`
	TreeRef       string `json:"treeRef"`
	ScreenshotRef string `json:"screenshotRef"`
}

// LiveObservationEvidenceRefs seeks only captures belonging to current live
// holds. Historical captures and foreign workspaces never become a scan cost
// for retention pressure.
func (s *Store) LiveObservationEvidenceRefs(ctx context.Context, workspace string) ([]string, error) {
	holds := activeMemoryHolds(workspace, s.memoryDocuments(nil, "hold", workspace))
	out := []string{}
	if len(holds) > 0 {
		ids := make([]string, 0, len(holds))
		args := []any{workspace}
		for id := range holds {
			ids = append(ids, id)
			args = append(args, id)
		}
		rows, err := s.reader(ctx).QueryContext(ctx, `SELECT id,workspace,body FROM docs
WHERE kind='observation' AND workspace=? AND json_extract(body,'$.origin.holdId') IN (`+sqlPlaceholders(len(ids))+`)
ORDER BY created,id`, args...)
		if err != nil {
			return nil, err
		}
		// Project identity and evidence IDs only: no full tree, pixels, authored
		// request or collected result is copied into the retention protection set.
		for rows.Next() {
			var id, scope string
			var raw []byte
			if err := rows.Scan(&id, &scope, &raw); err != nil {
				rows.Close()
				return nil, err
			}
			var observation observationRefBody
			if err := contracts.DecodeJSON(raw, &observation); err != nil {
				rows.Close()
				return nil, err
			}
			hold, ok := holds[observation.Origin.HoldID]
			if !ok {
				rows.Close()
				return nil, ErrConflict
			}
			if observation.ObsID != id || scope != workspace || observation.Origin.HoldID != hold.doc.ID ||
				hold.body.HoldID != hold.doc.ID || hold.body.WorkspaceID != workspace || hold.doc.Workspace != workspace ||
				observation.DeviceID == "" || observation.DeviceID != hold.body.DeviceID || observation.TreeRef == "" || observation.ScreenshotRef == "" {
				rows.Close()
				return nil, ErrConflict
			}
			out = append(out, observation.TreeRef, observation.ScreenshotRef)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	actRefs, err := s.liveActEvidenceRefs(ctx, workspace)
	return append(out, actRefs...), err
}
