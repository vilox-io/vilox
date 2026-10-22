package evidence

import (
	"context"
	"crypto/sha256"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/store"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"
)

const archiveChunkBytes = 512 << 10
const maxArchiveBytes = 1 << 30
const maxWorkspaceArchives = 4

type archiveRecord struct {
	Archive     contracts.ReportArchive `json:"archive"`
	Workspace   string                  `json:"workspaceId"`
	Principal   string                  `json:"principalId"`
	Policy      string                  `json:"policy"`
	State       string                  `json:"state"`
	ChunkHashes []string                `json:"chunkHashes"`
}

// ExportDownload publishes a bounded, immutable download owned by the caller.
// Filesystem paths stay internal. Reservations, reads and expiry collection
// share one gate across every evidence facade over this database.
func (s *Store) ExportDownload(ctx context.Context, workspace, runID, actor, profile string, report any, rawPlanID string) (contracts.ReportArchive, error) {
	gate := &s.DB.EvidenceState().ArchiveGate
	gate.Lock()
	rows, err := s.collectArchivesLocked(ctx, workspace, time.Now())
	if err != nil {
		gate.Unlock()
		return contracts.ReportArchive{}, err
	}
	if len(rows) >= maxWorkspaceArchives {
		gate.Unlock()
		return contracts.ReportArchive{}, errors.New("REPORT_EXPORT_BUDGET")
	}
	pc, err := s.PrivacyContext(ctx, workspace)
	if err != nil {
		gate.Unlock()
		return contracts.ReportArchive{}, err
	}
	id := store.ID("archive")
	record := archiveRecord{Archive: contracts.ReportArchive{ArchiveID: id, RunID: runID,
		FileName: "vilox-report-" + id + ".zip", ChunkBytes: archiveChunkBytes,
		ExpiresAt: time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano)},
		Workspace: workspace, Principal: actor, Policy: pc.Fingerprint(), State: "creating"}
	err = s.DB.Batch(ctx, []store.Doc{{Kind: "report_archive", ID: id, Workspace: workspace, CreateOnly: true, Value: record}}, "", "", nil)
	gate.Unlock()
	if err != nil {
		return contracts.ReportArchive{}, err
	}
	published := false
	createdFile := false
	defer func() {
		if !published {
			cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			gate.Lock()
			defer gate.Unlock()
			_ = s.removeArchiveLocked(cleanup, record, createdFile)
		}
	}()
	if err = os.MkdirAll(filepath.Join(s.DB.Root, "exports"), 0700); err != nil {
		return contracts.ReportArchive{}, err
	}
	// The creating record owns this one deterministic path before any bytes
	// exist. A crash never leaves an unregistered random ZIP behind.
	file, err := os.OpenFile(s.archivePath(id), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return contracts.ReportArchive{}, err
	}
	createdFile = true
	defer file.Close()
	if err := file.Chmod(0600); err != nil {
		return contracts.ReportArchive{}, err
	}
	if err := s.writeExport(ctx, workspace, runID, actor, profile, report, rawPlanID, file); err != nil {
		return contracts.ReportArchive{}, err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > maxArchiveBytes {
		return contracts.ReportArchive{}, errors.New("REPORT_EXPORT_SIZE_LIMIT")
	}
	record.Archive.ByteLength = info.Size()
	if _, err = file.Seek(0, io.SeekStart); err != nil {
		return contracts.ReportArchive{}, err
	}
	digest := sha256.New()
	for offset := int64(0); offset < info.Size(); offset += archiveChunkBytes {
		if err := ctx.Err(); err != nil {
			return contracts.ReportArchive{}, err
		}
		data := make([]byte, min(int64(archiveChunkBytes), info.Size()-offset))
		if _, err = io.ReadFull(file, data); err != nil {
			return contracts.ReportArchive{}, err
		}
		_, _ = digest.Write(data)
		record.ChunkHashes = append(record.ChunkHashes, privacy.Hash(data))
	}
	record.Archive.Sha256 = hex.EncodeToString(digest.Sum(nil))
	gate.Lock()
	defer gate.Unlock()
	if err := ctx.Err(); err != nil {
		return contracts.ReportArchive{}, err
	}
	current, err := s.PrivacyContext(ctx, workspace)
	if err != nil {
		return contracts.ReportArchive{}, err
	}
	if current.Fingerprint() != record.Policy {
		return contracts.ReportArchive{}, errors.New("EXPORT_PRIVACY_POLICY_CHANGED")
	}
	var reservation archiveRecord
	revision, err := s.DB.GetScoped(ctx, "report_archive", id, workspace, &reservation)
	if err != nil || reservation.State != "creating" || reservation.Principal != actor || !archiveLive(reservation, time.Now()) {
		return contracts.ReportArchive{}, errors.New("REPORT_EXPORT_RESERVATION_EXPIRED")
	}
	persisted, err := os.Lstat(s.archivePath(id))
	if err != nil || !persisted.Mode().IsRegular() || !os.SameFile(info, persisted) || persisted.Size() != record.Archive.ByteLength {
		return contracts.ReportArchive{}, errors.New("REPORT_EXPORT_CONTENT_CHANGED")
	}
	record.State = "ready"
	if err = s.DB.Batch(ctx, []store.Doc{{Kind: "report_archive", ID: id, Workspace: workspace, Expected: &revision, Value: record}}, "report.archive_ready", runID, map[string]any{"archiveId": id, "sha256": record.Archive.Sha256}); err != nil {
		return contracts.ReportArchive{}, err
	}
	published = true
	return record.Archive, nil
}

