package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"dev.vilox/engine/internal/contracts"
)

func WorkspaceRoot(ctx context.Context, c Caller, workspace string) (string, error) {
	raw, err := c.Call(ctx, "workspace.list", "", map[string]any{})
	if err != nil {
		return "", err
	}
	var all []contracts.Workspace
	if err := contracts.DecodeJSON(raw, &all); err != nil {
		return "", err
	}
	for _, w := range all {
		if w.WorkspaceID == workspace {
			if info, err := os.Stat(w.Root); err != nil || !info.IsDir() {
				return "", errors.New("WATCH_WORKSPACE_UNAVAILABLE")
			}
			return w.Root, nil
		}
	}
	return "", usage("workspace not found: %s", workspace)
}

// Each iteration freezes its own collection. Changes during a run are queued by
// comparing against the pre-collection snapshot after the run has settled.
// Report output is excluded so publishing results cannot trigger another run.
func WatchSnapshot(ctx context.Context, root, output string) (string, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	if output != "" {
		output, err = filepath.Abs(output)
		if err != nil {
			return "", err
		}
		if output == root {
			return "", usage("watch report output must not be the workspace root")
		}
	}
	files := []string{}
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.IsDir() {
			if entry.Name() == ".git" || entry.Name() == "node_modules" || entry.Name() == "test-results" || output != "" && path == output {
				return filepath.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		switch strings.ToLower(filepath.Ext(path)) {
		case ".ts", ".mts", ".cts", ".js", ".mjs", ".cjs", ".json", ".yaml", ".yml", ".csv", ".proto", ".lock", ".bin", ".dat", ".svg", ".png", ".jpg", ".jpeg", ".webp", ".txt":
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Strings(files)
	hash := sha256.New()
	for _, path := range files {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		file, err := os.Open(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		content := sha256.New()
		_, readErr := io.Copy(content, file)
		closeErr := file.Close()
		if err := errors.Join(readErr, closeErr); err != nil {
			return "", err
		}
		relative, _ := filepath.Rel(root, path)
		identity, _ := json.Marshal([]string{filepath.ToSlash(relative), hex.EncodeToString(content.Sum(nil))})
		hash.Write(identity)
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
func WaitForChange(ctx context.Context, root, output, before string) (string, error) {
	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()
	for {
		snapshot, err := WatchSnapshot(ctx, root, output)
		if err != nil {
			return "", err
		}
		if snapshot != before {
			return snapshot, nil
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-ticker.C:
		}
	}
}
