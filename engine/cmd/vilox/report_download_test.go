package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"dev.vilox/engine/internal/contracts"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type downloadFixture struct {
	archive       contracts.ReportArchive
	body          []byte
	reads, closes int
	mode          string
}

func newDownloadFixture(t *testing.T) *downloadFixture {
	t.Helper()
	var output bytes.Buffer
	z := zip.NewWriter(&output)
	entry, err := z.Create("report.json")
	if err != nil {
		t.Fatal(err)
	}
	data := make([]byte, 900000)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(output.Bytes())
	return &downloadFixture{body: output.Bytes(), archive: contracts.ReportArchive{
		ArchiveID: "archive_0123456789abcdef0123456789abcdef", RunID: "run",
		FileName:   "vilox-report-archive_0123456789abcdef0123456789abcdef.zip",
		ByteLength: int64(output.Len()), ChunkBytes: 512 << 10, Sha256: hex.EncodeToString(hash[:]),
		ExpiresAt: time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano),
	}}
}

func (f *downloadFixture) Call(ctx context.Context, method, workspace string, params map[string]any) (json.RawMessage, error) {
	if workspace != "w" || params["archiveId"] != f.archive.ArchiveID {
		return nil, errors.New("wrong archive owner")
	}
	if method == "report.exportClose" {
		f.closes++
		if f.mode == "close" {
			return json.RawMessage(`{"closed":false}`), nil
		}
		return json.RawMessage(`{"closed":true}`), nil
	}
	if method != "report.exportRead" {
		return nil, errors.New("unexpected method")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.reads++
	offset := params["offset"].(int64)
	data := f.body[offset:min(offset+f.archive.ChunkBytes, int64(len(f.body)))]
	digest := sha256.Sum256(data)
	chunk := contracts.ReportArchiveChunk{ArchiveID: f.archive.ArchiveID, Offset: offset, ByteLength: int64(len(f.body)),
		Base64: base64.StdEncoding.EncodeToString(data), Sha256: hex.EncodeToString(digest[:]), Eof: offset+int64(len(data)) == int64(len(f.body))}
	switch f.mode {
	case "chunk-hash":
		chunk.Sha256 = f.archive.Sha256
	case "offset":
		chunk.Offset++
	case "eof":
		chunk.Eof = !chunk.Eof
	case "identity":
		chunk.ArchiveID = "other"
	}
	return json.Marshal(chunk)
}

func TestReportDownloadWritesCompleteVerifiedPrivateZIPAndClosesArchive(t *testing.T) {
	f := newDownloadFixture(t)
	raw, _ := json.Marshal(f.archive)
	dir := t.TempDir()
	output := filepath.Join(dir, "my-report.zip")
	path, err := downloadReportContext(context.Background(), f, "w", raw, output)
	if err != nil || path != output || f.reads < 2 || f.closes != 1 {
		t.Fatal(path, f.reads, f.closes, err)
	}
	actual, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(actual, f.body) {
		t.Fatal("download changed bytes", err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("download permissions", info, err)
	}
	z, err := zip.NewReader(bytes.NewReader(actual), int64(len(actual)))
	if err != nil || len(z.File) != 1 {
		t.Fatal("ZIP cannot open", err)
	}
	reader, err := z.File[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.Copy(io.Discard, reader)
	reader.Close()
	if err != nil {
		t.Fatal("ZIP checksum failed", err)
	}
	files, _ := os.ReadDir(dir)
	if len(files) != 1 {
		t.Fatal("temporary download not removed", files)
	}
}

func TestReportDownloadRejectsCorruptionCancellationAndExistingDestinationWithoutPublishing(t *testing.T) {
	for _, mode := range []string{"chunk-hash", "whole-hash", "identity", "offset", "eof", "expired", "cancel", "exists", "close"} {
		t.Run(mode, func(t *testing.T) {
			f := newDownloadFixture(t)
			f.mode = mode
			dir := t.TempDir()
			output := filepath.Join(dir, "report.zip")
			if mode == "whole-hash" {
				f.archive.Sha256 = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
			}
			if mode == "expired" {
				f.archive.ExpiresAt = time.Now().Add(-time.Second).UTC().Format(time.RFC3339Nano)
			}
			if mode == "exists" {
				if err := os.WriteFile(output, []byte("existing"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if mode == "cancel" {
				cancel()
			}
			raw, _ := json.Marshal(f.archive)
			path, err := downloadReportContext(ctx, f, "w", raw, output)
			if err == nil || path != "" || f.closes == 0 {
				t.Fatal("invalid export published or archive leaked", path, err, f.closes)
			}
			files, _ := os.ReadDir(dir)
			if mode == "exists" {
				data, _ := os.ReadFile(output)
				if len(files) != 1 || string(data) != "existing" {
					t.Fatal("existing file changed")
				}
			} else if len(files) != 0 {
				t.Fatal("failed download left local partial files", files)
			}
		})
	}
}
