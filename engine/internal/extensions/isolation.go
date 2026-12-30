package extensions

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
)

// Verify the staged host payload before publishing an immutable version.
// Every file in the package, including bundled libraries and model weights,
// is subsequently covered by the installation digest.
func (m Manager) checkIsolation(ctx context.Context, p Installed) (string, error) {
	spec := p.Isolation
	if spec.Host != runtime.GOOS+"-"+runtime.GOARCH {
		return "", errors.New("PLUGIN_HOST_UNSUPPORTED")
	}
	for _, resource := range []struct {
		name    string
		archive *contracts.PluginArtifact
	}{{"runtime", spec.RuntimeArchive}, {"models", spec.ModelArchive}} {
		if resource.archive == nil {
			continue
		}
		target := filepath.Join(p.Directory, resource.name)
		if err := os.Mkdir(target, 0700); err != nil {
			return "", errors.New("PLUGIN_RESOURCE_DIRECTORY_CONFLICT")
		}
		archive, err := m.artifactArchive(ctx, *resource.archive, p.Directory)
		if err != nil {
			return "", err
		}
		if err = extract(ctx, archive, target); err != nil {
			return "", err
		}
	}
	if err := verifyModelInventory(p); err != nil {
		return "", err
	}
	for name, digest := range spec.Files {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if !RelativePath(name) || !sha256Pattern.MatchString(digest) {
			return "", errors.New("PLUGIN_RESOURCE_INVALID")
		}
		file, err := os.Open(filepath.Join(p.Directory, name))
		if err != nil {
			return "", errors.New("PLUGIN_RESOURCE_MISSING")
		}
		hash := sha256.New()
		_, err = io.Copy(hash, file)
		file.Close()
		if err != nil || hex.EncodeToString(hash.Sum(nil)) != digest {
			return "", errors.New("PLUGIN_RESOURCE_MISMATCH")
		}
	}
	before, err := packageHash(p.Directory)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	data, err := m.execute(ctx, p, strings.Fields(spec.SelfCheck), []byte("{}"), commandCodes)
	if err != nil {
		return "", err
	}
	var result struct {
		OK bool `json:"ok"`
	}
	if contracts.DecodeJSON(data, &result) != nil || !result.OK {
		return "", errors.New("PLUGIN_SELF_CHECK_FAILED")
	}
	after, err := packageHash(p.Directory)
	if err != nil {
		return "", err
	}
	if after != before {
		return "", errors.New("PLUGIN_SELF_CHECK_MUTATED_PACKAGE")
	}
	return after, nil
}

// The model identity is independent of archive compression, filesystem modes
// and the host runtime. Each UTF-8 string is prefixed by its uint64 BE length.
func verifyModelInventory(p Installed) error {
	declared := map[string]string{}
	for name, digest := range p.Isolation.Files {
		if strings.HasPrefix(name, "models/") {
			declared[name] = digest
		}
	}
	if len(declared) == 0 && p.Isolation.ModelArchive == nil {
		if _, err := os.Lstat(filepath.Join(p.Directory, "models")); !os.IsNotExist(err) {
			return errors.New("PLUGIN_MODEL_UNDECLARED_FILE")
		}
		for _, action := range p.Actions {
			if action.Provides != nil && action.Provides.ModelDigest != "" {
				return errors.New("PLUGIN_MODEL_MISSING")
			}
		}
		return nil
	}
	files, err := packageFiles(p.Directory)
	if err != nil {
		return err
	}
	count := 0
	for _, file := range files {
		if !strings.HasPrefix(file.relative, "models/") {
			continue
		}
		if _, ok := declared[file.relative]; !ok {
			return errors.New("PLUGIN_MODEL_UNDECLARED_FILE")
		}
		count++
	}
	if count == 0 || count != len(declared) {
		return errors.New("PLUGIN_MODEL_MISSING")
	}
	hash := sha256.New()
	for _, name := range slices.Sorted(maps.Keys(declared)) {
		if err := writeDigestString(hash, name); err != nil {
			return err
		}
		if err := writeDigestString(hash, declared[name]); err != nil {
			return err
		}
	}
	digest := hex.EncodeToString(hash.Sum(nil))
	for _, action := range p.Actions {
		if offer := action.Provides; offer != nil && offer.ModelDigest != "" && offer.ModelDigest != digest {
			return errors.New("PLUGIN_MODEL_DIGEST_MISMATCH")
		}
	}
	return nil
}
