package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

const studioCreatedLayout = "2006-01-02T15:04:05.000000000Z"
const studioPageIndexSQL = `CREATE INDEX docs_studio_page ON docs(kind,workspace,created DESC,id DESC)`

const studioHistoryKinds = `'run','case_draft','case_version','network_session'`

// This is an index and a change counter over canonical documents. Triggers
// cover every writer, including evidence savepoints, in its own transaction.
func (s *Store) installStudioHistory(ctx context.Context) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var definition string
	err = tx.QueryRowContext(ctx, "SELECT sql FROM sqlite_master WHERE type='index' AND name='docs_studio_page'").Scan(&definition)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	normalize := func(value string) string {
		return strings.ReplaceAll(strings.Join(strings.Fields(strings.ToUpper(value)), " "), "IF NOT EXISTS ", "")
	}
	if normalize(definition) != normalize(studioPageIndexSQL) {
		if _, err = tx.ExecContext(ctx, "DROP INDEX IF EXISTS docs_studio_page"); err != nil {
			return err
		}
		if err = normalizeStudioCreated(ctx, tx); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, studioPageIndexSQL); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS studio_collection_revision(kind TEXT NOT NULL,workspace TEXT NOT NULL,revision INTEGER NOT NULL,PRIMARY KEY(kind,workspace));
CREATE TRIGGER IF NOT EXISTS studio_collection_insert AFTER INSERT ON docs WHEN NEW.kind IN (`+studioHistoryKinds+`) BEGIN
 INSERT INTO studio_collection_revision VALUES(NEW.kind,NEW.workspace,1) ON CONFLICT(kind,workspace) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS studio_collection_delete AFTER DELETE ON docs WHEN OLD.kind IN (`+studioHistoryKinds+`) BEGIN
 INSERT INTO studio_collection_revision VALUES(OLD.kind,OLD.workspace,1) ON CONFLICT(kind,workspace) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS studio_collection_update AFTER UPDATE OF body,workspace ON docs WHEN NEW.kind IN (`+studioHistoryKinds+`) BEGIN
 INSERT INTO studio_collection_revision VALUES(OLD.kind,OLD.workspace,1) ON CONFLICT(kind,workspace) DO UPDATE SET revision=revision+1;
 INSERT INTO studio_collection_revision SELECT NEW.kind,NEW.workspace,1 WHERE OLD.workspace!=NEW.workspace ON CONFLICT(kind,workspace) DO UPDATE SET revision=revision+1;
