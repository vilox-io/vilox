// Package store owns durable state. Callbacks must not perform external I/O.
package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"dev.vilox/engine/internal/contracts"
	"encoding/hex"
	"encoding/json"
	"errors"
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

type Store struct {
	DB       *sql.DB
	readDB   *sql.DB
	Root     string
	mu       sync.Mutex
	wake     chan struct{}
	memoryMu sync.RWMutex
	memory   map[string]memoryRow
}
type Doc struct {
	Kind, ID, Workspace string
	Value               any
	Expected            *int64
	CreateOnly          bool
	ReadOnly            bool
	// Check validates the current body of a read-only guard in the write
	// transaction. It must be pure: no IO, Store calls or mutations.
	Check func(json.RawMessage) error `json:"-"`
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
	s := &Store{DB: db, Root: root, wake: make(chan struct{}), memory: map[string]memoryRow{}}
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
	if err = s.installRuntimeIndexes(context.Background()); err != nil {
		db.Close()
		return nil, err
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
	if memoryKind(kind) {
		return s.getMemory(kind, id, "", false, out)
	}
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
func (s *Store) GetInWorkspace(ctx context.Context, kind, id, workspace string, out any) (int64, error) {
	if memoryKind(kind) {
		return s.getMemory(kind, id, workspace, true, out)
	}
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
	if memoryKind(kind) {
		return s.listMemory(kind, workspace, nil), nil
	}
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
func (s *Store) Batch(ctx context.Context, docs []Doc, event, subject string, data any) (result error) {
	return s.batchEvents(ctx, docs, event, subject, data, nil)
}

// Device facts are shared, while subscribers are project scoped. Commit the
// fact and each project's notification in one transaction, without changing
// the stored device row's scope or exposing another project's event payload.
func (s *Store) BatchEvents(ctx context.Context, docs []Doc, event, subject string, data any, workspaces []string) error {
	return s.batchEvents(ctx, docs, event, subject, data, workspaces)
}
func (s *Store) batchEvents(ctx context.Context, docs []Doc, event, subject string, data any, workspaces []string) (result error) {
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
	txn := s.beginMemory()
	defer txn.done()
	workspace, err := s.writeDocuments(ctx, tx, txn, docs)
	if err != nil {
		return err
	}
	if data == nil {
		data = map[string]any{}
	}
	b, err := json.Marshal(data)
	if err != nil {
		return err
	}
	// A pure revision guard validates the same transaction without publishing
	// a fictitious change. Real document writes and explicit events still wake
	// subscribers, including writes whose caller supplied an empty event kind.
	publishEvent := event != "" || len(docs) == 0
	for _, doc := range docs {
		publishEvent = publishEvent || !doc.ReadOnly
	}
	if publishEvent {
		if len(workspaces) == 0 {
			workspaces = []string{workspace}
		}
		seen := map[string]bool{}
		for _, scope := range workspaces {
			if seen[scope] {
				continue
			}
			seen[scope] = true
			if _, err = tx.ExecContext(ctx, "INSERT INTO events(workspace,kind,subject,body,at) VALUES(?,?,?,?,?)", scope, event, subject, b, Now()); err != nil {
				return err
			}
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	txn.commit()
	if publishEvent {
		s.notify()
	}
	return nil
}
func (s *Store) Append(ctx context.Context, workspace, event, subject string, data any) error {
	return s.BatchEvents(ctx, nil, event, subject, data, []string{workspace})
}
func (s *Store) Seq(ctx context.Context) (string, error) {
	var n int64
	err := s.reader(ctx).QueryRowContext(ctx, "SELECT COALESCE(MAX(seq),0) FROM events").Scan(&n)
	return strconv.FormatInt(n, 10), err
}
func (s *Store) Events(ctx context.Context, after int64, workspace string, limit int) ([]contracts.Event, error) {
	q := "SELECT seq,workspace,kind,subject,body,at FROM events WHERE seq>?"
	args := []any{after}
	if workspace != "" {
		q += " AND workspace=?"
		args = append(args, workspace)
	}
	q += " ORDER BY seq LIMIT ?"
	args = append(args, limit)
	rows, err := s.reader(ctx).QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []contracts.Event{}
	for rows.Next() {
		var e contracts.Event
		var n int64
		var b []byte
		if err = rows.Scan(&n, &e.WorkspaceID, &e.Kind, &e.SubjectID, &b, &e.At); err != nil {
			return nil, err
		}
		e.Seq = strconv.FormatInt(n, 10)
		if err = contracts.DecodeJSON(b, &e.Data); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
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
