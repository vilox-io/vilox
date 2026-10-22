package evidence

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/store"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type archiveReportProbe struct{ inspect func() }

func (p archiveReportProbe) MarshalJSON() ([]byte, error) {
	p.inspect()
	return []byte(`{"runId":"run","message":"export cancellation probe"}`), nil
}

type archiveFailureKeys struct {
	privacy.KeyStore
	fail func() bool
}

func (k archiveFailureKeys) Get(name string) ([]byte, error) {
	if k.fail() {
		return nil, errors.New("ARCHIVE_KEY_FAILURE_AFTER_RAW_AUTHORIZATION")
	}
	return k.KeyStore.Get(name)
}

func readArchiveTest(s *Store, ctx context.Context, workspace, actor, id string, offset int64) (contracts.ReportArchiveChunk, error) {
	chunk, release, err := s.ReadArchive(ctx, workspace, actor, id, offset)
	if release != nil {
		release()
	}
	return chunk, err
}

func archiveBytesTest(t *testing.T, s *Store, ctx context.Context, workspace, actor string, archive contracts.ReportArchive) []byte {
	t.Helper()
	var result bytes.Buffer
	for offset := int64(0); offset < archive.ByteLength; {
		chunk, err := readArchiveTest(s, ctx, workspace, actor, archive.ArchiveID, offset)
		if err != nil {
			t.Fatal(err)
		}
		data, err := base64.StdEncoding.DecodeString(chunk.Base64)
		if err != nil || len(data) == 0 || chunk.Offset != offset || chunk.ArchiveID != archive.ArchiveID || privacy.Hash(data) != chunk.Sha256 {
			t.Fatal("invalid archive chunk", chunk, err)
		}
		result.Write(data)
		offset += int64(len(data))
		if chunk.Eof != (offset == archive.ByteLength) {
			t.Fatal("incorrect archive end")
		}
	}
	if privacy.Hash(result.Bytes()) != archive.Sha256 {
		t.Fatal("archive digest differs")
	}
	return result.Bytes()
}

