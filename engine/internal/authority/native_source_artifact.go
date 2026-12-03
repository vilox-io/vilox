package authority

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"dev.vilox/engine/internal/contracts"
)

// Run-owned installation consumes only the exact asset selected by its frozen
// definition. Manual installation opens only within its explicit workspace.
// Both paths hand one descriptor to the shared deterministic snapshot writer.
func (a *Authority) nativeLifecycleArtifactOrigin(ctx context.Context, s *nativeLifecycleSource) error {
	if s.OwnerScope != "run" {
		return nil
	}
	var run contracts.Run
	if _, err := a.Store.GetInWorkspace(ctx, "run", s.Spec.OwnerID, s.Spec.WorkspaceID, &run); err != nil {
		return err
	}
	if run.WorkspaceID != s.Spec.WorkspaceID || run.DefinitionHash == "" {
		return errors.New("NATIVE_INSTALL_ASSET_OWNER_MISMATCH")
	}
	definitionID := run.DefinitionHash
	var definition struct {
		DefinitionHash string         `json:"definitionHash"`
		WorkspaceID    string         `json:"workspaceId"`
		Config         map[string]any `json:"config"`
	}
	if _, err := a.Store.GetInWorkspace(ctx, "definition", definitionID, s.Spec.WorkspaceID, &definition); err != nil {
		return err
	}
	if definition.WorkspaceID != s.Spec.WorkspaceID {
		return errors.New("NATIVE_INSTALL_ASSET_OWNER_MISMATCH")
	}
	asset, err := contracts.InstallArtifactFor(definition.Config, s.Spec.Device)
	if err != nil {
		return err
	}
	if asset == nil {
		return errors.New("NATIVE_FROZEN_INSTALL_ASSET_REQUIRED")
	}
	hash, _ := asset["sha256"].(string)
	extension, _ := asset["extension"].(string)
	size, _ := asset["size"].(string)
	expectedSize, err := strconv.ParseInt(size, 10, 64)
	expectedPath := filepath.Join(a.Store.Root, "install-assets", hash+extension)
	if err != nil || expectedSize <= 0 || expectedSize > 2<<30 || len(hash) != 64 || extension != filepath.Ext(s.Artifact.Path) || s.Artifact.Original != expectedPath {
		return errors.New("NATIVE_FROZEN_INSTALL_ASSET_MISMATCH")
	}
	s.Artifact.ExpectedHash, s.Artifact.ExpectedSize = hash, expectedSize
	return nil
}

func (a *Authority) openNativeLifecycleArtifact(ctx context.Context, s nativeLifecycleSource, h contracts.Hold) (*os.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var base, relative string
	if h.OwnerKind == "run" {
		if s.Artifact.ExpectedHash == "" || s.Artifact.ExpectedSize <= 0 {
			return nil, errors.New("NATIVE_FROZEN_INSTALL_ASSET_REQUIRED")
		}
		base = filepath.Join(a.Store.Root, "install-assets")
		relative = s.Artifact.ExpectedHash + filepath.Ext(s.Artifact.Path)
		if filepath.Join(base, relative) != s.Artifact.Original {
			return nil, errors.New("NATIVE_FROZEN_INSTALL_ASSET_MISMATCH")
		}
	} else {
		var ws contracts.Workspace
		if _, err := a.Store.GetInWorkspace(ctx, "workspace", s.Spec.WorkspaceID, s.Spec.WorkspaceID, &ws); err != nil {
			return nil, err
		}
		var err error
		base, err = filepath.EvalSymlinks(ws.Root)
		if err != nil {
			return nil, err
		}
		source := s.Artifact.Original
		if !filepath.IsAbs(source) {
			source = filepath.Join(base, source)
		}
		resolved, err := filepath.EvalSymlinks(source)
		if err != nil {
			return nil, err
		}
		relative, err = filepath.Rel(base, resolved)
		if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) || filepath.Ext(resolved) != filepath.Ext(s.Artifact.Path) {
			return nil, errors.New("NATIVE_INSTALL_ARTIFACT_OUTSIDE_WORKSPACE")
		}
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	input, err := root.OpenFile(relative, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	info, err := input.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > 2<<30 || s.Artifact.ExpectedSize > 0 && s.Artifact.ExpectedSize != info.Size() {
		input.Close()
		return nil, errors.New("NATIVE_INSTALL_ARTIFACT_TYPE_OR_SIZE_INVALID")
	}
	return input, nil
}

func closeNativeLifecycleArtifact(artifact nativeLifecycleArtifact) error {
	if err := os.Remove(artifact.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	dir, err := os.Open(filepath.Dir(artifact.Path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
