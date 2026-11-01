package evidence

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

type failedArchiveReport struct {
	inspect func()
	cause   error
}

func (r failedArchiveReport) MarshalJSON() ([]byte, error) {
	if r.inspect != nil {
		r.inspect()
	}
	return nil, r.cause
}

func exportFailure(t *testing.T, archive contracts.ReportArchive, err, errorCause error) *ExportFailure {
	t.Helper()
	var failure *ExportFailure
	if err == nil || !errors.As(err, &failure) || archive.ArchiveID != "" || !errors.Is(err, errorCause) {
		t.Fatalf("lost export failure identity or cause: archive=%+v failure=%+v error=%v", archive, failure, err)
	}
	return failure
}
func creatingArchiveForRun(t *testing.T, s *Store, runID string) archiveRecord {
	t.Helper()
	rows, err := s.DB.List(context.Background(), "report_archive", "w")
	if err != nil {
		t.Fatal(err)
	}
	found := []archiveRecord{}
	for _, raw := range rows {
		var record archiveRecord
		if err = json.Unmarshal(raw, &record); err != nil {
			t.Fatal(err)
		}
		if record.Archive.RunID == runID {
			found = append(found, record)
		}
	}
	if len(found) != 1 || found[0].State != "creating" || !validArchiveID(found[0].Archive.ArchiveID) {
		t.Fatalf("expected one durable creating intent: %+v", found)
	}
	return found[0]
}
func archiveAbsent(t *testing.T, s *Store, id string) {
	t.Helper()
	var record archiveRecord
	if _, err := s.DB.GetScoped(context.Background(), "report_archive", id, "w", &record); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("reservation remains", record, err)
	}
	if _, err := os.Lstat(s.archivePath(id)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("archive path remains", id, err)
	}
}
func rejectArchiveDeletion(t *testing.T, s *Store) {
	t.Helper()
	_, err := s.DB.DB.ExecContext(context.Background(), `CREATE TRIGGER reject_export_failure_cleanup BEFORE DELETE ON docs WHEN OLD.kind='report_archive' AND json_extract(OLD.body,'$.archive.runId')='failed-run' BEGIN SELECT RAISE(ABORT,'injected archive cleanup database failure'); END;`)
	if err != nil {
		t.Fatal(err)
	}
}
func allowArchiveDeletion(t *testing.T, s *Store) {
	t.Helper()
	if _, err := s.DB.DB.ExecContext(context.Background(), `DROP TRIGGER reject_export_failure_cleanup`); err != nil {
		t.Fatal(err)
	}
}

func TestExportFailureBeforeReservationConfirmsNoRequestResource(t *testing.T) {
	s, report, _ := exportFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	archive, err := s.ExportDownload(ctx, "w", "never-dispatched", "reader", report)
	failure := exportFailure(t, archive, err, context.Canceled)
	if failure.Receipt.ArchiveID != "" || failure.Receipt.RunID != "never-dispatched" || !failure.Receipt.Retired || failure.CleanupError != nil {
		t.Fatal("preflight failure invented a resource", failure)
	}
	rows, err := s.DB.List(context.Background(), "report_archive", "w")
	if err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	if _, err = os.Lstat(filepath.Join(s.DB.Root, "exports")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("preflight failure created a path", err)
	}
}

func TestExportFailurePreservesCauseAndRetiresOnlyItsOriginalArchive(t *testing.T) {
	s, report, _ := exportFixture(t)
	ctx := context.Background()
	other, err := s.ExportDownload(ctx, "w", "other-run", "other-reader", report)
	if err != nil {
		t.Fatal(err)
	}
	cause := errors.New("original authored report serialization failure")
	originalID := ""
	archive, err := s.ExportDownload(ctx, "w", "failed-run", "reader", failedArchiveReport{cause: cause, inspect: func() {
		record := creatingArchiveForRun(t, s, "failed-run")
		originalID = record.Archive.ArchiveID
		if _, err := os.Stat(s.archivePath(originalID)); err != nil {
			t.Fatal(err)
		}
	}})
	failure := exportFailure(t, archive, err, cause)
	if failure.Receipt.ArchiveID != originalID || failure.Receipt.RunID != "failed-run" || !failure.Receipt.Retired || failure.CleanupError != nil {
		t.Fatal("confirmed retirement lost its exact intent", failure)
	}
	archiveAbsent(t, s, originalID)
	if _, err := readArchiveTest(s, ctx, "w", "other-reader", other.ArchiveID, 0); err != nil {
		t.Fatal("failed cleanup deleted another archive", err)
	}
}

