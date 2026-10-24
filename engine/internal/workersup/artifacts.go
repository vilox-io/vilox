package workersup

import (
	"context"
	"crypto/sha256"
	"dev.vilox/engine/internal/contracts"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func (s *Supervisor) freezeArtifacts(ctx context.Context, root string, config map[string]any) ([]map[string]any, error) {
	out := []map[string]any{}
	run, _ := config["run"].(map[string]any)
	rawInstall, exists := run["install"]
	if !exists {
		return out, nil
	}
	install, ok := rawInstall.(map[string]any)
	if !ok {
		return nil, errors.New("INVALID_INSTALL_DECLARATION")
	}
	if when, ok := install["when"].(string); ok && when != "once-per-run" {
		return nil, errors.New("INSTALL_LIFECYCLE_UNSUPPORTED")
	}
	base, e := filepath.EvalSymlinks(root)
	if e != nil {
		return nil, e
	}
	folder := filepath.Join(s.Store.Root, "install-assets")
	if e = os.MkdirAll(folder, 0700); e != nil {
		return nil, e
	}
	if len(install) != 2 || install["when"] != "once-per-run" {
		return nil, errors.New("INSTALL_REQUIRES_TARGET_SET_AND_LIFECYCLE")
	}
	rawTargets, exists := install["targets"]
	if !exists {
		return nil, errors.New("INSTALL_TARGETS_REQUIRED")
	}
	encoded, err := json.Marshal(rawTargets)
	if err != nil {
		return nil, err
	}
	var targets []contracts.InstallArtifactSource
	if contracts.DecodeJSON(encoded, &targets) != nil || len(targets) == 0 || len(targets) > 64 {
		return nil, errors.New("INVALID_INSTALL_TARGET_SET")
	}
	selected := map[string]bool{}
	for _, target := range targets {
		if contracts.Validate("InstallArtifactSource", target) != nil {
			return nil, errors.New("INVALID_INSTALL_TARGET")
		}
		for _, kind := range target.RuntimeKinds {
			key := target.Platform + ":" + kind
			if selected[key] {
				return nil, errors.New("AMBIGUOUS_INSTALL_TARGET")
			}
			selected[key] = true
		}
		platform, path := target.Platform, target.Path
		extension := map[string]string{"android": ".apk", "ios": ".ipa", "harmony": ".hap"}[platform]
		if filepath.IsAbs(path) {
			return nil, errors.New("INSTALL_ASSET_MUST_BE_WORKSPACE_RELATIVE")
		}
		resolved, e := filepath.EvalSymlinks(filepath.Join(base, path))
		if e != nil {
			return nil, e
		}
		relative, e := filepath.Rel(base, resolved)
		if e != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) || filepath.Ext(resolved) != extension {
			return nil, errors.New("INSTALL_ASSET_OUTSIDE_FROZEN_SCOPE")
		}
		source, e := os.Open(resolved)
		if e != nil {
			return nil, e
		}
		info, e := source.Stat()
		if e != nil || !info.Mode().IsRegular() || info.Size() > 2<<30 {
			source.Close()
			return nil, errors.New("INSTALL_ASSET_BUDGET_OR_TYPE")
		}
		tmp, e := os.CreateTemp(folder, ".freeze-")
		if e != nil {
			source.Close()
			return nil, e
		}
		name := tmp.Name()
		hash := sha256.New()
		reader := &contextReader{ctx: ctx, reader: source}
		size, e := io.Copy(io.MultiWriter(tmp, hash), reader)
		source.Close()
		if e == nil {
			e = tmp.Sync()
		}
		ce := tmp.Close()
		if e == nil {
			e = ce
		}
		if e != nil {
			os.Remove(name)
			return nil, e
		}
		digest := hex.EncodeToString(hash.Sum(nil))
		destination := filepath.Join(folder, digest+extension)
		if e = os.Chmod(name, 0400); e != nil {
			os.Remove(name)
			return nil, e
		}
		if e = os.Rename(name, destination); e != nil {
			os.Remove(name)
			return nil, e
		}
		out = append(out, map[string]any{"platform": platform, "runtimeKinds": target.RuntimeKinds, "sha256": digest, "extension": extension, "size": strconv.FormatInt(size, 10)})
	}
	return out, nil
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r *contextReader) Read(b []byte) (int, error) {
	if e := r.ctx.Err(); e != nil {
		return 0, e
	}
	return r.reader.Read(b)
}
func DefinitionIdentity(workspace, snapshot string, artifacts any) string {
	raw, _ := json.Marshal(struct {
		Workspace string `json:"workspaceId"`
		Snapshot  string `json:"snapshot"`
		Artifacts any    `json:"artifacts"`
	}{workspace, snapshot, artifacts})
	return Hash(raw)
}
func (s *Supervisor) ArtifactPath(artifact map[string]any) (string, error) {
	digest, _ := artifact["sha256"].(string)
	extension, _ := artifact["extension"].(string)
	if len(digest) != 64 {
		return "", errors.New("INSTALL_ASSET_HASH_INVALID")
	}
	if _, e := hex.DecodeString(digest); e != nil {
		return "", e
	}
	if extension != ".apk" && extension != ".ipa" && extension != ".hap" {
		return "", errors.New("INSTALL_ASSET_TYPE_INVALID")
	}
	path := filepath.Join(s.Store.Root, "install-assets", digest+extension)
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	expectedSize, _ := artifact["size"].(string)
	if !info.Mode().IsRegular() || strconv.FormatInt(info.Size(), 10) != expectedSize {
		return "", errors.New("INSTALL_ASSET_SIZE_MISMATCH")
	}
	return path, nil
}
