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

const plainDocumentUpsertSQL = `INSERT INTO docs(kind,id,workspace,body,created) VALUES(?,?,?,?,?)
 ON CONFLICT(kind,id) DO UPDATE SET body=excluded.body,revision=docs.revision+1 WHERE docs.workspace=excluded.workspace`

const plainDocumentCreateSQL = `INSERT INTO docs(kind,id,workspace,body,created) VALUES(?,?,?,?,?)
 ON CONFLICT(kind,id) DO NOTHING`

func (s *Store) writeDocuments(ctx context.Context, tx *sql.Tx, docs []Doc) (string, error) {
	workspace := ""
	for _, d := range docs {
		if workspace == "" {
			workspace = d.Workspace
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
