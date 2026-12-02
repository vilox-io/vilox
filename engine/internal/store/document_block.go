package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"
)

const plainDocumentUpsertSQL = `INSERT INTO docs(kind,id,workspace,body,created) VALUES(?,?,?,?,?)
 ON CONFLICT(kind,id) DO UPDATE SET body=excluded.body,revision=docs.revision+1 WHERE docs.workspace=excluded.workspace`

const plainDocumentCreateSQL = `INSERT INTO docs(kind,id,workspace,body,created) VALUES(?,?,?,?,?)
 ON CONFLICT(kind,id) DO NOTHING`

// The body is carried as a JSON string, then decoded straight back to its
// original bytes and BLOB type. It is never parsed/re-encoded as a JSON value.
// Ordering the actual array ordinal preserves repeated document revisions and
// every row trigger. One bind parameter avoids any variable-count assumption.
// Stop at the first scope conflict, as the scalar writer does: a later trigger
// must not replace that expected conflict with a storage failure/fence. Earlier
// valid rows still execute in order, preserving their original error priority.
const documentBlockSQL = `WITH rows(ordinal,kind,id,workspace,body,created) AS MATERIALIZED (
 SELECT row.key,json_extract(row.value,'$[0]'),json_extract(row.value,'$[1]'),json_extract(row.value,'$[2]'),
 CAST(json_extract(row.value,'$[3]') AS BLOB),json_extract(row.value,'$[4]') FROM json_each(?) AS row
), scopes AS MATERIALIZED (
 SELECT ordinal,kind,id,workspace,first_value(workspace) OVER (PARTITION BY kind,id ORDER BY ordinal) AS first_scope FROM rows
), cutoff(ordinal) AS MATERIALIZED (
 SELECT min(r.ordinal) FROM scopes r LEFT JOIN docs d ON d.kind=r.kind AND d.id=r.id
 WHERE r.workspace!=r.first_scope OR (d.id IS NOT NULL AND d.workspace!=r.workspace)
)
INSERT INTO docs(kind,id,workspace,body,created)
 SELECT r.kind,r.id,r.workspace,r.body,r.created FROM rows r CROSS JOIN cutoff c
 WHERE c.ordinal IS NULL OR r.ordinal<c.ordinal ORDER BY r.ordinal
 ON CONFLICT(kind,id) DO UPDATE SET body=excluded.body,revision=docs.revision+1 WHERE docs.workspace=excluded.workspace`

// Journal pages create many immutable rows. The first existing or repeated
// key is a conflict, even when both rows belong to the same workspace.
const documentCreateBlockSQL = `WITH rows(ordinal,kind,id,workspace,body,created) AS MATERIALIZED (
 SELECT row.key,json_extract(row.value,'$[0]'),json_extract(row.value,'$[1]'),json_extract(row.value,'$[2]'),
 CAST(json_extract(row.value,'$[3]') AS BLOB),json_extract(row.value,'$[4]') FROM json_each(?) AS row
), keys AS MATERIALIZED (
 SELECT ordinal,kind,id,row_number() OVER (PARTITION BY kind,id ORDER BY ordinal) AS occurrence FROM rows
), cutoff(ordinal) AS MATERIALIZED (
 SELECT min(r.ordinal) FROM keys r LEFT JOIN docs d ON d.kind=r.kind AND d.id=r.id
 WHERE r.occurrence>1 OR d.id IS NOT NULL
)
INSERT INTO docs(kind,id,workspace,body,created)
 SELECT r.kind,r.id,r.workspace,r.body,r.created FROM rows r CROSS JOIN cutoff c
 WHERE c.ordinal IS NULL OR r.ordinal<c.ordinal ORDER BY r.ordinal
 ON CONFLICT(kind,id) DO NOTHING`

// This bounds additional JSON staging only. Larger documents run as individual
// original statements; neither documents nor caller batches are size limited.
const documentBlockBytes = 1 << 20

func plainDocumentWrite(doc Doc) bool {
	return doc.Kind != "evidence" && !memoryKind(doc.Kind) && doc.Expected == nil && !doc.ReadOnly && !doc.Delete && doc.Check == nil && doc.OwnerGuard == nil
}

// writeDocumentBlock changes statements, not transaction boundaries. Guards,
// conditional writes and evidence-index updates are barriers in writeDocuments.
// modernc's statement Exec recompiles SQLite's complete index/trigger program
// each time, even for a prepared statement, so reuse here is a set operation.
func writeDocumentBlock(ctx context.Context, tx *sql.Tx, docs []Doc) (string, error) {
	singleSQL, blockSQL := plainDocumentUpsertSQL, documentBlockSQL
	if docs[0].CreateOnly {
		singleSQL, blockSQL = plainDocumentCreateSQL, documentCreateBlockSQL
	}
	workspace := ""
	buffer := []byte{'['}
	count := int64(0)
	var single []any
	flush := func() error {
		if count == 0 {
			return nil
		}
		var result sql.Result
		var err error
		if count == 1 {
			result, err = tx.ExecContext(ctx, singleSQL, single...)
		} else {
			buffer = append(buffer, ']')
			result, err = tx.ExecContext(ctx, blockSQL, string(buffer))
		}
		if err != nil {
			return err
		}
		changed, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if changed != count {
			return ErrConflict
		}
		buffer, count, single = buffer[:1], 0, nil
		return nil
	}
	for _, doc := range docs {
		if workspace == "" {
			workspace = doc.Workspace
		}
		body, err := json.Marshal(doc.Value)
		if err != nil {
			if prior := flush(); prior != nil {
				return "", prior
			}
			return "", err
		}
		args := []any{doc.Kind, doc.ID, doc.Workspace, body, time.Now().UTC().Format(documentTimeFormat)}
		if len(body) >= documentBlockBytes {
			if err := flush(); err != nil {
				return "", err
			}
			single, count = args, 1
			if err := flush(); err != nil {
				return "", err
			}
			continue
		}
		row, err := json.Marshal([]any{doc.Kind, doc.ID, doc.Workspace, string(body), args[4]})
		if err != nil {
			if prior := flush(); prior != nil {
				return "", prior
			}
			return "", err
		}
		if len(buffer)+len(row)+2 > documentBlockBytes {
			if err := flush(); err != nil {
				return "", err
			}
		}
		if len(row)+2 > documentBlockBytes {
			single, count = args, 1
			if err := flush(); err != nil {
				return "", err
			}
			continue
		}
		if count != 0 {
			buffer = append(buffer, ',')
		} else {
			single = args
		}
		buffer = append(buffer, row...)
		count++
	}
	return workspace, flush()
}
