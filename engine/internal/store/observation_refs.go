package store

import "context"

// Seek only captures belonging to current live holds. Historical captures and
// foreign workspaces never become a scan/decoding cost for retention pressure.
const liveObservationRefsQuery = `SELECT o.id,o.workspace,
json_extract(o.body,'$.obsId'),json_extract(o.body,'$.origin.holdId'),json_extract(o.body,'$.deviceId'),
json_extract(o.body,'$.treeRef'),json_extract(o.body,'$.screenshotRef'),
h.id,h.workspace,json_extract(h.body,'$.holdId'),json_extract(h.body,'$.workspaceId'),json_extract(h.body,'$.deviceId')
FROM (SELECT id,workspace,body FROM docs INDEXED BY docs_runtime_active
WHERE (` + activeRuntimePredicate + `) AND kind='hold' AND workspace=?) h
CROSS JOIN docs o INDEXED BY docs_observation_hold
WHERE o.kind='observation' AND o.workspace=h.workspace AND json_extract(o.body,'$.origin.holdId')=h.id`

func (s *Store) LiveObservationEvidenceRefs(ctx context.Context, workspace string) ([]string, error) {
	rows, err := s.reader(ctx).QueryContext(ctx, liveObservationRefsQuery, workspace)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	// Project identity and evidence IDs only: no full tree, pixels, authored
	// request or collected result is copied into the retention protection set.
	out := []string{}
	for rows.Next() {
		var id, scope, observationID, originHold, device, tree, shot string
		var holdID, holdScope, bodyHold, holdWorkspace, holdDevice string
		if err = rows.Scan(&id, &scope, &observationID, &originHold, &device, &tree, &shot,
			&holdID, &holdScope, &bodyHold, &holdWorkspace, &holdDevice); err != nil {
			return nil, err
		}
		if observationID != id || scope != workspace || originHold != holdID || bodyHold != holdID ||
			holdWorkspace != workspace || holdScope != workspace || device == "" || device != holdDevice || tree == "" || shot == "" {
			return nil, ErrConflict
		}
		out = append(out, tree, shot)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	actRefs, err := s.liveActEvidenceRefs(ctx, workspace)
	return append(out, actRefs...), err
}
