package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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

func (s *Store) writeDocuments(ctx context.Context, tx *sql.Tx, memory *memoryTxn, docs []Doc) (string, error) {
	workspace := ""
	for index := 0; index < len(docs); {
		d := docs[index]
		index++
		if workspace == "" {
			workspace = d.Workspace
		}
		if d.Check != nil && !d.ReadOnly {
			return "", errors.New("document condition requires a read-only guard")
		}
		if memoryKind(d.Kind) {
			if err := memory.write(d); err != nil {
				return "", err
			}
			continue
		}
		if plainDocumentWrite(d) && index < len(docs) && plainDocumentWrite(docs[index]) && d.CreateOnly == docs[index].CreateOnly {
			start := index - 1
			for index < len(docs) && plainDocumentWrite(docs[index]) && d.CreateOnly == docs[index].CreateOnly {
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
			if d.Expected == nil && d.Check == nil || d.CreateOnly || d.Value != nil {
				return "", errors.New("read-only guard requires an expected revision or condition and no mutation")
			}
			var revision int64
			var scope string
			var body json.RawMessage
			var err error
			if d.Check == nil {
				err = tx.QueryRowContext(ctx, "SELECT revision,workspace FROM docs WHERE kind=? AND id=?", d.Kind, d.ID).Scan(&revision, &scope)
			} else {
				err = tx.QueryRowContext(ctx, "SELECT revision,workspace,body FROM docs WHERE kind=? AND id=?", d.Kind, d.ID).Scan(&revision, &scope, &body)
			}
			if errors.Is(err, sql.ErrNoRows) {
				return "", ErrConflict
			}
			if err != nil {
				return "", err
			}
			if d.Expected != nil && revision != *d.Expected || scope != d.Workspace {
				return "", ErrConflict
			}
			if d.Check != nil {
				if err := d.Check(body); err != nil {
					return "", &guardRejection{cause: err}
				}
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
			res, e := tx.ExecContext(ctx, plainDocumentCreateSQL, d.Kind, d.ID, d.Workspace, b, time.Now().UTC().Format(documentTimeFormat))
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
