package workersup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func (s *Supervisor) freezeArtifacts(ctx context.Context, root string, config map[string]any) (map[string]any, error) {
	out := map[string]any{}
	run, _ := config["run"].(map[string]any)
	install, _ := run["install"].(map[string]any)
	if install == nil {
		return out, nil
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
	for platform, extension := range map[string]string{"android": ".apk", "ios": ".ipa", "harmony": ".hap"} {
		path, ok := install[platform].(string)
		if !ok {
			continue
		}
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
		out[platform] = map[string]any{"sha256": digest, "extension": extension, "size": strconv.FormatInt(size, 10)}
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
func DefinitionIdentity(workspace, snapshot string, runtime RuntimeIdentity, artifacts any) string {
	raw, _ := json.Marshal(struct {
		Workspace string          `json:"workspaceId"`
		Snapshot  string          `json:"snapshot"`
		Runtime   RuntimeIdentity `json:"runtime"`
		Artifacts any             `json:"artifacts"`
	}{workspace, snapshot, runtime, artifacts})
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
	file, e := os.Open(path)
	if e != nil {
		return "", e
	}
	defer file.Close()
	h := sha256.New()
	if _, e = io.Copy(h, file); e != nil {
		return "", e
	}
	if hex.EncodeToString(h.Sum(nil)) != digest {
		return "", errors.New("INSTALL_ASSET_CONTENT_MISMATCH")
	}
	return path, nil
}
