package orchestrator

import (
	"context"
	"crypto/sha256"
	"dev.vilox/engine/internal/privacy"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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

// LoadContext reads only declared source files and the workspace-local
// .knowledge convention. It never searches the caller's cwd or a global
// knowledge store, and it records every path/hash used by the planner.
func (o *Orchestrator) LoadContext(ctx context.Context, workspace string, sourceRefs, knowledgeRoots []string) (ContextBundle, error) {
	w, err := o.Workspace(ctx, workspace)
	if err != nil {
		return ContextBundle{}, err
	}
	root, err := filepath.EvalSymlinks(w.Root)
	if err != nil {
		return ContextBundle{}, err
	}
	pc, guard, err := o.privacyBoundary(ctx, workspace)
	if err != nil {
		return ContextBundle{}, err
	}
	files, err := os.OpenRoot(root)
	if err != nil {
		return ContextBundle{}, err
	}
	defer files.Close()
	paths := append([]string{}, sourceRefs...)
	explicitSource := map[string]bool{}
	attachmentRefs := map[string]bool{}
	for _, ref := range sourceRefs {
		if ref == "" {
			return ContextBundle{}, errors.New("CONTEXT_SOURCE_REQUIRED")
		}
		explicitSource[ref] = true
		attachmentRefs[ref] = true
	}
	defaultKnowledge := len(knowledgeRoots) == 0
	if len(knowledgeRoots) == 0 {
		knowledgeRoots = []string{".knowledge"}
	}
	for _, declared := range knowledgeRoots {
		if declared == "" {
			continue
		}
		path, err := safeContextPath(root, declared)
		if err != nil {
			return ContextBundle{}, err
		}
		info, statErr := os.Stat(path)
		if errors.Is(statErr, os.ErrNotExist) {
			// The workspace convention is optional. An explicitly supplied
			// missing source is an error, but an absent default .knowledge is
			// recorded as empty context rather than guessed elsewhere.
			if !defaultKnowledge || declared != ".knowledge" {
				return ContextBundle{}, fmt.Errorf("CONTEXT_ROOT_NOT_FOUND: %s", declared)
			}
			continue
		}
		if statErr != nil {
			return ContextBundle{}, statErr
		}
		if info.IsDir() {
			walkCount, walkBytes := 0, int64(0)
			err = filepath.WalkDir(path, func(candidate string, entry os.DirEntry, walkErr error) error {
				if walkErr != nil {
					return walkErr
				}
				if entry.IsDir() {
					return nil
				}
				entryInfo, infoErr := entry.Info()
				if infoErr != nil {
					return infoErr
				}
				walkCount++
				walkBytes += entryInfo.Size()
				if walkCount > maxContextFiles || walkBytes > maxContextBytes {
					return errors.New("CONTEXT_BUDGET_EXCEEDED")
				}
				rel, relErr := filepath.Rel(root, candidate)
				if relErr != nil {
					return relErr
				}
				paths = append(paths, filepath.ToSlash(rel))
				return nil
			})
			if err != nil {
				return ContextBundle{}, err
			}
		} else {
			explicitSource[declared] = true
			paths = append(paths, declared)
		}
	}
	sort.Strings(paths)
	seen := map[string]bool{}
	bundle := ContextBundle{Documents: []ContextDocument{}}
	total, totalText := 0, 0
	for _, declared := range paths {
		if err := ctx.Err(); err != nil {
			return ContextBundle{}, err
		}
		if declared == "" {
			continue
		}
		if seen[declared] {
			continue
		}
		seen[declared] = true
		path, err := safeContextPath(root, declared)
		if err != nil {
			return ContextBundle{}, err
		}
		info, err := os.Stat(path)
		if err != nil {
			return ContextBundle{}, fmt.Errorf("CONTEXT_SOURCE_NOT_FOUND: %s", declared)
		}
		if info.IsDir() {
			if explicitSource[declared] {
				return ContextBundle{}, fmt.Errorf("CONTEXT_SOURCE_MUST_BE_FILE: %s", declared)
			}
			continue
		}
		if !info.Mode().IsRegular() {
			return ContextBundle{}, fmt.Errorf("CONTEXT_SOURCE_MUST_BE_FILE: %s", declared)
		}
		if info.Size() > maxContextFileBytes {
			return ContextBundle{}, fmt.Errorf("CONTEXT_SOURCE_TOO_LARGE: %s", declared)
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return ContextBundle{}, err
		}
		file, err := files.Open(relative)
		if err != nil {
			return ContextBundle{}, err
		}
		content, readErr := io.ReadAll(io.LimitReader(file, maxContextFileBytes+1))
		closeErr := file.Close()
		if readErr != nil {
			return ContextBundle{}, readErr
		}
		if closeErr != nil {
			return ContextBundle{}, closeErr
		}
		if len(content) > maxContextFileBytes {
			return ContextBundle{}, fmt.Errorf("CONTEXT_SOURCE_TOO_LARGE: %s", declared)
		}
		if len(content) == 0 {
			if explicitSource[declared] {
				return ContextBundle{}, fmt.Errorf("CONTEXT_SOURCE_EMPTY: %s", declared)
			}
			continue
		}
		attachment := attachmentRefs[declared] && contextAttachmentPath(declared)
		if !contextTextPath(declared) && !attachment {
			if explicitSource[declared] {
				return ContextBundle{}, fmt.Errorf("CONTEXT_SOURCE_UNSUPPORTED: %s", declared)
			}
			continue
		}
		total += len(content)
		if total > maxContextBytes {
			return ContextBundle{}, errors.New("CONTEXT_BUDGET_EXCEEDED")
		}
		digest := sha256.Sum256(content)
		text := string(content)
		if attachment {
			text, err = contextAttachmentText(ctx, declared, content)
			if err != nil {
				return ContextBundle{}, fmt.Errorf("%w: %s", err, declared)
			}
		}
		text = pc.RedactText(text)
		totalText += len(text)
		if len(text) > maxContextFileBytes || totalText > maxContextBytes {
			return ContextBundle{}, errors.New("CONTEXT_BUDGET_EXCEEDED")
		}
		bundle.Documents = append(bundle.Documents, ContextDocument{Path: filepath.ToSlash(declared), SHA256: hex.EncodeToString(digest[:]), Text: text})
		if len(bundle.Documents) > maxContextFiles {
			return ContextBundle{}, errors.New("CONTEXT_FILE_COUNT_EXCEEDED")
		}
	}
	if err := o.checkPrivacyRevision(ctx, guard); err != nil {
		return ContextBundle{}, err
	}
	canonical, _ := json.Marshal(bundle.Documents)
	bundle.Digest = privacy.Hash(canonical)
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
	base := filepath.Base(path)
	if base == "Makefile" || strings.HasSuffix(strings.ToLower(base), ".gradle.kts") {
		return true
	}
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".md", ".markdown", ".txt", ".json", ".jsonl", ".yaml", ".yml", ".go", ".ts", ".tsx", ".kt", ".swift", ".ets", ".py", ".proto", ".xml", ".plist", ".gradle":
		return true
	default:
		return false
	}
}
