package main

import (
	"context"
	"crypto/sha256"
	"dev.vilox/engine/internal/contracts"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"syscall"
	"time"
)

type reportCaller interface {
	Call(context.Context, string, string, map[string]any) (json.RawMessage, error)
}

var reportArchiveName = regexp.MustCompile(`^vilox-report-archive_[a-f0-9]{32}\.zip$`)

// The CLI consumes the same opaque, bounded download as Studio. It never
// interprets an Engine-local path, overwrites an existing file, or reports
// success before every byte and the complete archive digest are verified.
func downloadReport(c reportCaller, workspace string, raw json.RawMessage, output string) (string, error) {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	return downloadReportContext(ctx, c, workspace, raw, output)
}

func downloadReportContext(ctx context.Context, c reportCaller, workspace string, raw json.RawMessage, output string) (path string, result error) {
	var archive contracts.ReportArchive
	if err := contracts.DecodeJSON(raw, &archive); err != nil || contracts.Validate("ReportArchive", archive) != nil ||
		!reportArchiveName.MatchString(archive.FileName) || archive.ArchiveID != archive.FileName[len("vilox-report-"):len(archive.FileName)-len(".zip")] ||
		archive.ChunkBytes != 512<<10 || archive.ByteLength < 4 || archive.ByteLength > 1<<30 {
		return "", errors.New("REPORT_EXPORT_DESCRIPTOR_INVALID")
	}
	// Even an unusable or expired descriptor names a caller-owned temporary
	// resource. Close it on every subsequent failure with an independent budget.
	closed := false
	defer func() {
		if !closed {
			cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
			defer stop()
			if err := closeReportArchive(cleanup, c, workspace, archive.ArchiveID); err != nil {
				result = errors.Join(result, fmt.Errorf("report archive cleanup: %w", err))
			}
		}
	}()
	expires, err := time.Parse(time.RFC3339Nano, archive.ExpiresAt)
	if err != nil || !expires.After(time.Now()) {
		return "", errors.New("REPORT_EXPORT_EXPIRED")
	}
	if output == "" {
		output = archive.FileName
	}
	path, err = filepath.Abs(output)
	if err != nil {
		return "", err
	}
	if _, err = os.Lstat(path); err == nil {
		return "", errors.New("REPORT_EXPORT_FILE_EXISTS")
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".vilox-report-*.part")
	if err != nil {
		return "", err
	}
	defer func() { file.Close(); os.Remove(file.Name()) }()
	if err := file.Chmod(0600); err != nil {
		return "", err
	}
	digest := sha256.New()
	for offset := int64(0); offset < archive.ByteLength; {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		body, err := c.Call(ctx, "report.exportRead", workspace, map[string]any{"archiveId": archive.ArchiveID, "offset": offset})
		if err != nil {
			return "", err
		}
		var chunk contracts.ReportArchiveChunk
		if contracts.DecodeJSON(body, &chunk) != nil || contracts.Validate("ReportArchiveChunk", chunk) != nil ||
			chunk.ArchiveID != archive.ArchiveID || chunk.Offset != offset || chunk.ByteLength != archive.ByteLength {
			return "", errors.New("REPORT_EXPORT_CHUNK_INVALID")
		}
		data, err := base64.StdEncoding.Strict().DecodeString(chunk.Base64)
		expected := min(archive.ChunkBytes, archive.ByteLength-offset)
		if err != nil || int64(len(data)) != expected || base64.StdEncoding.EncodeToString(data) != chunk.Base64 ||
			chunk.Eof != (offset+expected == archive.ByteLength) {
			return "", errors.New("REPORT_EXPORT_CHUNK_INVALID")
		}
		hash := sha256.Sum256(data)
		if hex.EncodeToString(hash[:]) != chunk.Sha256 || offset == 0 && string(data[:4]) != "PK\x03\x04" {
			return "", errors.New("REPORT_EXPORT_CONTENT_CHANGED")
		}
		if _, err := file.Write(data); err != nil {
			return "", err
		}
		digest.Write(data)
		offset += int64(len(data))
	}
	if hex.EncodeToString(digest.Sum(nil)) != archive.Sha256 {
		return "", errors.New("REPORT_EXPORT_CONTENT_CHANGED")
	}
	if err := file.Sync(); err != nil {
		return "", err
	}
	if err := file.Close(); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := closeReportArchive(ctx, c, workspace, archive.ArchiveID); err != nil {
		return "", err
	}
	closed = true
	// A hard link is an atomic no-replace publication in the destination
	// directory, including a competing creator after the initial Lstat.
	if err := os.Link(file.Name(), path); err != nil {
		return "", err
	}
	return path, nil
}

func closeReportArchive(ctx context.Context, c reportCaller, workspace, id string) error {
	body, err := c.Call(ctx, "report.exportClose", workspace, map[string]any{"archiveId": id})
	if err != nil {
		return err
	}
	var reply struct {
		Closed bool `json:"closed"`
	}
	if contracts.DecodeJSON(body, &reply) != nil || !reply.Closed {
		return errors.New("REPORT_EXPORT_CLOSE_UNCONFIRMED")
	}
	return nil
}
