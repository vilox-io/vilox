// Package store owns durable state. Callbacks must not perform external I/O.
package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/vilox-io/vilox/engine/contracts"
	_ "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"
)

var ErrConflict = errors.New("revision conflict")
var ErrNotFound = errors.New("not found")

// Events support live views and short disconnects. Long-running sessions
// must not retain every capture notification until the next Engine start.
// Trim in batches to keep individual event transactions cheap.
const (
	eventWindow       = 16 * 1024
	eventTrimInterval = 512
)

type Store struct {
	DB     *sql.DB
	readDB *sql.DB
	Root   string
	mu     sync.Mutex
	wake   chan struct{}
}
type Doc struct {
	Kind, ID, Workspace string
	Value               any
	Expected            *int64
	CreateOnly          bool
}

func ID(prefix string) string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return prefix + "_" + hex.EncodeToString(b[:])
}
func Now() string { return time.Now().UTC().Format(time.RFC3339Nano) }
func Open(root string) (*Store, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if info, e := os.Lstat(root); e == nil && info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("state root must not be a symlink")
	}
	existing, err := existingStateFormat(root)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	if err = os.Chmod(root, 0700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", sqliteURI(filepath.Join(root, StateFile), url.Values{"mode": {"rwc"}, "_pragma": {"journal_mode(WAL)", "synchronous(NORMAL)", "busy_timeout(5000)", "foreign_keys(ON)"}}))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{DB: db, Root: root, wake: make(chan struct{})}
	if !existing {
		schema := `CREATE TABLE state_format(id INTEGER PRIMARY KEY CHECK(id=1),format TEXT NOT NULL);
 CREATE TABLE docs(kind TEXT NOT NULL,id TEXT NOT NULL,workspace TEXT NOT NULL,body BLOB NOT NULL,revision INTEGER NOT NULL DEFAULT 1,created TEXT NOT NULL,PRIMARY KEY(kind,id));
 CREATE INDEX docs_workspace ON docs(kind,workspace);
 CREATE TABLE events(seq INTEGER PRIMARY KEY AUTOINCREMENT,workspace TEXT NOT NULL,kind TEXT NOT NULL,subject TEXT NOT NULL,body BLOB NOT NULL,at TEXT NOT NULL);
`
		tx, beginErr := db.Begin()
		if beginErr != nil {
			db.Close()
			return nil, beginErr
		}
		if _, err = tx.Exec(schema); err == nil {
			_, err = tx.Exec("INSERT INTO state_format(id,format) VALUES(1,?)", StateFormat)
		}
		if err == nil {
			err = tx.Commit()
		}
		if err != nil {
			tx.Rollback()
			db.Close()
			return nil, err
		}
	}
	for _, f := range []string{StateFile, StateFile + "-wal", StateFile + "-shm"} {
		if err = os.Chmod(filepath.Join(root, f), 0600); err != nil && !os.IsNotExist(err) {
			db.Close()
			return nil, err
		}
	}
	if err = s.openReaders(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}
func (s *Store) Close() error {
	return s.closeDatabases()
}
func (s *Store) Wake() <-chan struct{} { s.mu.Lock(); defer s.mu.Unlock(); return s.wake }
func (s *Store) notify()               { s.mu.Lock(); close(s.wake); s.wake = make(chan struct{}); s.mu.Unlock() }
func (s *Store) Get(ctx context.Context, kind, id string, out any) (int64, error) {
	var b []byte
	var rev int64
	err := s.reader(ctx).QueryRowContext(ctx, "SELECT body,revision FROM docs WHERE kind=? AND id=?", kind, id).Scan(&b, &rev)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, err
	}
	return rev, contracts.DecodeJSON(b, out)
}

// Owner locates a document by its unique ID without loading its contents.
func (s *Store) Owner(ctx context.Context, kind, id string) (string, error) {
	var owner string
	err := s.reader(ctx).QueryRowContext(ctx, "SELECT workspace FROM docs WHERE kind=? AND id=?", kind, id).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return owner, err
}

func (s *Store) GetInWorkspace(ctx context.Context, kind, id, workspace string, out any) (int64, error) {
	var body []byte
	var revision int64
	err := s.reader(ctx).QueryRowContext(ctx, "SELECT body,revision FROM docs WHERE kind=? AND id=? AND workspace=?", kind, id, workspace).Scan(&body, &revision)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, err
	}
	return revision, contracts.DecodeJSON(body, out)
}

func (s *Store) List(ctx context.Context, kind, workspace string) ([]json.RawMessage, error) {
	q := "SELECT body FROM docs WHERE kind=?"
	args := []any{kind}
	if workspace != "" {
		q += " AND workspace=?"
		args = append(args, workspace)
	}
	q += " ORDER BY created,id"
	rows, err := s.reader(ctx).QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []json.RawMessage{}
	for rows.Next() {
		var b []byte
		if err = rows.Scan(&b); err != nil {
			return nil, err
		}
		out = append(out, json.RawMessage(b))
	}
	return out, rows.Err()
}
func (s *Store) Put(ctx context.Context, kind, id, workspace string, value any) error {
	return s.Batch(ctx, []Doc{{Kind: kind, ID: id, Workspace: workspace, Value: value}}, kind+".updated", id, nil)
}

func (s *Store) Delete(ctx context.Context, kind, id string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, "DELETE FROM docs WHERE kind=? AND id=?", kind, id)
	if err != nil {
		return err
	}
	removed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if removed == 0 {
		return ErrNotFound
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.notify()
	return nil
}