// ReadArchive retains the chunk's file/base64/encoded-response memory until
// its consumer finishes writing. Every caller owns and releases that lease.
func (s *Store) ReadArchive(ctx context.Context, workspace, actor, id string, offset int64) (contracts.ReportArchiveChunk, func(), error) {
	gate := &s.DB.EvidenceState().ArchiveGate
	gate.Lock()
	defer gate.Unlock()
	record, err := s.archiveOwned(ctx, workspace, actor, id)
	if err != nil {
		return contracts.ReportArchiveChunk{}, nil, err
	}
	if offset < 0 || offset >= record.Archive.ByteLength || offset%archiveChunkBytes != 0 {
		return contracts.ReportArchiveChunk{}, nil, errors.New("REPORT_EXPORT_OFFSET_INVALID")
	}
	pc, err := s.PrivacyContext(ctx, workspace)
	if err != nil {
		return contracts.ReportArchiveChunk{}, nil, err
	}
	if pc.Fingerprint() != record.Policy {
		return contracts.ReportArchiveChunk{}, nil, errors.New("EXPORT_PRIVACY_POLICY_CHANGED")
	}
	path := s.archivePath(id)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != record.Archive.ByteLength {
		return contracts.ReportArchiveChunk{}, nil, errors.New("REPORT_EXPORT_CONTENT_CHANGED")
	}
	file, err := os.Open(path)
	if err != nil {
		return contracts.ReportArchiveChunk{}, nil, err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) || opened.Size() != info.Size() {
		return contracts.ReportArchiveChunk{}, nil, errors.New("REPORT_EXPORT_CONTENT_CHANGED")
	}
	size := min(int64(archiveChunkBytes), record.Archive.ByteLength-offset)
	release, err := s.reserveRead(workspace, size, 5)
	if err != nil {
		return contracts.ReportArchiveChunk{}, nil, err
	}
	owned := false
	defer func() {
		if !owned {
			release()
		}
	}()
	data := make([]byte, size)
	if _, err := file.ReadAt(data, offset); err != nil {
		return contracts.ReportArchiveChunk{}, nil, err
	}
	index := int(offset / archiveChunkBytes)
	digest := privacy.Hash(data)
	if index >= len(record.ChunkHashes) || digest != record.ChunkHashes[index] {
		return contracts.ReportArchiveChunk{}, nil, errors.New("REPORT_EXPORT_CONTENT_CHANGED")
	}
	owned = true
	return contracts.ReportArchiveChunk{ArchiveID: id, Offset: offset, ByteLength: record.Archive.ByteLength,
		Base64: base64.StdEncoding.EncodeToString(data), Sha256: digest, Eof: offset+int64(len(data)) == record.Archive.ByteLength}, release, nil
}

