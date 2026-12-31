package extensions

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
)

// A catalog revision pins each host archive. The archive must expose the
// same public manifest as the catalog, including permissions and actions.
func prepareArtifact(ctx context.Context, pluginDir, snapshot string, declared Manifest) (string, error) {
	host := runtime.GOOS + "-" + runtime.GOARCH
	artifact, ok := declared.Artifacts[host]
	if !ok {
		return "", errors.New("PLUGIN_HOST_UNSUPPORTED")
	}
	archive, err := artifactArchive(ctx, pluginDir, artifact, "")
	if err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(snapshot, ".payload-")
	if err != nil {
		return "", err
	}
	if err = extract(ctx, archive, dir); err != nil {
		return "", err
	}
	actual, err := readInstallManifest(dir, contracts.CommandNamespaces())
	if err != nil {
		return "", err
	}
	if actual.Isolation == nil || actual.Isolation.Host != host {
		return "", errors.New("PLUGIN_HOST_UNSUPPORTED")
	}
	declared.Artifacts = nil
	declared.Isolation = actual.Isolation
	if !reflect.DeepEqual(actual, declared) {
		return "", errors.New("PLUGIN_ARTIFACT_MANIFEST_MISMATCH")
	}
	return dir, nil
}

// Offline ZIPs carry the exact same resources as the catalog. Move verified
// copies out of staging so online and offline installs share a package digest.
func artifactArchive(ctx context.Context, pluginDir string, artifact contracts.PluginArtifact, stage string) (string, error) {
	if !sha256Pattern.MatchString(artifact.Sha256) {
		return "", errors.New("PLUGIN_ARTIFACT_DIGEST_INVALID")
	}
	dir := filepath.Join(pluginDir, ".artifacts")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	name := artifact.Sha256 + ".zip"
	path := filepath.Join(dir, name)
	if stage != "" {
		bundled := filepath.Join(stage, ".artifacts", name)
		if err := verifyArchiveFile(bundled, artifact.Sha256); err == nil {
			if err = ctx.Err(); err != nil {
				return "", err
			}
			return path, os.Rename(bundled, path)
		} else if !os.IsNotExist(err) {
			return "", err
		}
	}
	if err := verifyArchiveFile(path, artifact.Sha256); err == nil {
		return path, nil
	} else if !os.IsNotExist(err) && (artifact.URL == "" || !errors.Is(err, errArtifactDigest)) {
		return "", err
	}
	if artifact.URL == "" {
		return "", errors.New("PLUGIN_ARTIFACT_NOT_CACHED")
	}
	address, err := url.Parse(artifact.URL)
	if err != nil || address.Scheme != "https" || address.Host == "" || address.User != nil {
		return "", errors.New("PLUGIN_ARTIFACT_URL_INVALID")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address.String(), nil)
	if err != nil {
		return "", errors.New("PLUGIN_ARTIFACT_URL_INVALID")
	}
	client := http.Client{Timeout: 10 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) > 5 || req.URL.Scheme != "https" || req.URL.User != nil {
			return http.ErrUseLastResponse
		}
		return nil
	}}
	response, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", errors.New("PLUGIN_ARTIFACT_DOWNLOAD_FAILED")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", errors.New("PLUGIN_ARTIFACT_DOWNLOAD_FAILED")
	}
	tmp, err := os.CreateTemp(dir, ".download-")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	err = verifyArchive(response.Body, tmp, artifact.Sha256)
	if err = errors.Join(err, tmp.Close(), ctx.Err()); err != nil {
		return "", err
	}
	return path, os.Rename(tmp.Name(), path)
}

var errArtifactDigest = errors.New("PLUGIN_ARTIFACT_DIGEST_MISMATCH")

func verifyArchiveFile(path, digest string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	return verifyArchive(file, io.Discard, digest)
}

func verifyArchive(src io.Reader, dst io.Writer, expected string) error {
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(hash, dst), io.LimitReader(src, packageBytes+1))
	if err != nil {
		return err
	}
	if n > packageBytes || hex.EncodeToString(hash.Sum(nil)) != expected {
		return errArtifactDigest
	}
	return nil
}
