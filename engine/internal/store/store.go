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
	"log/slog"
	_ "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var ErrConflict = errors.New("revision conflict")
var ErrNotFound = errors.New("not found")

type Store struct {
	DB             *sql.DB
	readDB         *sql.DB
	checkpointDB   *sql.DB
	Root           string
	mu             sync.Mutex
	wake           chan struct{}
	failed         atomic.Bool
	durabilityDone chan struct{}
	evidence       EvidenceState
}
type Doc struct {
	Kind, ID, Workspace string
	Value               any
	Expected            *int64
	CreateOnly          bool
	ReadOnly            bool
	Delete              bool
	// Check validates the current body of a read-only guard in the write
	// transaction. It must be pure: no IO, Store calls or mutations.
	Check func(json.RawMessage) error `json:"-"`
	// OwnerGuard binds an existing global document to its current workspace
	// owner. Its pure check and the Expected CAS run in the same write transaction.
	OwnerGuard *DocumentOwnerGuard
}

type DocumentOwnerGuard struct {
	Workspace string
	Check     func(json.RawMessage) error `json:"-"`
}

// GuardedWorkspace grants no creation, deletion or unguarded global write.
// The owner check must establish this workspace from the current document body.
func (d Doc) GuardedWorkspace() string {
	if d.OwnerGuard == nil || d.OwnerGuard.Workspace == "" || d.OwnerGuard.Check == nil || d.Workspace != "" ||
		d.Kind == "" || d.ID == "" || d.Expected == nil || d.CreateOnly || d.Delete ||
		d.ReadOnly && d.Value != nil || !d.ReadOnly && d.Value == nil {
		return ""
	}
	return d.OwnerGuard.Workspace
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
	db, err := sql.Open("sqlite", sqliteURI(filepath.Join(root, "state.sqlite"), url.Values{"mode": {"rwc"}, "_pragma": {"journal_mode(WAL)", "synchronous(FULL)", "fullfsync(ON)", "busy_timeout(5000)", "foreign_keys(ON)", "secure_delete(OFF)", "wal_autocheckpoint(0)"}}))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{DB: db, Root: root, wake: make(chan struct{}), durabilityDone: make(chan struct{}), evidence: EvidenceState{Leases: map[string]int{}}}
	if err = verifyWriterSettings(db); err != nil {
		db.Close()
		return nil, err
	}
	if !existing {
		schema := `CREATE TABLE state_format(id INTEGER PRIMARY KEY CHECK(id=1),format TEXT NOT NULL);
 CREATE TABLE docs(kind TEXT NOT NULL,id TEXT NOT NULL,workspace TEXT NOT NULL,body BLOB NOT NULL,revision INTEGER NOT NULL DEFAULT 1,created TEXT NOT NULL,PRIMARY KEY(kind,id));
 CREATE INDEX docs_workspace ON docs(kind,workspace);
 CREATE TABLE events(seq INTEGER PRIMARY KEY AUTOINCREMENT,workspace TEXT NOT NULL,kind TEXT NOT NULL,subject TEXT NOT NULL,body BLOB NOT NULL,at TEXT NOT NULL);
 CREATE TABLE requests(principal TEXT NOT NULL,workspace TEXT NOT NULL,method TEXT NOT NULL,id TEXT NOT NULL,payload_hash TEXT NOT NULL,status TEXT NOT NULL,result BLOB,created INTEGER NOT NULL,PRIMARY KEY(principal,workspace,method,id));`
		tx, beginErr := db.Begin()
		if beginErr != nil {
			db.Close()
			return nil, beginErr
		}
		if _, err = tx.Exec(schema + evidenceObjectsSchema); err == nil {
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
	if err = s.verifyProjectionSchema(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err = s.installStudioHistory(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err = s.installOwnerIndexes(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err = s.installInputState(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err = s.installAppInstallHistoryIndexes(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err = s.installRunTrace(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err = s.installPrincipalIndex(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err = s.installNetworkIndex(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err = s.installNetworkRuleReportIndexes(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err = s.installEndpointIndexes(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err = s.installRuntimeIndexes(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err = s.installRecoveryIndexes(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err = s.installEvidenceIndex(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err = s.installNetworkTransportEvidenceReferences(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	for _, f := range []string{"state.sqlite", "state.sqlite-wal", "state.sqlite-shm"} {
		if err = os.Chmod(filepath.Join(root, f), 0600); err != nil && !os.IsNotExist(err) {
			db.Close()
			return nil, err
		}
	}
	if !existing {
		if err = syncStateDirectory(root); err == nil {
			err = syncStateDirectory(filepath.Dir(root))
		}
		if err != nil {
			db.Close()
			return nil, err
		}
	}
	if err = s.openReaders(); err != nil {
		db.Close()
		return nil, err
	}
	if err = s.openWALCheckpointer(); err != nil {
		return nil, errors.Join(err, s.closeDatabases())
	}
	return s, nil
}
func (s *Store) Close() error {
	s.evidence.Gate.Lock()
	s.evidence.Closing = true
	publisher := s.evidence.Publisher
	if publisher != nil {
		publisher.StopAdmission()
	}
	s.evidence.Gate.Unlock()
	if publisher != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := publisher.Close(ctx); err != nil {
			if !publisher.Drained() {
				return err
			}
			return errors.Join(err, s.closeDatabases())
		}
	}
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
func (s *Store) DeleteDoc(ctx context.Context, kind, id string) error {
	_, err := s.DB.ExecContext(ctx, "DELETE FROM docs WHERE kind=? AND id=?", kind, id)
	return s.writeResult(ctx, err)
}
func (s *Store) Batch(ctx context.Context, docs []Doc, event, subject string, data any) (result error) {
	return s.batchEvents(ctx, docs, event, subject, data, nil, nil)
}

// Device facts are shared, while subscribers are project scoped. Commit the
// fact and each project's notification in one transaction, without changing
// the stored device row's scope or exposing another project's event payload.
func (s *Store) BatchEvents(ctx context.Context, docs []Doc, event, subject string, data any, workspaces []string) error {
	return s.batchEvents(ctx, docs, event, subject, data, workspaces, nil)
}
func (s *Store) batchEvents(ctx context.Context, docs []Doc, event, subject string, data any, workspaces []string, evidenceGuard *EvidenceGuard) (result error) {
	defer func() { result = s.writeResult(ctx, result) }()
	if evidenceGuard == nil && changesEvidence(docs) {
		s.evidence.Gate.Lock()
		defer s.evidence.Gate.Unlock()
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
			s.QuarantineWrites(err)
			result = errors.Join(result, err)
		}
	}()
	if evidenceGuard != nil && evidenceGuard.ReferenceRevision != nil {
		var actual int64
		if err := tx.QueryRowContext(ctx, "SELECT coalesce((SELECT revision FROM evidence_reference_revision WHERE workspace=?),0)", evidenceGuard.Workspace).Scan(&actual); err != nil {
			return err
		}
		if actual != *evidenceGuard.ReferenceRevision {
			return ErrConflict
		}
	}
	workspace, err := s.writeDocuments(ctx, tx, docs)
	if err != nil {
		return err
	}
	if evidenceGuard != nil && evidenceGuard.QuotaBytes != nil {
		var usage int64
		if err := tx.QueryRowContext(ctx, "SELECT coalesce((SELECT bytes FROM evidence_workspace_usage WHERE workspace=?),0)", evidenceGuard.Workspace).Scan(&usage); err != nil {
			return err
		}
		if usage > *evidenceGuard.QuotaBytes {
			return ErrEvidenceQuota
		}
	}
	if evidenceGuard != nil {
		if err = s.collectEvidenceObjects(ctx, tx, evidenceGuard.CollectObjects); err != nil {
			return err
		}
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
	publishEvent := evidenceGuard != nil || event != "" || len(docs) == 0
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
	reconcile := func() {}
	if changesEvidence(docs) {
		reconcile, err = s.pendingReservationUpdate(ctx, tx)
		if err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	reconcile()
	if publishEvent {
		s.notify()
	}
	return nil
}
func (s *Store) Append(ctx context.Context, workspace, event, subject string, data any) error {
	return s.Batch(ctx, []Doc{{Kind: "audit", ID: ID("audit"), Workspace: workspace, Value: map[string]any{"event": event, "subject": subject, "at": Now(), "data": data}}}, event, subject, data)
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

// BeginRequest reserves an immutable intent before the mutation. Pending intents never reexecute.
func (s *Store) BeginRequest(ctx context.Context, principal, workspace, method, id, hash string) (json.RawMessage, bool, error) {
	return s.beginRequest(ctx, principal, workspace, method, id, hash, false)
}

// BeginWorkspaceRequest checks active metadata in the receipt transaction.
// The caller's workspace gate covers dispatch through receipt completion.
func (s *Store) BeginWorkspaceRequest(ctx context.Context, principal, workspace, method, id, hash string, requireActive bool) (json.RawMessage, bool, error) {
	return s.beginRequest(ctx, principal, workspace, method, id, hash, requireActive)
}

func (s *Store) beginRequest(ctx context.Context, principal, workspace, method, id, hash string, requireActive bool) (json.RawMessage, bool, error) {
	if err := s.DispatchError(); err != nil {
		return nil, false, err
	}
	p := strings.SplitN(id, ":", 2)
	if len(p) != 2 || len(p[1]) < 16 {
		return nil, false, errors.New("INVALID_REQUEST_ID")
	}
	stamp, err := strconv.ParseInt(p[0], 10, 64)
	if err != nil {
		return nil, false, errors.New("INVALID_REQUEST_ID")
	}
	now := time.Now().UnixMilli()
	if stamp > now+5*60*1000 {
		return nil, false, errors.New("REQUEST_IN_FUTURE")
	}
	if stamp < now-24*60*60*1000 {
		return nil, false, errors.New("REQUEST_EXPIRED")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()
	var old, status string
	var result []byte
	err = tx.QueryRowContext(ctx, "SELECT payload_hash,status,result FROM requests WHERE principal=? AND workspace=? AND method=? AND id=?", principal, workspace, method, id).Scan(&old, &status, &result)
	if err == nil {
		if old != hash {
			return nil, false, errors.New("IDEMPOTENCY_CONFLICT")
		}
		if status != "complete" {
			return nil, false, errors.New("REQUEST_PENDING_RECONCILIATION")
		}
		return json.RawMessage(result), false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, false, err
	}
	if requireActive && workspace != "" {
		if err := requireActiveWorkspace(ctx, tx, workspace); err != nil {
			return nil, false, err
		}
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO requests(principal,workspace,method,id,payload_hash,status,created) VALUES(?,?,?,?,?,'pending',?)", principal, workspace, method, id, hash, stamp); err != nil {
		return nil, false, err
	}
	if err = tx.Commit(); err != nil {
		return nil, false, err
	}
	return nil, true, nil
}
func (s *Store) FinishRequest(ctx context.Context, principal, workspace, method, id string, response any) error {
	b, err := json.Marshal(response)
	if err != nil {
		return err
	}
	res, err := s.DB.ExecContext(ctx, "UPDATE requests SET status='complete',result=? WHERE principal=? AND workspace=? AND method=? AND id=? AND status='pending'", b, principal, workspace, method, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if n != 1 && err == nil {
		return ErrConflict
	}
	return err
}

// Snapshot gives pure read callbacks one SQLite view and an asOf from that SAME view.
type reader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}
type snapshotKey struct{}

func (s *Store) reader(ctx context.Context) reader {
	if tx, ok := ctx.Value(snapshotKey{}).(*sql.Tx); ok {
		return tx
	}
	return s.readDB
}
func (s *Store) Snapshot(ctx context.Context, read func(context.Context) (any, error)) (any, string, error) {
	tx, e := s.readDB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if e != nil {
		return nil, "", e
	}
	defer tx.Rollback()
	scope := context.WithValue(ctx, snapshotKey{}, tx)
	seq, e := s.Seq(scope)
	if e != nil {
		return nil, "", e
	}
	value, e := read(scope)
	if e != nil {
		return nil, "", e
	}
	if e = tx.Commit(); e != nil {
		return nil, "", e
	}
	return value, seq, nil
}

// RequestStatus is read-only and remains queryable after the resubmission window.
func (s *Store) RequestStatus(ctx context.Context, principal, workspace, method, id string) (any, error) {
	var state string
	var result []byte
	var created int64
	err := s.DB.QueryRowContext(ctx, "SELECT status,result,created FROM requests WHERE principal=? AND workspace=? AND method=? AND id=?", principal, workspace, method, id).Scan(&state, &result, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var decoded any
	if len(result) > 0 {
		if err = contracts.DecodeJSON(result, &decoded); err != nil {
			return nil, err
		}
	}
	return map[string]any{"status": state, "result": decoded, "createdAt": strconv.FormatInt(created, 10), "resubmissionExpired": time.Now().UnixMilli()-created > 24*60*60*1000}, nil
}

// CompactRequests scans a bounded page without borrowing the writer. The
// writer visits only the selected row IDs and rechecks their eligibility.
func (s *Store) CompactRequests(ctx context.Context, now time.Time, after int64) (int64, error) {
	const scanLimit, writeLimit = 1024, 32
	cutoff := now.Add(-7 * 24 * time.Hour).UnixMilli()
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT rowid, status='complete' AND created<? FROM requests
		WHERE rowid>? ORDER BY rowid LIMIT ?`, cutoff, after, scanLimit)
	if err != nil {
		return after, err
	}
	defer rows.Close()

	next, scanned := after, 0
	targets := make([]int64, 0, writeLimit)
	for len(targets) < writeLimit && rows.Next() {
		var eligible bool
		if err := rows.Scan(&next, &eligible); err != nil {
			return after, err
		}
		scanned++
		if eligible {
			targets = append(targets, next)
		}
	}
	if err := rows.Err(); err != nil {
		return after, err
	}
	if err := rows.Close(); err != nil {
		return after, err
	}
	if len(targets) > 0 {
		ids, err := json.Marshal(targets)
		if err != nil {
			return after, err
		}
		if _, err := s.DB.ExecContext(ctx, `
			UPDATE requests SET status='tombstone',result=NULL
			WHERE rowid IN (SELECT value FROM json_each(?))
			AND status='complete' AND created<?`, string(ids), cutoff); err != nil {
			return after, err
		}
	}
	if scanned < scanLimit && len(targets) < writeLimit {
		// A later pass can pick up requests that completed after this scan.
		next = 0
	}
	return next, nil
}

func (s *Store) writeResult(ctx context.Context, err error) error {
	err = DeviceRoutePortError(err)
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
	if err != nil && !onlyGuardRejections(err) && !errors.Is(err, ErrConflict) && !errors.Is(err, ErrDeviceRoutePortBusy) && !errors.Is(err, ErrEvidenceQuota) && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		s.QuarantineWrites(err)
	}
	return err
}

// Once a durable write failed, no new external operation is admitted in this host
// instance. Readback and closure receipts remain available; restart verifies SQLite.
func (s *Store) DispatchError() error {
	if s.failed.Load() {
		return errors.New("STUDIO_DURABILITY_UNAVAILABLE")
	}
	return nil
}

// DurabilityDone closes when this store can no longer admit durable writes.
// Waiting producers use the notification rather than polling DispatchError.
func (s *Store) DurabilityDone() <-chan struct{} { return s.durabilityDone }

func (s *Store) QuarantineWrites(cause error) {
	if s.failed.CompareAndSwap(false, true) {
		slog.Error("state writes quarantined", "error", cause)
		close(s.durabilityDone)
	}
}
