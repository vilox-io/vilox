package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"sort"
	"strings"
	"unicode/utf8"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
)

type workspaceFileEntry struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
	Size int64  `json:"size"`
}

type workspaceFilePage struct {
	Path    string               `json:"path"`
	Entries []workspaceFileEntry `json:"entries"`
	Next    string               `json:"next,omitempty"`
}

type workspaceFileContent struct {
	Path   string `json:"path"`
	Hash   string `json:"hash"`
	Source string `json:"source"`
}

// The selected test workspace is the sole filesystem authority. os.Root keeps
// symlink traversal inside it, including while a directory is being renamed.
func (s *Server) workspaceFiles(ctx context.Context, r contracts.APIRequest) (any, error) {
	w, err := s.workspace(ctx, r.WorkspaceID)
	if err != nil {
		return nil, err
	}
	name := str(r.Params, "path")
	if name == "" {
		name = "."
	}
	if !fs.ValidPath(name) || strings.Contains(name, "\\") {
		return nil, errors.New("WORKSPACE_PATH_INVALID")
	}
	root, err := os.OpenRoot(w.Root)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if r.Method == "workspace.fileRead" {
		if !authorFile(name) {
			return nil, errors.New("WORKSPACE_AUTHOR_FILE_REQUIRED")
		}
		file, err := root.Open(name)
		if err != nil {
			return nil, err
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, errors.New("WORKSPACE_AUTHOR_FILE_REQUIRED")
		}
		body, err := io.ReadAll(io.LimitReader(file, contracts.RPCResponseBytes+1))
		if err != nil {
			return nil, err
		}
		if len(body) > contracts.RPCResponseBytes || !utf8.Valid(body) {
			return nil, errors.New("WORKSPACE_AUTHOR_FILE_TOO_LARGE_OR_BINARY")
		}
		value := workspaceFileContent{Path: name, Hash: digest.Hash(body), Source: string(body)}
		encoded, err := json.Marshal(contracts.APIResponse{Result: value, AsOf: strings.Repeat("9", 19)})
		if err != nil || len(encoded) > contracts.RPCResponseBytes {
			return nil, errors.New("RESPONSE_TOO_LARGE")
		}
		return value, nil
	}
	limit := int64(100)
	if supplied, ok := r.Params["limit"]; ok {
		limit, ok = contracts.JSONInteger(supplied)
		if !ok || limit < 1 || limit > 200 {
			return nil, errors.New("STUDIO_PAGE_INVALID")
		}
	}
	entries, err := fs.ReadDir(root.FS(), name)
	if err != nil {
		return nil, err
	}
	page := workspaceFilePage{Path: name, Entries: []workspaceFileEntry{}}
	after := str(r.Params, "after")
	// ReadDir supplies lexical ordering, independent of the OS directory order.
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if hiddenAuthorDirectory(entry.Name()) {
			continue
		}
		itemPath := path.Join(name, entry.Name())
		if itemPath <= after {
			continue
		}
		info, err := root.Stat(itemPath)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		kind := "file"
		if info.IsDir() {
			kind = "directory"
		} else if !info.Mode().IsRegular() || !authorFile(itemPath) {
			continue
		}
		if len(page.Entries) == int(limit) {
			page.Next = page.Entries[len(page.Entries)-1].Path
			break
		}
		page.Entries = append(page.Entries, workspaceFileEntry{Path: itemPath, Kind: kind, Size: info.Size()})
	}
	return page, nil
}

func authorFile(name string) bool {
	ext := strings.ToLower(path.Ext(name))
	return ext == ".ts" || ext == ".tsx" || ext == ".mts" || ext == ".cts" || ext == ".json" || path.Base(name) == "vilox.ai.lock"
}

func hiddenAuthorDirectory(name string) bool {
	ignored := []string{".checks", ".git", "build", "dist", "node_modules"}
	i := sort.SearchStrings(ignored, name)
	return i < len(ignored) && ignored[i] == name
}
