package store

import (
	"context"
	"database/sql"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Fixed precision makes the persisted creation key sort chronologically.
const documentTimeFormat = "2006-01-02T15:04:05.000000000Z"

// EventData is a new event within the same transaction as its documents.
// Sequence/time are assigned by Store after all per-job guards pass.
type EventData struct {
	Workspace, Kind, Subject string
	Data                     any
}
type EvidenceCommitResult struct {
	Err  error
	Flow *contracts.Flow
}
type EvidenceCommit struct {
	InitialFlow *InitialNetworkFlow
	Docs        []Doc
	Events      []EventData
	Guard       EvidenceGuard
	Objects     []EvidenceObject
}

func (s *Store) writeDocuments(ctx context.Context, tx *sql.Tx, docs []Doc) (string, error) {
	workspace := ""
	for index := 0; index < len(docs); {
		d := docs[index]
		index++
		if workspace == "" {
			workspace = d.Workspace
		}
		if plainDocumentUpsert(d) && index < len(docs) && plainDocumentUpsert(docs[index]) {
			start := index - 1
			for index < len(docs) && plainDocumentUpsert(docs[index]) {
				index++
			}
			scope, err := writeDocumentBlock(ctx, tx, docs[start:index])
			if err != nil {
				return "", err
			}
			if workspace == "" {
				workspace = scope
			}
			continue
		}
		if d.ReadOnly {
			if d.Expected == nil || d.CreateOnly || d.Value != nil || d.Delete {
				return "", errors.New("read-only revision guard requires only an expected revision")
			}
			var revision int64
			var scope string
			err := tx.QueryRowContext(ctx, "SELECT revision,workspace FROM docs WHERE kind=? AND id=?", d.Kind, d.ID).Scan(&revision, &scope)
			if errors.Is(err, sql.ErrNoRows) {
				return "", ErrConflict
			}
			if err != nil {
				return "", err
			}
			if revision != *d.Expected || scope != d.Workspace {
				return "", ErrConflict
			}
			continue
		}
		if d.Delete {
			if d.Expected == nil || d.CreateOnly || d.Value != nil || d.Workspace == "" {
				return "", errors.New("scoped deletion requires an expected revision and no replacement")
			}
			result, err := tx.ExecContext(ctx, "DELETE FROM docs WHERE kind=? AND id=? AND workspace=? AND revision=?", d.Kind, d.ID, d.Workspace, *d.Expected)
			if err != nil {
				return "", err
			}
			count, err := result.RowsAffected()
			if err != nil {
				return "", err
			}
			if count != 1 {
				return "", ErrConflict
			}
			continue
		}
		b, e := json.Marshal(d.Value)
		if e != nil {
			return "", e
		}
		if d.CreateOnly {
			if d.Expected != nil {
				return "", errors.New("document cannot require creation and an existing revision")
			}
			res, e := tx.ExecContext(ctx, "INSERT INTO docs(kind,id,workspace,body,created) VALUES(?,?,?,?,?) ON CONFLICT(kind,id) DO NOTHING", d.Kind, d.ID, d.Workspace, b, time.Now().UTC().Format(documentTimeFormat))
			if e != nil {
				return "", e
			}
			count, e := res.RowsAffected()
			if e != nil {
				return "", e
			}
			if count != 1 {
				return "", ErrConflict
			}
		} else if d.Expected != nil {
			res, e := tx.ExecContext(ctx, "UPDATE docs SET body=?,revision=revision+1 WHERE kind=? AND id=? AND workspace=? AND revision=?", b, d.Kind, d.ID, d.Workspace, *d.Expected)
			if e != nil {
				return "", e
			}
			n, e := res.RowsAffected()
			if e != nil {
				return "", e
			}
			if n != 1 {
				return "", ErrConflict
			}
		} else {
			result, e := tx.ExecContext(ctx, plainDocumentUpsertSQL, d.Kind, d.ID, d.Workspace, b, time.Now().UTC().Format(documentTimeFormat))
			if e != nil {
				return "", e
			}
			count, e := result.RowsAffected()
			if e != nil {
				return "", e
			}
			if count != 1 {
				return "", ErrConflict
			}
		}
		if d.Kind == "evidence" {
			var actualWorkspace string
			if err := tx.QueryRowContext(ctx, "SELECT workspace FROM docs WHERE kind='evidence' AND id=?", d.ID).Scan(&actualWorkspace); err != nil {
				return "", err
			}
			if err := writeEvidenceIndex(ctx, tx, d.ID, actualWorkspace, b); err != nil {
				return "", err
			}
		}
	}
	return workspace, nil
}

func writeEvents(ctx context.Context, tx *sql.Tx, events []EventData) error {
	for _, event := range events {
		data := event.Data
		if data == nil {
			data = map[string]any{}
		}
		raw, err := json.Marshal(data)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO events(workspace,kind,subject,body,at) VALUES(?,?,?,?,?)", event.Workspace, event.Kind, event.Subject, raw, Now()); err != nil {
			return err
		}
	}
	return nil
}