func TestArchiveDownloadIsBoundedOwnedAndByteExact(t *testing.T) {
	s, _, _ := rawExportFixture(t)
	ctx := context.Background()
	data := make([]byte, 900000)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	archive, err := s.ExportDownload(ctx, "w", "run", "reader", "share", map[string]any{"body": base64.StdEncoding.EncodeToString(data)}, "")
	if err != nil {
		t.Fatal(err)
	}
	if archive.ByteLength <= archiveChunkBytes || archive.ChunkBytes != archiveChunkBytes || archive.Sha256 == "" {
		t.Fatal(archive)
	}
	for _, args := range [][2]string{{"other", "reader"}, {"w", "other"}} {
		if _, err := readArchiveTest(s, ctx, args[0], args[1], archive.ArchiveID, 0); err == nil {
			t.Fatal("foreign archive access")
		}
		err := s.CloseArchive(ctx, args[0], args[1], archive.ArchiveID)
		if args[0] == "w" && err == nil {
			t.Fatal("foreign principal archive close")
		}
		if _, err := readArchiveTest(s, ctx, "w", "reader", archive.ArchiveID, 0); err != nil {
			t.Fatal("foreign close changed archive", err)
		}
	}
	for _, offset := range []int64{-1, 1, archive.ByteLength, archive.ByteLength + 1} {
		if _, err := readArchiveTest(s, ctx, "w", "reader", archive.ArchiveID, offset); err == nil {
			t.Fatal("invalid offset", offset)
		}
	}
	var received bytes.Buffer
	for offset := int64(0); offset < archive.ByteLength; {
		chunk, err := readArchiveTest(s, ctx, "w", "reader", archive.ArchiveID, offset)
		if err != nil {
			t.Fatal(err)
		}
		body, err := base64.StdEncoding.DecodeString(chunk.Base64)
		if err != nil || len(body) < 1 || len(body) > archiveChunkBytes || privacy.Hash(body) != chunk.Sha256 || chunk.ArchiveID != archive.ArchiveID || chunk.Offset != offset || chunk.ByteLength != archive.ByteLength {
			t.Fatal(chunk, err)
		}
		received.Write(body)
		offset += int64(len(body))
		if chunk.Eof != (offset == archive.ByteLength) {
			t.Fatal("false EOF")
		}
	}
	if privacy.Hash(received.Bytes()) != archive.Sha256 {
		t.Fatal("archive digest mismatch")
	}
	z, err := zip.NewReader(bytes.NewReader(received.Bytes()), int64(received.Len()))
	if err != nil || len(z.File) < 3 {
		t.Fatal("download is not complete report", err)
	}
	if err := s.CloseArchive(ctx, "w", "reader", archive.ArchiveID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.archivePath(archive.ArchiveID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("closed archive retained", err)
	}
	if _, err := readArchiveTest(s, ctx, "w", "reader", archive.ArchiveID, 0); err == nil {
		t.Fatal("closed archive still readable")
	}
	if err := s.CloseArchive(ctx, "w", "reader", archive.ArchiveID); err != nil {
		t.Fatal("close not idempotent", err)
	}
}

func TestArchiveDownloadRejectsChangedExpiredAndSymlinkContent(t *testing.T) {
	for _, mode := range []string{"changed", "expired", "symlink", "policy"} {
		t.Run(mode, func(t *testing.T) {
			s, _, _ := rawExportFixture(t)
			ctx := context.Background()
			a, err := s.ExportDownload(ctx, "w", "run", "reader", "share", map[string]any{"runId": "run"}, "")
			if err != nil {
				t.Fatal(err)
			}
			path := s.archivePath(a.ArchiveID)
			switch mode {
			case "changed":
				file, err := os.OpenFile(path, os.O_WRONLY, 0)
				if err != nil {
					t.Fatal(err)
				}
				_, err = file.WriteAt([]byte("BAD!"), 0)
				file.Close()
				if err != nil {
					t.Fatal(err)
				}
			case "expired":
				var record archiveRecord
				_, _ = s.DB.Get(ctx, "report_archive", a.ArchiveID, &record)
				record.Archive.ExpiresAt = time.Now().Add(-time.Second).UTC().Format(time.RFC3339Nano)
				if err := s.DB.Put(ctx, "report_archive", a.ArchiveID, "w", record); err != nil {
					t.Fatal(err)
				}
			case "symlink":
				outside := filepath.Join(t.TempDir(), "outside.zip")
				if err := os.Rename(path, outside); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outside, path); err != nil {
					t.Fatal(err)
				}
			case "policy":
				var w map[string]any
				_, _ = s.DB.Get(ctx, "workspace", "w", &w)
				w["privacy"] = map[string]any{"textSecrets": []string{"run"}}
				if err := s.DB.Put(ctx, "workspace", "w", "w", w); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := readArchiveTest(s, ctx, "w", "reader", a.ArchiveID, 0); err == nil {
				t.Fatal("changed archive accepted", mode)
			}
		})
	}
}

func TestArchiveBudgetSharedAcrossFacadesAndFailedExportsReleaseReservation(t *testing.T) {
	s, _, _ := rawExportFixture(t)
	ctx := context.Background()
	second, err := New(s.DB, s.Privacy)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	successes := 0
	var unexpected []error
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			owner := s
			if i%2 == 0 {
				owner = second
			}
			_, err := owner.ExportDownload(ctx, "w", "run", "reader", "share", map[string]any{"runId": "run"}, "")
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				successes++
			} else if err.Error() != "REPORT_EXPORT_BUDGET" {
				unexpected = append(unexpected, err)
			}
		}(i)
	}
	wg.Wait()
	if successes != maxWorkspaceArchives || len(unexpected) != 0 {
		t.Fatal(successes, unexpected)
	}
	rows, err := s.DB.List(ctx, "report_archive", "w")
	if err != nil || len(rows) != maxWorkspaceArchives {
		t.Fatal(len(rows), err)
	}
	for _, raw := range rows {
		var r archiveRecord
		if err := json.Unmarshal(raw, &r); err != nil {
			t.Fatal(err)
		}
		if err := s.CloseArchive(ctx, "w", "reader", r.Archive.ArchiveID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.ExportDownload(ctx, "w", "run", "reader", "invalid", nil, ""); err == nil {
		t.Fatal("invalid export accepted")
	}
	rows, err = s.DB.List(ctx, "report_archive", "w")
	if err != nil || len(rows) != 0 {
		t.Fatal("failed reservation leak", len(rows), err)
	}
}

func TestArchiveCancellationWritesOnlyPersistedCreatingPathAndCleansFailure(t *testing.T) {
	s, _, _ := rawExportFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	observed := false
	report := archiveReportProbe{inspect: func() {
		rows, err := s.DB.List(context.Background(), "report_archive", "w")
		if err != nil || len(rows) != 1 {
			t.Fatal("file written without one durable reservation", len(rows), err)
		}
		var record archiveRecord
		if err := json.Unmarshal(rows[0], &record); err != nil || record.State != "creating" {
			t.Fatal("expected a creating reservation", record, err)
		}
		entries, err := os.ReadDir(filepath.Join(s.DB.Root, "exports"))
		if err != nil || len(entries) != 1 || entries[0].Name() != record.Archive.ArchiveID+".zip" {
			t.Fatal("unregistered temporary path", entries, err)
		}
		info, err := os.Stat(s.archivePath(record.Archive.ArchiveID))
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() != 0 {
			t.Fatal("incorrect initial archive file", info, err)
		}
		observed = true
		cancel()
	}}
	if _, err := s.ExportDownload(ctx, "w", "run", "reader", "share", report, ""); !errors.Is(err, context.Canceled) || !observed {
		t.Fatal("cancellation did not stop unpublished export", observed, err)
	}
	rows, err := s.DB.List(context.Background(), "report_archive", "w")
	if err != nil || len(rows) != 0 {
		t.Fatal("canceled reservation retained", len(rows), err)
	}
	entries, err := os.ReadDir(filepath.Join(s.DB.Root, "exports"))
	if err != nil || len(entries) != 0 {
		t.Fatal("canceled export left an orphan ZIP", entries, err)
	}
}

func TestArchivePeriodicCollectAfterReopenRemovesExpiredCreatingAndReadyOnly(t *testing.T) {
	s, _, _ := rawExportFixture(t)
	ctx := context.Background()
	live, err := s.ExportDownload(ctx, "w", "live", "reader", "share", map[string]any{"runId": "live"}, "")
	if err != nil {
		t.Fatal(err)
	}
	expired, err := s.ExportDownload(ctx, "w", "expired", "reader", "share", map[string]any{"runId": "expired"}, "")
	if err != nil {
		t.Fatal(err)
	}
	var expiredRecord archiveRecord
	_, _ = s.DB.GetScoped(ctx, "report_archive", expired.ArchiveID, "w", &expiredRecord)
	expiredRecord.Archive.ExpiresAt = time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano)
	if err := s.DB.Put(ctx, "report_archive", expired.ArchiveID, "w", expiredRecord); err != nil {
		t.Fatal(err)
	}
	creatingIDs := []string{store.ID("archive"), store.ID("archive")}
	for index, id := range creatingIDs {
		expires := time.Now().Add(time.Hour)
		if index == 0 {
			expires = time.Now().Add(-time.Minute)
		}
		record := archiveRecord{Archive: contracts.ReportArchive{ArchiveID: id, RunID: "unfinished", ExpiresAt: expires.UTC().Format(time.RFC3339Nano)},
			Workspace: "w", Principal: "reader", State: "creating"}
		if err := s.DB.Put(ctx, "report_archive", id, "w", record); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(s.archivePath(id), []byte("partial ZIP from a stopped process"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	keep := filepath.Join(s.DB.Root, "exports", "unrelated.txt")
	if err := os.WriteFile(keep, []byte("leave untouched"), 0600); err != nil {
		t.Fatal(err)
	}
	root, privacyState := s.DB.Root, s.Privacy
	if err := s.DB.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	reopened, err := New(db, privacyState)
	if err != nil {
		t.Fatal(err)
	}
	// This is the same entry point called by the daemon's existing retention
	// tick. No new export or download read is needed to collect old archives.
	if err := reopened.Collect(ctx, "w", time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{expired.ArchiveID, creatingIDs[0]} {
		if _, err := os.Lstat(reopened.archivePath(id)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("expired archive file retained", id, err)
		}
		var record archiveRecord
		if _, err := db.GetScoped(ctx, "report_archive", id, "w", &record); !errors.Is(err, store.ErrNotFound) {
			t.Fatal("expired archive reservation retained", id, err)
		}
	}
	for _, id := range []string{live.ArchiveID, creatingIDs[1]} {
		if _, err := os.Stat(reopened.archivePath(id)); err != nil {
			t.Fatal("live archive removed", id, err)
		}
	}
	if body, err := os.ReadFile(keep); err != nil || string(body) != "leave untouched" {
		t.Fatal("collector changed unrelated file", err)
	}
	_ = archiveBytesTest(t, reopened, ctx, "w", "reader", live)
}

func TestArchiveFailureAfterRawAuthorizationDoesNotReplayOrLeaveAnOrphan(t *testing.T) {
	s, report, items := rawExportFixture(t)
	ctx := context.Background()
	plan, err := s.PlanRawExport(ctx, "w", "run", "reader", []string{items[0].EvidenceID}, report)
	if err != nil {
		t.Fatal(err)
	}
	originalKeys := s.Privacy.Keys
	defer func() { s.Privacy.Keys = originalKeys }()
	s.Privacy.Keys = archiveFailureKeys{KeyStore: originalKeys, fail: func() bool {
		var current RawExportPlan
		_, err := s.DB.Get(ctx, "raw_export_plan", plan.PlanID, &current)
		return err == nil && current.State == "consumed"
	}}
	if _, err := s.ExportDownload(ctx, "w", "run", "reader", "full", report, plan.PlanID); err == nil || err.Error() != "WORKSPACE_PRIVACY_KEY_UNAVAILABLE" {
		t.Fatal("expected failure after authorization was consumed", err)
	}
	var consumed RawExportPlan
	if _, err := s.DB.Get(ctx, "raw_export_plan", plan.PlanID, &consumed); err != nil || consumed.State != "consumed" {
		t.Fatal("failure did not occur after raw authorization", consumed, err)
	}
	s.Privacy.Keys = originalKeys
	if _, err := s.ExportDownload(ctx, "w", "run", "reader", "full", report, plan.PlanID); err == nil || err.Error() != "RAW_EXPORT_CONFIRMATION_INVALID" {
		t.Fatal("failed export replayed raw authorization", err)
	}
	rows, err := s.DB.List(ctx, "report_archive", "w")
	entries, directoryErr := os.ReadDir(filepath.Join(s.DB.Root, "exports"))
	if err != nil || directoryErr != nil || len(rows) != 0 || len(entries) != 0 {
		t.Fatal("failed raw export retained an archive", len(rows), entries, err, directoryErr)
	}
}

func TestArchivePublicationFailureNeverReturnsReadyOrLeavesAFile(t *testing.T) {
	s, report, _ := rawExportFixture(t)
	ctx := context.Background()
	// Abort the real atomic ready publication after the ZIP has completed.
	// The creating reservation must still be sufficient to clean that file.
	if _, err := s.DB.DB.ExecContext(ctx, `CREATE TRIGGER reject_archive_ready BEFORE INSERT ON events WHEN NEW.kind='report.archive_ready' BEGIN SELECT RAISE(ABORT,'injected archive ready failure'); END;`); err != nil {
		t.Fatal(err)
	}
	archive, err := s.ExportDownload(ctx, "w", "run", "reader", "share", report, "")
	if err == nil || !strings.Contains(err.Error(), "injected archive ready failure") || archive.ArchiveID != "" {
		t.Fatal("failed publication returned an archive", archive, err)
	}
	rows, err := s.DB.List(ctx, "report_archive", "w")
	entries, directoryErr := os.ReadDir(filepath.Join(s.DB.Root, "exports"))
	if err != nil || directoryErr != nil || len(rows) != 0 || len(entries) != 0 {
		t.Fatal("failed publication retained file or reservation", rows, entries, err, directoryErr)
	}
}