func (s *Store) DeleteWorkspace(ctx context.Context, workspace string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, "DELETE FROM docs WHERE workspace=?", workspace)
	if err != nil {
		return err
	}
	removed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if removed == 0 {
		return ErrNotFound
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM events WHERE workspace=?", workspace); err != nil {
		return err
	}
	if err = insertEvent(ctx, tx, "", "workspace.removed", workspace, nil); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.notify()
	return nil
}

func (s *Store) Batch(ctx context.Context, docs []Doc, event, subject string, data any) (result error) {
	return s.batchEvents(ctx, docs, event, subject, data, "")
}

func (s *Store) batchEvents(ctx context.Context, docs []Doc, event, subject string, data any, workspace string) (result error) {
	defer func() { result = s.writeResult(ctx, result) }()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
			result = errors.Join(result, err)
		}
	}()
	docWorkspace, err := s.writeDocuments(ctx, tx, docs)
	if err != nil {
		return err
	}
	if workspace == "" {
		workspace = docWorkspace
	}
	publishEvent := event != "" || len(docs) == 0
	if publishEvent {
		if err = insertEvent(ctx, tx, workspace, event, subject, data); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if publishEvent {
		s.notify()
	}
	return nil
}
func insertEvent(ctx context.Context, tx *sql.Tx, workspace, event, subject string, data any) error {
	if data == nil {
		data = map[string]any{}
	}
	body, err := json.Marshal(data)
	if err != nil {
		return err
	}
	inserted, err := tx.ExecContext(ctx, "INSERT INTO events(workspace,kind,subject,body,at) VALUES(?,?,?,?,?)", workspace, event, subject, body, Now())
	if err != nil {
		return err
	}
	seq, err := inserted.LastInsertId()
	if err != nil {
		return err
	}
	if seq > eventWindow && seq%eventTrimInterval == 0 {
		_, err = tx.ExecContext(ctx, "DELETE FROM events WHERE seq<=?", seq-eventWindow)
	}
	return err
}

func (s *Store) Append(ctx context.Context, workspace, event, subject string, data any) error {
	return s.batchEvents(ctx, nil, event, subject, data, workspace)
}

// AUTOINCREMENT survives both workspace removal and startup resets.
const eventSequence = "COALESCE((SELECT seq FROM sqlite_sequence WHERE name='events'),0)"

func (s *Store) Seq(ctx context.Context) (string, error) {
	var n int64
	err := s.reader(ctx).QueryRowContext(ctx, "SELECT "+eventSequence).Scan(&n)
	return strconv.FormatInt(n, 10), err
}

// Events returns one page and the global position scanned. A negative after
// starts a new subscription at the retained window. A supplied cursor, even
// zero, requests continuity. Scope filters can legitimately leave a page empty.
func (s *Store) Events(ctx context.Context, after int64, workspace string, limit int) ([]contracts.Event, int64, error) {
	tx, err := s.readDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, after, err
	}
	defer tx.Rollback()

	var first sql.NullInt64
	var last int64
	if err = tx.QueryRowContext(ctx, "SELECT MIN(seq),"+eventSequence+" FROM events").Scan(&first, &last); err != nil {
		return nil, after, err
	}
	floor := last
	if first.Valid {
		floor = first.Int64 - 1
	}
	out := []contracts.Event{}
	if after >= 0 && after < floor {
		out = append(out, contracts.Event{
			Seq: strconv.FormatInt(floor, 10), WorkspaceID: workspace, Kind: "engine.events.gap", At: Now(),
			Data: map[string]any{"after": strconv.FormatInt(after, 10), "firstAvailable": strconv.FormatInt(floor+1, 10)},
		})
	}
	scanned := max(after, floor)
	if scanned >= last || len(out) == limit {
		return out, scanned, nil
	}

	q := "SELECT seq,workspace,kind,subject,body,at FROM events WHERE seq>?"
	args := []any{scanned}
	if workspace != "" {
		q += " AND workspace=?"
		args = append(args, workspace)
	}
	q += " ORDER BY seq LIMIT ?"
	args = append(args, limit-len(out))
	rows, err := tx.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, after, err
	}
	defer rows.Close()
	for rows.Next() {
		var e contracts.Event
		var body []byte
		if err = rows.Scan(&scanned, &e.WorkspaceID, &e.Kind, &e.SubjectID, &body, &e.At); err != nil {
			return nil, after, err
		}
		e.Seq = strconv.FormatInt(scanned, 10)
		if err = contracts.DecodeJSON(body, &e.Data); err != nil {
			return nil, after, err
		}
		out = append(out, e)
	}
	if len(out) < limit {
		scanned = last
	}
	return out, scanned, rows.Err()
}

type reader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func (s *Store) reader(ctx context.Context) reader {
	return s.readDB
}

func (s *Store) writeResult(ctx context.Context, err error) error {
	// database/sql rolls back a transaction when its BeginTx context ends.
	// If that rollback wins the race with Commit, Commit returns ErrTxDone
	// rather than the context error. SQLite can also return SQLITE_INTERRUPT
	// when the driver's cancellation interrupts a statement or transaction.
	// Neither means durable storage failed. Preserve successful commits and
	// independent SQL errors even if the caller was canceled before return.
	if canceled := ctx.Err(); canceled != nil {
		var resultCode interface{ Code() int }
		if errors.Is(err, sql.ErrTxDone) || errors.As(err, &resultCode) && resultCode.Code()&0xff == sqlite3.SQLITE_INTERRUPT {
			err = canceled
		}
	}
	return err
}