// CommitEvidenceGroups runs while EvidenceState.Gate is held. Expected policy,
// quota and retention conflicts roll back only their own job. A singleton
// owns the whole transaction; only shared transactions need inner savepoints.
// No job is acknowledged before the FULL WAL commit. A storage failure aborts
// the whole group and fences future effects; there is no optimistic success path.
func (s *Store) CommitEvidenceGroups(ctx context.Context, groups []EvidenceCommit) (results []EvidenceCommitResult, result error) {
	defer func() { result = s.writeResult(ctx, result) }()
	results = make([]EvidenceCommitResult, len(groups))
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	isolate := len(groups) > 1
	for index, group := range groups {
		name := fmt.Sprintf("evidence_job_%d", index)
		if isolate {
			if _, err = tx.ExecContext(ctx, "SAVEPOINT "+name); err != nil {
				return nil, err
			}
		}
		apply := func() error {
			if group.Guard.Workspace == "" {
				return errors.New("EVIDENCE_WORKSPACE_REQUIRED")
			}
			if group.Guard.ReferenceRevision != nil {
				var actual int64
				if err := tx.QueryRowContext(ctx, "SELECT coalesce((SELECT revision FROM evidence_reference_revision WHERE workspace=?),0)", group.Guard.Workspace).Scan(&actual); err != nil {
					return err
				}
				if actual != *group.Guard.ReferenceRevision {
					return ErrConflict
				}
			}
			if err := s.writeEvidenceObjects(ctx, tx, group.Objects); err != nil {
				return err
			}
			if _, err := s.writeDocuments(ctx, tx, group.Docs); err != nil {
				return err
			}
			if group.InitialFlow != nil {
				flow, e := s.writeInitialNetworkFlow(ctx, tx, group.Guard.Workspace, *group.InitialFlow)
				if e != nil {
					return e
				}
				results[index].Flow = &flow
			}
			if group.Guard.QuotaBytes != nil {
				var usage int64
				if err := tx.QueryRowContext(ctx, "SELECT coalesce((SELECT bytes FROM evidence_workspace_usage WHERE workspace=?),0)", group.Guard.Workspace).Scan(&usage); err != nil {
					return err
				}
				if usage > *group.Guard.QuotaBytes {
					return ErrEvidenceQuota
				}
			}
			return writeEvents(ctx, tx, group.Events)
		}
		jobErr := apply()
		if jobErr != nil {
			if !errors.Is(jobErr, ErrConflict) && !errors.Is(jobErr, ErrEvidenceQuota) {
				return nil, jobErr
			}
			if !isolate {
				if err = tx.Rollback(); err != nil {
					return nil, err
				}
				results[index] = EvidenceCommitResult{Err: jobErr}
				s.notify()
				return results, nil
			}
			if _, err = tx.ExecContext(ctx, "ROLLBACK TO "+name); err != nil {
				return nil, err
			}
			results[index] = EvidenceCommitResult{Err: jobErr}
		}
		if isolate {
			if _, err = tx.ExecContext(ctx, "RELEASE "+name); err != nil {
				return nil, err
			}
		}
	}
	reconcile, err := s.pendingReservationUpdate(ctx, tx)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	reconcile()
	s.notify()
	return results, nil
}