func TestExportFailureDatabaseCleanupErrorKeepsOriginalReceiptForExplicitClose(t *testing.T) {
	s, report, _ := exportFixture(t)
	ctx := context.Background()
	other, err := s.ExportDownload(ctx, "w", "other-run", "other-reader", report)
	if err != nil {
		t.Fatal(err)
	}
	rejectArchiveDeletion(t, s)
	cause := errors.New("original report failed before ZIP publication")
	originalID := ""
	archive, err := s.ExportDownload(ctx, "w", "failed-run", "reader", failedArchiveReport{cause: cause, inspect: func() { originalID = creatingArchiveForRun(t, s, "failed-run").Archive.ArchiveID }})
	failure := exportFailure(t, archive, err, cause)
	if failure.Receipt.ArchiveID != originalID || failure.Receipt.RunID != "failed-run" || failure.Receipt.Retired || failure.CleanupError == nil || !strings.Contains(failure.CleanupError.Error(), "injected archive cleanup database failure") || !errors.Is(err, failure.CleanupError) {
		t.Fatal("database cleanup failure was hidden or marked retired", failure)
	}
	record := creatingArchiveForRun(t, s, "failed-run")
	if record.Archive.ArchiveID != originalID {
		t.Fatal("failed export changed identity", record)
	}
	if _, err = os.Lstat(s.archivePath(originalID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("file should be removed before database cleanup", err)
	}
	if err = s.CloseArchive(ctx, "w", "foreign-reader", originalID); err == nil {
		t.Fatal("foreign principal closed reservation")
	}
	if err = s.CloseArchive(ctx, "foreign-workspace", "reader", originalID); err != nil {
		t.Fatal(err)
	}
	if creatingArchiveForRun(t, s, "failed-run").Archive.ArchiveID != originalID {
		t.Fatal("foreign scope removed reservation")
	}
	allowArchiveDeletion(t, s)
	if err = s.CloseArchive(ctx, "w", "reader", originalID); err != nil {
		t.Fatal("explicit original-ID close failed", err)
	}
	archiveAbsent(t, s, originalID)
	if _, err = readArchiveTest(s, ctx, "w", "other-reader", other.ArchiveID, 0); err != nil {
		t.Fatal("cleanup affected another archive", err)
	}
}

func TestExportFailureFileCleanupErrorIsNotRetirement(t *testing.T) {
	s, report, _ := exportFixture(t)
	ctx := context.Background()
	other, err := s.ExportDownload(ctx, "w", "other-run", "other-reader", report)
	if err != nil {
		t.Fatal(err)
	}
	cause := errors.New("original report failed while exporting")
	originalID := ""
	child := ""
	archive, err := s.ExportDownload(ctx, "w", "failed-run", "reader", failedArchiveReport{cause: cause, inspect: func() {
		originalID = creatingArchiveForRun(t, s, "failed-run").Archive.ArchiveID
		path := s.archivePath(originalID)
		// A nonempty directory makes the actual os.Remove fail. Cleanup must not
		// turn a recursive deletion of other bytes into a retirement shortcut.
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
		child = filepath.Join(path, "untouched")
		if err := os.WriteFile(child, []byte("preserve this original failure fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}})
	failure := exportFailure(t, archive, err, cause)
	var pathError *os.PathError
	if failure.Receipt.ArchiveID != originalID || failure.Receipt.Retired || failure.CleanupError == nil || !errors.As(failure.CleanupError, &pathError) || pathError.Path != s.archivePath(originalID) || !errors.Is(err, pathError) {
		t.Fatal("file cleanup failure disappeared", failure)
	}
	if bytes, err := os.ReadFile(child); err != nil || string(bytes) != "preserve this original failure fixture" {
		t.Fatal("cleanup recursively deleted another file", string(bytes), err)
	}
	if creatingArchiveForRun(t, s, "failed-run").Archive.ArchiveID != originalID {
		t.Fatal("file failure lost reservation")
	}
	if err = s.CloseArchive(ctx, "w", "foreign-reader", originalID); err == nil {
		t.Fatal("foreign principal closed failed archive")
	}
	if err = os.Remove(child); err != nil {
		t.Fatal(err)
	}
	if err = s.CloseArchive(ctx, "w", "reader", originalID); err != nil {
		t.Fatal("explicit original-ID close failed", err)
	}
	archiveAbsent(t, s, originalID)
	if _, err = readArchiveTest(s, ctx, "w", "other-reader", other.ArchiveID, 0); err != nil {
		t.Fatal("file cleanup affected another archive", err)
	}
}

func TestExportReservationErrorBeforeCommitStillReturnsTheFixedIntent(t *testing.T) {
	s, report, _ := exportFixture(t)
	ctx := context.Background()
	if _, err := s.DB.DB.ExecContext(ctx, `CREATE TRIGGER reject_archive_reservation BEFORE INSERT ON docs WHEN NEW.kind='report_archive' BEGIN SELECT RAISE(ABORT,'injected reservation failure'); END;`); err != nil {
		t.Fatal(err)
	}
	archive, err := s.ExportDownload(ctx, "w", "failed-run", "reader", report)
	var failure *ExportFailure
	if !errors.As(err, &failure) || !strings.Contains(failure.Cause.Error(), "injected reservation failure") || archive.ArchiveID != "" || !validArchiveID(failure.Receipt.ArchiveID) || failure.Receipt.RunID != "failed-run" || !failure.Receipt.Retired || failure.CleanupError != nil {
		t.Fatal("reservation error lost its original ID", archive, failure, err)
	}
	archiveAbsent(t, s, failure.Receipt.ArchiveID)
}

func TestExportReservationLostAcknowledgementDoesNotLoseCommittedIntent(t *testing.T) {
	for _, cleanupFails := range []bool{false, true} {
		name := "confirmed retirement"
		if cleanupFails {
			name = "cleanup unavailable"
		}
		t.Run(name, func(t *testing.T) {
			s, report, _ := exportFixture(t)
			ctx := context.Background()
			if cleanupFails {
				rejectArchiveDeletion(t, s)
			}
			lostAck := errors.New("reservation committed but acknowledgement lost")
			committedID := ""
			calls := 0
			archive, err := s.exportDownload(ctx, "w", "failed-run", "reader", report, func(ctx context.Context, record archiveRecord) error {
				calls++
				if err := s.reserveArchive(ctx, record); err != nil {
					return err
				}
				committedID = record.Archive.ArchiveID
				persisted := creatingArchiveForRun(t, s, "failed-run")
				if persisted.Archive.ArchiveID != committedID {
					t.Fatal("actual SQLite commit changed intent", persisted)
				}
				return lostAck
			})
			failure := exportFailure(t, archive, err, lostAck)
			if calls != 1 || failure.Receipt.ArchiveID != committedID || failure.Receipt.RunID != "failed-run" || failure.Receipt.Retired == cleanupFails {
				t.Fatal("ambiguous commit lost original receipt or was re-created", calls, failure)
			}
			if cleanupFails {
				if failure.CleanupError == nil || !errors.Is(err, failure.CleanupError) {
					t.Fatal("lost cleanup cause", failure)
				}
				if creatingArchiveForRun(t, s, "failed-run").Archive.ArchiveID != committedID {
					t.Fatal("committed resource changed ID")
				}
				allowArchiveDeletion(t, s)
				if err = s.CloseArchive(ctx, "w", "reader", committedID); err != nil {
					t.Fatal(err)
				}
			}
			archiveAbsent(t, s, committedID)
		})
	}
}
