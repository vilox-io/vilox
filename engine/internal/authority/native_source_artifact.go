package authority

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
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
func (a *Authority) nativeLifecycleArtifactOrigin(ctx context.Context, s *nativeLifecycleSource, h contracts.Hold) error {
	if h.OwnerKind != "run" {
		return nil
	}
	var run contracts.Run
	if _, err := a.Store.GetInWorkspace(ctx, "run", h.OwnerID, s.Spec.WorkspaceID, &run); err != nil {
		return err
	}
	if run.RunID != h.OwnerID || run.WorkspaceID != s.Spec.WorkspaceID || run.DefinitionHash == "" {
		return errors.New("NATIVE_INSTALL_ASSET_OWNER_MISMATCH")
	}
	definitionID := run.DefinitionHash
	if s.Spec.AttemptID != "" {
		var attempt contracts.Attempt
		if _, err := a.Store.GetInWorkspace(ctx, "attempt", s.Spec.AttemptID, s.Spec.WorkspaceID, &attempt); err != nil {
			return err
		}
		if attempt.AttemptID != s.Spec.AttemptID || attempt.RunID != run.RunID || attempt.HoldID != h.HoldID || attempt.DeviceID != h.DeviceID || attempt.DefinitionHash != definitionID {
			return errors.New("NATIVE_INSTALL_ASSET_OWNER_MISMATCH")
		}
	}
	var definition struct {
		DefinitionHash string         `json:"definitionHash"`
		WorkspaceID    string         `json:"workspaceId"`
		Config         map[string]any `json:"config"`
	}
	if _, err := a.Store.GetInWorkspace(ctx, "definition", definitionID, s.Spec.WorkspaceID, &definition); err != nil {
		return err
	}
	if definition.DefinitionHash != definitionID || definition.WorkspaceID != s.Spec.WorkspaceID {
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

// A deterministic reservation does not grant deletion rights over an O_EXCL
// conflict. A crash before the ownership checkpoint retains an unresolved
// material instead of claiming that some existing file is ours.
func closeNativeLifecycleArtifact(artifact nativeLifecycleArtifact) error {
	switch artifact.State {
	case "reserved", "absent":
		if _, err := os.Lstat(artifact.Path); errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return errors.New("NATIVE_ARTIFACT_OWNERSHIP_UNCONFIRMED")
	case "creating", "conflict":
		if _, err := os.Lstat(artifact.Path); errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return errors.New("NATIVE_ARTIFACT_OWNERSHIP_UNCONFIRMED")
	case "owned":
		// Private Engine-owned material is checked against its persisted snapshot
		// before removal; an unexpected replacement is retained for inspection.
		if artifact.Hash != "" {
			data, err := os.OpenFile(artifact.Path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			info, err := data.Stat()
			if err != nil || !info.Mode().IsRegular() || info.Size() != artifact.Size {
				data.Close()
				return errors.New("NATIVE_ARTIFACT_CHANGED")
			}
			hash := sha256.New()
			_, err = io.Copy(hash, data)
			closeErr := data.Close()
			if err != nil {
				return err
			}
			if closeErr != nil {
				return closeErr
			}
			if hex.EncodeToString(hash.Sum(nil)) != artifact.Hash {
				return errors.New("NATIVE_ARTIFACT_CHANGED")
			}
		}
		if err := os.Remove(artifact.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		dir, err := os.Open(filepath.Dir(artifact.Path))
		if err != nil {
			return err
		}
		defer dir.Close()
		return dir.Sync()
	default:
		return errors.New("NATIVE_ARTIFACT_OWNERSHIP_UNCONFIRMED")
	}
}