END;`)
	if err != nil {
		return err
	}
	return tx.Commit()
}

// Normalize only internal ordering metadata while installing a new index.
// Fixed-width UTC nanoseconds sort chronologically; RFC3339Nano trims zeroes.
// Existing correct indexes skip this work entirely on subsequent starts.
func normalizeStudioCreated(ctx context.Context, tx *sql.Tx) error {
	type timestamp struct{ kind, id, created string }
	afterKind, afterID := "", ""
	for {
		rows, err := tx.QueryContext(ctx, "SELECT kind,id,created FROM docs WHERE (kind,id)>(?,?) ORDER BY kind,id LIMIT 1000", afterKind, afterID)
		if err != nil {
			return err
		}
		batch := []timestamp{}
		for rows.Next() {
			var value timestamp
			if err = rows.Scan(&value.kind, &value.id, &value.created); err != nil {
				rows.Close()
				return err
			}
			batch = append(batch, value)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		if len(batch) == 0 {
			return nil
		}
		for _, value := range batch {
			parsed, err := time.Parse(time.RFC3339Nano, value.created)
			fixed := parsed.UTC().Format(studioCreatedLayout)
			if err != nil || !strings.HasSuffix(value.created, "Z") || value.created != parsed.UTC().Format(time.RFC3339Nano) && value.created != fixed {
				return errors.New("STUDIO_HISTORY_CREATED_INVALID")
			}
			if value.created != fixed {
				if _, err = tx.ExecContext(ctx, "UPDATE docs SET created=? WHERE kind=? AND id=?", fixed, value.kind, value.id); err != nil {
					return err
				}
			}
		}
		last := batch[len(batch)-1]
		afterKind, afterID = last.kind, last.id
	}
}

func studioHistoryKind(kind string) bool {
	return kind == "run" || kind == "case_draft" || kind == "case_version" || kind == "network_session"
}

func (s *Store) StudioRevision(ctx context.Context, kind, workspace string) (int64, error) {
	if !studioHistoryKind(kind) || workspace == "" {
		return 0, errors.New("STUDIO_COLLECTION_INVALID")
	}
	var revision int64
	err := s.reader(ctx).QueryRowContext(ctx, `SELECT coalesce((SELECT revision FROM studio_collection_revision WHERE kind=? AND workspace=?),0)`, kind, workspace).Scan(&revision)
	return revision, err
}

type StudioPosition struct {
	Created string `json:"created"`
	ID      string `json:"id"`
}
type StudioRows struct {
	Items       []json.RawMessage
	DocumentIDs []string // Same order as Items; from storage, never from document bodies.
	Revisions   []int64  // Storage CAS revisions in the same page snapshot.
	Next        *StudioPosition
}

const studioPageSQL = `SELECT created,id,revision,length(body),CASE WHEN length(body)<=? THEN body ELSE NULL END FROM docs INDEXED BY docs_studio_page WHERE kind=? AND workspace=?`

// StudioRows reads only a keyset page, never historical rows before the cursor.
// Oversized documents are detected by SQL without materializing their bodies.
func (s *Store) StudioRows(ctx context.Context, kind, workspace string, after *StudioPosition, limit, maxBytes int) (StudioRows, error) {
	result := StudioRows{Items: []json.RawMessage{}, DocumentIDs: []string{}}
	if !studioHistoryKind(kind) || workspace == "" || limit < 1 || limit > 100 || maxBytes < 4096 {
		return result, errors.New("STUDIO_PAGE_INVALID")
	}
	query := studioPageSQL
	overhead := min(16<<10, maxBytes/2)
	args := []any{maxBytes - overhead, kind, workspace}
	if after != nil {
		if after.Created == "" || after.ID == "" {
			return result, errors.New("STUDIO_PAGE_CURSOR_INVALID")
		}
		query += ` AND (created,id)<(?,?)`
		args = append(args, after.Created, after.ID)
	}
	query += ` ORDER BY created DESC,id DESC LIMIT ?`
	args = append(args, limit+1)
	rows, err := s.reader(ctx).QueryContext(ctx, query, args...)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	used := overhead
	var previous StudioPosition
	for rows.Next() {
		var position StudioPosition
		var size int
		var revision int64
		var body []byte
		if err = rows.Scan(&position.Created, &position.ID, &revision, &size, &body); err != nil {
			return result, err
		}
		if len(result.Items) == limit {
			result.Next = &previous
			break
		}
		if size > maxBytes-overhead {
			if len(result.Items) == 0 {
				return result, errors.New("STUDIO_PAGE_ITEM_TOO_LARGE")
			}
			result.Next = &previous
			break
		}
		encodedID, err := json.Marshal(position.ID)
		if err != nil {
			return result, err
		}
		// A rejected document returns its storage ID instead of its body. Both
		// forms must fit even when malformed JSON is smaller than its ID.
		encodedSize := max(studioJSONSize(body), len(encodedID)+256)
		if encodedSize > maxBytes-overhead {
			if len(result.Items) == 0 {
				return result, errors.New("STUDIO_PAGE_ITEM_TOO_LARGE")
			}
			result.Next = &previous
			break
		}
		if used+encodedSize+1 > maxBytes {
			result.Next = &previous
			break
		}
		result.Items = append(result.Items, json.RawMessage(body))
		result.DocumentIDs = append(result.DocumentIDs, position.ID)
		result.Revisions = append(result.Revisions, revision)
		used += encodedSize + 1
		previous = position
	}
	return result, rows.Err()
}

// encoding/json HTML-escapes raw JSON again when building the RPC envelope.
// Count that expansion without re-encoding or copying historical bodies.
func studioJSONSize(body []byte) int {
	size := len(body)
	for i := 0; i < len(body); i++ {
		switch body[i] {
		case '<', '>', '&':
			size += 5
		case 0xe2:
			if i+2 < len(body) && body[i+1] == 0x80 && (body[i+2] == 0xa8 || body[i+2] == 0xa9) {
				size += 3
				i += 2
			}
		}
	}
	return size
}
