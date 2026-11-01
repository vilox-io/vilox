package main

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func traceCommand(root, socket, workspace string, args []string, output string, timeout time.Duration) int {
	if len(args) != 2 || args[0] != "open" || args[1] == "" || workspace == "" || output != "" || timeout != 0 {
		fmt.Fprintln(os.Stderr, "vilox trace open RUN --workspace ID")
		return 64
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	c, err := connectEngineContext(ctx, root, socket, true)
	if err != nil {
		writeCLIError(os.Stderr, err)
		return cliErrorExit(err)
	}
	defer c.HTTP.CloseIdleConnections()
	path, err := openTrace(ctx, c, workspace, args[1], func(ctx context.Context, path string) error {
		return exec.CommandContext(ctx, "/usr/bin/open", path).Run()
	})
	if err != nil {
		writeCLIError(os.Stderr, err)
		if ctx.Err() != nil || structuredCallError(err) != nil {
			return cliErrorExit(err)
		}
		return 74
	}
	if json.NewEncoder(os.Stdout).Encode(map[string]string{"path": path, "runId": args[1]}) != nil {
		return 74
	}
	return 0
}

// The offline report is the actual exported trace artifact, including evidence.
// Keep it after opening so the browser and the user can revisit its local files.
func openTrace(ctx context.Context, c reportCaller, workspace, run string, open func(context.Context, string) error) (path string, result error) {
	raw, err := c.Call(ctx, "report.export", workspace, map[string]any{"runId": run})
	if err != nil {
		return "", err
	}
	directory, err := os.MkdirTemp("", "vilox-trace-")
	if err != nil {
		return "", errors.Join(err, closeExportAfterLocalFailure(c, workspace, raw))
	}
	defer func() {
		if result != nil {
			_ = os.RemoveAll(directory)
		}
	}()
	archive, err := downloadReportContext(ctx, c, workspace, raw, filepath.Join(directory, "trace.zip"))
	if err != nil {
		return "", err
	}
	path, err = extractTrace(ctx, archive, directory)
	if err != nil {
		return "", err
	}
	if err := open(ctx, path); err != nil {
		return "", err
	}
	return path, nil
}
func closeExportAfterLocalFailure(c reportCaller, workspace string, raw json.RawMessage) error {
	var archive struct {
		ArchiveID string `json:"archiveId"`
	}
	if json.Unmarshal(raw, &archive) != nil || archive.ArchiveID == "" {
		return errors.New("REPORT_EXPORT_INVALID")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return closeReportArchive(ctx, c, workspace, archive.ArchiveID)
}
func extractTrace(ctx context.Context, archive, directory string) (string, error) {
	reader, err := zip.OpenReader(archive)
	if err != nil {
		return "", err
	}
	defer reader.Close()
	remaining := uint64(1 << 30)
	for _, file := range reader.File {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		target := filepath.Join(directory, filepath.FromSlash(file.Name))
		relative, err := filepath.Rel(directory, target)
		if err != nil || filepath.IsAbs(file.Name) || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) || file.Mode()&os.ModeSymlink != 0 {
			return "", errors.New("TRACE_ARCHIVE_PATH_INVALID")
		}
		if file.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0700); err != nil {
				return "", err
			}
			continue
		}
		if !file.Mode().IsRegular() || file.UncompressedSize64 > remaining {
			return "", errors.New("TRACE_ARCHIVE_CONTENT_INVALID")
		}
		remaining -= file.UncompressedSize64
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return "", err
		}
		source, err := file.Open()
		if err != nil {
			return "", err
		}
		destination, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			source.Close()
			return "", err
		}
		_, copyErr := io.Copy(destination, source)
		err = errors.Join(copyErr, source.Close(), destination.Close())
		if err != nil {
			return "", err
		}
	}
	path := filepath.Join(directory, "index.html")
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("TRACE_REPORT_MISSING")
	}
	return path, nil
}
