package extensions

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Update reinstalls an upstream-tracked plugin at the newest upstream commit.
// The package is immutable per version: when the upstream manifest still
// claims the version already installed, the update is refused because the
// publisher rewrote a released version. A locally edited package is never
// rewritten automatically. On success the previous version directory stays
// under packages/<id>/<version> for audit and manual rollback, the registry
// records it as previousVersion, and the check cache is dropped.
func (m Manager) Update(ctx context.Context, pluginID string, store *Store, reserved []string) (Installed, error) {
	if store == nil {
		return Installed{}, errors.New("PLUGIN_STORE_NOT_CONFIGURED")
	}
	lock, err := m.lock()
	if err != nil {
		return Installed{}, err
	}
	values, err := m.registry()
	if err != nil {
		unlock(lock)
		return Installed{}, err
	}
	r, ok := values[pluginID]
	if !ok {
		unlock(lock)
		return Installed{}, errors.New("PLUGIN_NOT_INSTALLED")
	}
	installed, err := m.installed(pluginID, r)
	if err != nil {
		unlock(lock)
		return Installed{}, err
	}
	upstream := installed.Upstream
	if upstream == nil && r.Upstream != nil {
		upstream = r.Upstream
	}
	if upstream == nil {
		unlock(lock)
		return Installed{}, errors.New("PLUGIN_UPSTREAM_NOT_TRACKED")
	}
	unlock(lock)

	modified, err := locallyModified(installed.Directory)
	if err != nil {
		return Installed{}, err
	}
	if modified {
		return Installed{}, errors.New("PLUGIN_LOCALLY_MODIFIED")
	}

	sha, _, _, err := store.LastCommit(ctx, upstream.Path, upstream.Ref)
	if err != nil {
		if IsGone(err) {
			return Installed{}, errors.New("PLUGIN_UPSTREAM_GONE")
		}
		return Installed{}, fmt.Errorf("PLUGIN_UPDATE_CHECK_FAILED: %w", err)
	}
	if upstream.Commit == sha {
		return Installed{}, errors.New("PLUGIN_ALREADY_CURRENT")
	}

	temp, err := os.MkdirTemp(m.directory(), ".update-")
	if err != nil {
		return Installed{}, err
	}
	defer os.RemoveAll(temp)
	archivePath := filepath.Join(temp, "archive.zip")
	if err = store.DownloadArchive(ctx, sha, archivePath); err != nil {
		return Installed{}, err
	}
	extracted := filepath.Join(temp, "extracted")
	if err = os.MkdirAll(extracted, 0700); err != nil {
		return Installed{}, err
	}
	if err = ExtractArchiveSubdir(archivePath, upstream.Path, extracted); err != nil {
		return Installed{}, err
	}

	manifest, err := ReadManifest(extracted)
	if err != nil {
		return Installed{}, err
	}
	if manifest.ID != pluginID {
		return Installed{}, errors.New("PLUGIN_UPDATE_ID_MISMATCH")
	}
	if manifest.Version == installed.Version {
		return Installed{}, errors.New("PLUGIN_UPDATE_VERSION_UNCHANGED")
	}

	// Install validates and copies into the immutable per-version directory.
	// It refuses when that version was ever installed before, which is the
	// version-immutability contract doing its work.
	fresh, err := m.Install(ctx, extracted, reserved)
	if err != nil {
		return Installed{}, err
	}

	// Record upstream provenance on the new registration and keep the old
	// version directory as the audit trail. The registry points at the new
	// version now; the previous one is restorable by hand or by reinstalling.
	lock, err = m.lock()
	if err != nil {
		return Installed{}, err
	}
	defer unlock(lock)
	values, err = m.registry()
	if err != nil {
		return Installed{}, err
	}
	current := values[pluginID]
	current.Upstream = &Upstream{Repo: upstream.Repo, Path: upstream.Path, Ref: upstream.Ref, Commit: sha}
	current.PreviousVersion = installed.Version
	values[pluginID] = current
	if err = m.save(values); err != nil {
		return Installed{}, err
	}
	m.forgetCheckCache(pluginID)
	fresh.Upstream = current.Upstream
	return fresh, nil
}

var errArchivePathEmpty = errors.New("archive path empty")

// ArchivePathEmpty reports whether err means the archive does not contain the
// requested subdirectory at all.
func ArchivePathEmpty(err error) bool { return errors.Is(err, errArchivePathEmpty) }

// ExtractArchiveSubdir unpacks the plugin directory out of a GitLab
// repository archive zip. GitLab wraps every member in a top-level
// "<project>-<sha>/" prefix directory; members outside the plugin path are
// skipped. Paths are validated exactly like a plain zip install.
func ExtractArchiveSubdir(archivePath, subdir, target string) error {
	r, err := zip.OpenReader(archivePath)
	if err != nil {
		return err
	}
	defer r.Close()
	prefix := ""
	found := false
	for _, f := range r.File {
		if prefix == "" {
			first := strings.SplitN(filepath.ToSlash(f.Name), "/", 2)
			if len(first) == 0 {
				continue
			}
			prefix = first[0]
		}
		rel := strings.TrimPrefix(filepath.ToSlash(f.Name), prefix+"/")
		if rel == filepath.ToSlash(f.Name) {
			continue
		}
		sub := filepath.ToSlash(subdir)
		if rel != sub && !strings.HasPrefix(rel, sub+"/") {
			continue
		}
		inner := strings.TrimPrefix(strings.TrimPrefix(rel, sub), "/")
		if inner == "" {
			continue
		}
		if f.FileInfo().IsDir() {
			continue
		}
		path := filepath.FromSlash(inner)
		if !RelativePath(path) || !f.Mode().IsRegular() {
			return errors.New("PLUGIN_PATH_INVALID")
		}
		found = true
		in, err := f.Open()
		if err != nil {
			return err
		}
		err = copyFile(filepath.Join(target, path), io.LimitReader(in, packageBytes+1), f.Mode())
		closeErr := in.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
	}
	if !found {
		return errArchivePathEmpty
	}
	return nil
}
