package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	sqlite3 "modernc.org/sqlite/lib"
)

// SQLite's driver exposes its numeric result through Code. Exercise that error
// boundary independently of the scheduling race that determines whether the
// driver returns SQLITE_INTERRUPT or the original context error.
type databaseResultError int

func (e databaseResultError) Error() string { return fmt.Sprintf("SQLite result %d", e) }
func (e databaseResultError) Code() int     { return int(e) }

func TestInterruptedWriteRetainsCancellationWithoutQuarantining(t *testing.T) {
	for _, deadline := range []bool{false, true} {
		t.Run(map[bool]string{false: "canceled", true: "deadline"}[deadline], func(t *testing.T) {
			s, err := Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			ctx, cancel := context.WithCancel(context.Background())
			if deadline {
				cancel()
				ctx, cancel = context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
			}
			cancel()
			interrupted := fmt.Errorf("write interrupted: %w", databaseResultError(sqlite3.SQLITE_INTERRUPT))
			if got := s.writeResult(ctx, interrupted); !errors.Is(got, ctx.Err()) || s.DispatchError() != nil {
				t.Fatal("cancellation was misclassified as storage failure", got)
			}
			select {
			case <-s.DurabilityDone():
				t.Fatal("canceled SQLite write stopped unrelated producers")
			default:
			}
			if err := s.Put(context.Background(), "test", "after-interrupt", "w", map[string]any{"ok": true}); err != nil {
				t.Fatal("unrelated write failed after cancellation", err)
			}
		})
	}
}

func TestInterruptWithLiveContextStillQuarantines(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	interrupted := databaseResultError(sqlite3.SQLITE_INTERRUPT)
	if got := s.writeResult(context.Background(), interrupted); got != interrupted || s.DispatchError() == nil {
		t.Fatal("independent interruption with a live context was hidden", got)
	}
}

func TestDurabilityDoneClosesOnceForConcurrentQuarantine(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	done := s.DurabilityDone()
	select {
	case <-done:
		t.Fatal("healthy store reports a durability failure")
	default:
	}
	for _, err := range []error{nil, ErrConflict, ErrEvidenceQuota, context.Canceled, context.DeadlineExceeded} {
		s.writeResult(context.Background(), err)
	}
	select {
	case <-done:
		t.Fatal("normal rejection fenced durable state")
	default:
	}
	var group sync.WaitGroup
	for i := 0; i < 64; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			s.QuarantineWrites(errors.New("concurrent durable failure"))
			s.writeResult(context.Background(), errors.New("concurrent durable failure"))
		}()
	}
	group.Wait()
	select {
	case <-done:
	default:
		t.Fatal("quarantine did not notify blocked producers")
	}
	if s.DispatchError() == nil || done != s.DurabilityDone() {
		t.Fatal("durability state and stable notification disagree")
	}
}

func TestDurabilityDoneSignalsActualIndependentSQLFailure(t *testing.T) {
	var diagnostic bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&diagnostic, nil)))
	defer slog.SetDefault(previous)
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.DB.Exec(`CREATE TRIGGER fail_durability_signal BEFORE INSERT ON events WHEN NEW.kind='signal.failure' BEGIN SELECT RAISE(ABORT,'injected durable write failure'); END;`); err != nil {
		t.Fatal(err)
	}
	if err := s.Append(context.Background(), "w", "signal.failure", "test", nil); err == nil || s.DispatchError() == nil {
		t.Fatal("independent database failure was not fenced", err)
	}
	s.QuarantineWrites(errors.New("later failure"))
	if text := diagnostic.String(); strings.Count(text, "state writes quarantined") != 1 || !strings.Contains(text, "injected durable write failure") || strings.Contains(text, "later failure") {
		t.Fatal("first transaction failure was lost or replaced", text)
	}
	select {
	case <-s.DurabilityDone():
	default:
		t.Fatal("real SQL failure left blocked admission asleep")
	}
}

