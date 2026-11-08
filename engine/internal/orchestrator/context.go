package orchestrator

import (
	"context"
	"crypto/sha256"
	"dev.vilox/engine/internal/digest"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	maxContextFileBytes = 512 << 10
	maxContextBytes     = 4 << 20
	maxContextFiles     = 256
)

type ContextDocument struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Text   string `json:"text"`
}

type ContextBundle struct {
	Documents []ContextDocument `json:"documents"`
	Digest    string            `json:"digest"`
}

// LoadContext reads explicitly selected requirement documents. Test has no
// source-repository navigation, knowledge-directory convention or implicit scan.
func (o *Orchestrator) LoadContext(ctx context.Context, workspace string, documentRefs []string) (ContextBundle, error) {
	w, err := o.Workspace(ctx, workspace)
	if err != nil {
		return ContextBundle{}, err
	}
	root, err := filepath.EvalSymlinks(w.Root)
	if err != nil {
		return ContextBundle{}, err
	}
	_, guard, err := o.workspaceBoundary(ctx, workspace)
	if err != nil {
		return ContextBundle{}, err
	}
	files, err := os.OpenRoot(root)
	if err != nil {
		return ContextBundle{}, err
	}
	defer files.Close()
	bundle := ContextBundle{Documents: []ContextDocument{}}
	paths := append([]string{}, documentRefs...)
	sort.Strings(paths)
	seen := map[string]bool{}
	total, totalText := 0, 0
	for _, declared := range paths {
		if err := ctx.Err(); err != nil {
			return ContextBundle{}, err
		}
		if declared == "" {
			return ContextBundle{}, errors.New("CONTEXT_DOCUMENT_REQUIRED")
		}
		if seen[declared] {
			continue
		}
		seen[declared] = true
		path, err := safeContextPath(root, declared)
		if err != nil {
			return ContextBundle{}, err
		}
		attachment := contextAttachmentPath(declared)
		if !contextTextPath(declared) && !attachment {
			return ContextBundle{}, errors.New("CONTEXT_DOCUMENT_UNSUPPORTED")
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return ContextBundle{}, err
		}
		file, err := files.Open(relative)
		if err != nil {
			return ContextBundle{}, err
		}
		info, statErr := file.Stat()
		if statErr != nil || !info.Mode().IsRegular() {
			file.Close()
			return ContextBundle{}, errors.New("CONTEXT_DOCUMENT_MUST_BE_FILE")
		}
		// Archive media is not model text. Bound its original bytes separately
		// so an embedded image cannot consume the extracted-document allowance.
		fileLimit := maxContextFileBytes
		if attachment && !strings.EqualFold(filepath.Ext(declared), ".csv") {
			fileLimit = maxContextArchiveBytes
		}
		content, readErr := io.ReadAll(io.LimitReader(file, int64(fileLimit)+1))
		closeErr := file.Close()
		if readErr != nil || closeErr != nil {
			return ContextBundle{}, errors.Join(readErr, closeErr)
		}
		if len(content) == 0 {
			return ContextBundle{}, errors.New("CONTEXT_DOCUMENT_EMPTY")
		}
		total += len(content)
		if len(content) > fileLimit || total > maxContextArchiveBytes {
			return ContextBundle{}, errors.New("CONTEXT_BUDGET_EXCEEDED")
		}
		var body string
		if attachment {
			body, err = contextAttachmentText(ctx, declared, content)
			if err != nil {
				return ContextBundle{}, err
			}
		} else {
			body = string(content)
		}
		totalText += len(body)
		if len(body) > maxContextFileBytes || totalText > maxContextBytes {
			return ContextBundle{}, errors.New("CONTEXT_BUDGET_EXCEEDED")
		}
		sum := sha256.Sum256(content)
		bundle.Documents = append(bundle.Documents, ContextDocument{Path: filepath.ToSlash(declared), SHA256: hex.EncodeToString(sum[:]), Text: body})
		if len(bundle.Documents) > maxContextFiles {
			return ContextBundle{}, errors.New("CONTEXT_FILE_COUNT_EXCEEDED")
		}
	}
	if err = o.checkWorkspaceRevision(ctx, guard); err != nil {
		return ContextBundle{}, err
	}
	canonical, _ := json.Marshal(bundle.Documents)
	bundle.Digest = digest.Hash(canonical)
	return bundle, nil
}

func safeContextPath(root, declared string) (string, error) {
	if filepath.IsAbs(declared) || declared == "." || strings.ContainsRune(declared, '\x00') {
		return "", errors.New("CONTEXT_PATH_MUST_BE_WORKSPACE_RELATIVE")
	}
	clean := filepath.Clean(declared)
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", errors.New("CONTEXT_PATH_ESCAPES_WORKSPACE")
	}
	path := filepath.Join(root, clean)
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		if os.IsNotExist(err) {
			return path, nil
		}
		return "", err
	}
	rel, err := filepath.Rel(root, real)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("CONTEXT_SYMLINK_ESCAPES_WORKSPACE")
	}
	return real, nil
}

func contextTextPath(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".md", ".markdown", ".txt", ".json", ".jsonl", ".yaml", ".yml", ".proto":
		return true
	default:
		return false
	}
}