func (s *Store) CloseArchive(ctx context.Context, workspace, actor, id string) error {
	gate := &s.DB.EvidenceState().ArchiveGate
	gate.Lock()
	defer gate.Unlock()
	var record archiveRecord
	_, err := s.DB.GetScoped(ctx, "report_archive", id, workspace, &record)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if record.Principal != actor || record.Workspace != workspace || record.Archive.ArchiveID != id {
		return errors.New("FORBIDDEN")
	}
	return s.removeArchiveLocked(ctx, record, true)
}

func (s *Store) archiveOwned(ctx context.Context, workspace, actor, id string) (archiveRecord, error) {
	var record archiveRecord
	if !validArchiveID(id) {
		return record, errors.New("REPORT_EXPORT_ID_INVALID")
	}
	_, err := s.DB.GetScoped(ctx, "report_archive", id, workspace, &record)
	if err != nil {
		return record, err
	}
	if record.Principal != actor || record.Workspace != workspace || record.Archive.ArchiveID != id {
		return record, errors.New("FORBIDDEN")
	}
	if !archiveLive(record, time.Now()) {
		if err := s.removeArchiveLocked(ctx, record, true); err != nil {
			return record, err
		}
		return record, errors.New("REPORT_EXPORT_EXPIRED")
	}
	if record.State != "ready" {
		return record, errors.New("REPORT_EXPORT_NOT_READY")
	}
	return record, nil
}

func archiveLive(record archiveRecord, now time.Time) bool {
	expires, err := time.Parse(time.RFC3339Nano, record.Archive.ExpiresAt)
	return err == nil && expires.After(now)
}

func (s *Store) archivePath(id string) string { return filepath.Join(s.DB.Root, "exports", id+".zip") }

func (s *Store) removeArchiveLocked(ctx context.Context, record archiveRecord, removeFile bool) error {
	id := record.Archive.ArchiveID
	if !validArchiveID(id) {
		return errors.New("REPORT_EXPORT_ID_INVALID")
	}
	var current archiveRecord
	revision, err := s.DB.GetScoped(ctx, "report_archive", id, record.Workspace, &current)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if current.Principal != record.Principal || current.Archive.ArchiveID != id {
		return errors.New("FORBIDDEN")
	}
	if removeFile {
		if err := os.Remove(s.archivePath(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return s.DB.Batch(ctx, []store.Doc{{Kind: "report_archive", ID: id, Workspace: record.Workspace, Expected: &revision, Delete: true}}, "", "", nil)
}

func validArchiveID(id string) bool {
	if len(id) != len("archive_")+32 || id[:len("archive_")] != "archive_" {
		return false
	}
	_, err := hex.DecodeString(id[len("archive_"):])
	return err == nil
}

type archiveWriter struct {
	ctx     context.Context
	file    *os.File
	written int64
}

func (w *archiveWriter) Write(data []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	if int64(len(data)) > maxArchiveBytes-w.written {
		return 0, errors.New("REPORT_EXPORT_SIZE_LIMIT")
	}
	n, err := w.file.Write(data)
	w.written += int64(n)
	return n, err
}

func (s *Store) collectArchivesLocked(ctx context.Context, workspace string, now time.Time) ([]archiveRecord, error) {
	rows, err := s.DB.List(ctx, "report_archive", workspace)
	if err != nil {
		return nil, err
	}
	active := []archiveRecord{}
	for _, raw := range rows {
		var record archiveRecord
		if err := json.Unmarshal(raw, &record); err != nil {
			return nil, err
		}
		if record.Workspace != workspace {
			return nil, errors.New("REPORT_EXPORT_SCOPE_INVALID")
		}
		if !archiveLive(record, now) {
			if err := s.removeArchiveLocked(ctx, record, true); err != nil {
				return nil, err
			}
		} else {
			active = append(active, record)
		}
	}
	return active, nil
}