func TestAutomaticRollbackDoesNotQuarantineHealthyStore(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO docs(kind,id,workspace,body,created) VALUES('test','canceled','w','{}','test')`); err != nil {
		t.Fatal(err)
	}
	cancel()
	// The writer pool has one connection. Acquiring it proves database/sql's
	// automatic rollback returned that connection, without a scheduling sleep.
	connection, err := s.DB.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	connection.Close()
	err = tx.Commit()
	if !errors.Is(err, sql.ErrTxDone) {
		t.Fatal("automatic rollback did not reproduce the observed Commit result", err)
	}
	if got := s.writeResult(ctx, err); !errors.Is(got, context.Canceled) {
		t.Fatal("canceled transaction did not retain cancellation", got)
	}
	if s.DispatchError() != nil {
		t.Fatal("automatic rollback quarantined healthy storage")
	}
	select {
	case <-s.DurabilityDone():
		t.Fatal("canceled transaction stopped unrelated producers")
	default:
	}
	var value map[string]any
	if _, err := s.Get(context.Background(), "test", "canceled", &value); !errors.Is(err, ErrNotFound) {
		t.Fatal("canceled transaction published its document", value, err)
	}
	if err := s.Put(context.Background(), "test", "next", "w", map[string]any{"ok": true}); err != nil {
		t.Fatal("unrelated write failed after a canceled transaction", err)
	}
}

func TestCompletedTransactionWithLiveContextStillQuarantines(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	tx, err := s.DB.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	err = tx.Commit()
	if !errors.Is(err, sql.ErrTxDone) || !errors.Is(s.writeResult(context.Background(), err), sql.ErrTxDone) || s.DispatchError() == nil {
		t.Fatal("transaction misuse with a live context was hidden", err)
	}
}

func TestCancellationDoesNotReplaceIndependentSQLFailure(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, failure := s.DB.ExecContext(ctx, `INSERT INTO missing_table VALUES(1)`)
	if failure == nil {
		t.Fatal("SQL failure was not produced")
	}
	cancel()
	if got := s.writeResult(ctx, failure); got != failure || s.DispatchError() == nil {
		t.Fatal("caller cancellation replaced an independent SQL failure", got)
	}
}

func TestCancellationAfterCommitKeepsSuccessfulWrite(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO docs(kind,id,workspace,body,created) VALUES('test','committed','w','{}','test')`); err != nil {
		t.Fatal(err)
	}
	committed := tx.Commit()
	cancel()
	if committed != nil || s.writeResult(ctx, committed) != nil || s.DispatchError() != nil {
		t.Fatal("completed commit was changed by later cancellation", committed)
	}
	var value map[string]any
	if _, err := s.Get(context.Background(), "test", "committed", &value); err != nil {
		t.Fatal("successful commit lost its document", err)
	}
}

type cancelBeforeDocumentWrite struct {
	cancel context.CancelFunc
	db     *sql.DB
}

func (value cancelBeforeDocumentWrite) MarshalJSON() ([]byte, error) {
	value.cancel()
	connection, err := value.db.Conn(context.Background())
	if err != nil {
		return nil, err
	}
	connection.Close()
	return []byte(`{"pending":true}`), nil
}

func TestCanceledDocumentWriteDoesNotFenceOtherRequests(t *testing.T) {
	for _, grouped := range []bool{false, true} {
		t.Run(map[bool]string{false: "documents", true: "evidence-groups"}[grouped], func(t *testing.T) {
			s, err := Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			doc := Doc{Kind: "test", ID: "canceled", Workspace: "w", Value: cancelBeforeDocumentWrite{cancel: cancel, db: s.DB}}
			if grouped {
				_, err = s.CommitEvidenceGroups(ctx, []EvidenceCommit{{Docs: []Doc{doc}, Guard: EvidenceGuard{Workspace: "w"}}})
			} else {
				err = s.Batch(ctx, []Doc{doc}, "canceled.test", doc.ID, nil)
			}
			if !errors.Is(err, context.Canceled) || s.DispatchError() != nil {
				t.Fatal("canceled writer fenced unrelated requests", err)
			}
			var value map[string]any
			if _, err := s.Get(context.Background(), doc.Kind, doc.ID, &value); !errors.Is(err, ErrNotFound) {
				t.Fatal("canceled writer published its document", value, err)
			}
			if err := s.Put(context.Background(), "test", "next", "w", map[string]any{"ok": true}); err != nil {
				t.Fatal("unrelated request could not write", err)
			}
		})
	}
}
