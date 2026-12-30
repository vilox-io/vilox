package extensions

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
)

// Verify the staged host payload before publishing an immutable version.
// Every file in the package, including bundled libraries and model weights,
// is subsequently covered by the installation digest.
func (m Manager) checkIsolation(ctx context.Context, p Installed) error {
	spec := p.Isolation
	if spec.Host != runtime.GOOS+"-"+runtime.GOARCH {
		return errors.New("PLUGIN_HOST_UNSUPPORTED")
	}
	for name, digest := range spec.Files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !RelativePath(name) || !sha256Pattern.MatchString(digest) {
			return errors.New("PLUGIN_RESOURCE_INVALID")
		}
		file, err := os.Open(filepath.Join(p.Directory, name))
		if err != nil {
			return errors.New("PLUGIN_RESOURCE_MISSING")
		}
		hash := sha256.New()
		_, err = io.Copy(hash, file)
		file.Close()
		if err != nil || hex.EncodeToString(hash.Sum(nil)) != digest {
			return errors.New("PLUGIN_RESOURCE_MISMATCH")
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	data, err := m.execute(ctx, p, strings.Fields(spec.SelfCheck), []byte("{}"), commandCodes)
	if err != nil {
		return err
	}
	var result struct {
		OK bool `json:"ok"`
	}
	if contracts.DecodeJSON(data, &result) != nil || !result.OK {
		return errors.New("PLUGIN_SELF_CHECK_FAILED")
	}
	return nil
}
