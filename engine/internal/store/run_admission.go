package store

import (
	"context"
	"encoding/json"
	"errors"

	"dev.vilox/engine/internal/contracts"
)

const admissionHoldOwnersSQL = `SELECT json_extract(body,'$.ownerId')
 FROM docs INDEXED BY docs_hold_device
 WHERE kind='hold' AND json_extract(body,'$.deviceId')=?
 ORDER BY created,id`

// AdmissionHoldOwners returns the owners whose device effects still need their
// original settlement checks. A hold is not returned as an occupancy fact.
func (s *Store) AdmissionHoldOwners(ctx context.Context, device string) ([]string, error) {
	if device == "" {
		return nil, errors.New("ADMISSION_DEVICE_REQUIRED")
	}
	rows, err := s.reader(ctx).QueryContext(ctx, admissionHoldOwnersSQL, device)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	owners := []string{}
	seen := map[string]bool{}
	for rows.Next() {
		var owner string
		if err := rows.Scan(&owner); err != nil {
			return nil, err
		}
		if owner == "" {
			return nil, errors.New("ADMISSION_HOLD_OWNER_REQUIRED")
		}
		if !seen[owner] {
			seen[owner] = true
			owners = append(owners, owner)
		}
	}
	return owners, rows.Err()
}

const admissionInputsSQL = `SELECT body FROM docs INDEXED BY docs_input_unsettled
 WHERE kind='input' AND json_extract(body,'$.settlement') IN ('running','interrupted')
 AND json_extract(body,'$.ownerId') IN (SELECT value FROM json_each(?))
 AND json_extract(body,'$.deviceId')=? ORDER BY created,id`

// AdmissionInputs retains every input that still needs the Authority's original
// release proof, on the same read snapshot as the surrounding admission checks.
func (s *Store) AdmissionInputs(ctx context.Context, device string, owners ...string) ([]json.RawMessage, error) {
	if device == "" {
		return nil, errors.New("ADMISSION_DEVICE_REQUIRED")
	}
	raw, err := admissionOwners(owners)
	if err != nil {
		return nil, err
	}
	rows, err := s.reader(ctx).QueryContext(ctx, admissionInputsSQL, string(raw), device)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []json.RawMessage{}
	for rows.Next() {
		var body []byte
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		result = append(result, json.RawMessage(body))
	}
	return result, rows.Err()
}

type AdmissionClosure struct {
	RootOwner   string
	OwnerDevice string
	Body        json.RawMessage
}

// Root membership is checked from the Run's original attemptIds as well as the
// Attempt's runId. Starting only from runId could hide a damaged live member.
// CROSS JOIN keeps active closures outside the candidate-root/member lookup;
// only related Attempts are fetched, never all historical Attempt documents.
const admissionClosuresSQL = `WITH
 active AS MATERIALIZED (
  SELECT id,body,workspace,created FROM docs INDEXED BY docs_runtime_active
  WHERE (` + activeRuntimePredicate + `) AND kind='closure'
 ),
 roots AS MATERIALIZED (
  SELECT id,body,workspace FROM docs WHERE kind='run'
  AND id IN (SELECT value FROM json_each(?1))
 ),
 members AS MATERIALIZED (
  SELECT r.id AS root_owner,c.body AS closure_body,r.body AS run_body,
   c.workspace AS closure_workspace,r.workspace AS run_workspace,c.created,c.id,
   json_extract(c.body,'$.ownerId') AS attempt_id
  FROM active c CROSS JOIN roots r
  WHERE EXISTS (SELECT 1 FROM json_each(r.body,'$.attemptIds') m
   WHERE m.value=json_extract(c.body,'$.ownerId'))
 )
 SELECT json_extract(c.body,'$.ownerId'),c.body,NULL,NULL,NULL,NULL,NULL,c.created,c.id
 FROM active c WHERE json_extract(c.body,'$.ownerId') IN (SELECT value FROM json_each(?1))
 UNION ALL
 SELECT m.root_owner,m.closure_body,a.body,m.run_body,m.closure_workspace,a.workspace,m.run_workspace,m.created,m.id
 FROM members m LEFT JOIN docs a ON a.kind='attempt' AND a.id=m.attempt_id
 ORDER BY 8,9,1`

// AdmissionClosures preserves cross-workspace ownership and empty-device root
// resources. The caller applies device inheritance and its existing proof rules.
func (s *Store) AdmissionClosures(ctx context.Context, owners ...string) ([]AdmissionClosure, error) {
	raw, err := admissionOwners(owners)
	if err != nil {
		return nil, err
	}
	rows, err := s.reader(ctx).QueryContext(ctx, admissionClosuresSQL, string(raw))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []AdmissionClosure{}
	for rows.Next() {
		var closure AdmissionClosure
		var body, attemptRaw, runRaw []byte
		var closureWorkspace, attemptWorkspace, runWorkspace *string
		var created, id string
		if err := rows.Scan(&closure.RootOwner, &body, &attemptRaw, &runRaw, &closureWorkspace, &attemptWorkspace, &runWorkspace, &created, &id); err != nil {
			return nil, err
		}
		if runRaw != nil {
			if attemptRaw == nil {
				return nil, ErrNotFound
			}
			var attempt contracts.Attempt
			var run contracts.Run
			var resource contracts.ResourceClosure
			for _, document := range []struct {
				raw   []byte
				value any
			}{{attemptRaw, &attempt}, {runRaw, &run}, {body, &resource}} {
				if err := contracts.DecodeJSON(document.raw, document.value); err != nil {
					return nil, err
				}
			}
			if attempt.AttemptID != resource.OwnerID || attempt.RunID != closure.RootOwner || run.RunID != closure.RootOwner || attempt.DeviceID == "" ||
				closureWorkspace == nil || attemptWorkspace == nil || runWorkspace == nil ||
				*closureWorkspace != *runWorkspace || *attemptWorkspace != *runWorkspace || run.WorkspaceID != *runWorkspace {
				return nil, ErrConflict
			}
			closure.OwnerDevice = attempt.DeviceID
		}
		closure.Body = json.RawMessage(body)
		result = append(result, closure)
	}
	return result, rows.Err()
}

func admissionOwners(owners []string) ([]byte, error) {
	if len(owners) == 0 {
		return nil, errors.New("ADMISSION_OWNER_REQUIRED")
	}
	for _, owner := range owners {
		if owner == "" {
			return nil, errors.New("ADMISSION_OWNER_REQUIRED")
		}
	}
	return json.Marshal(owners)
}
