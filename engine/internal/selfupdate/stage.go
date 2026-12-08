package selfupdate

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/vilox-io/vilox/engine/internal/payload"
)

// Stage downloads a verified release and unpacks it into a checked payload
// directory under parent/.update-*. The caller publishes that directory with
// runtimecontrol and removes it afterwards; nothing here touches the running
// Engine or the active pointer. Any failure removes the partial staging
// directory, so a daemon killed mid-stage leaves at most one inert
// .update-* folder that the next Stage overwrites by cleaning up first.
func Stage(ctx context.Context, release *Release, parent string) (string, error) {
	if err := cleanStale(parent); err != nil {
		return "", err
	}
	staging, err := os.MkdirTemp(parent, ".update-")
	if err != nil {
		return "", err
	}
	defer func() {
		if staging != "" {
			os.RemoveAll(staging)
		}
	}()
	archive := filepath.Join(staging, "payload.tar.gz")
	if err := Download(ctx, release, archive); err != nil {
		return "", err
	}
	payloadDir := filepath.Join(staging, "payload")
	if err := os.Mkdir(payloadDir, 0700); err != nil {
		return "", err
	}
	if err := unpack(ctx, archive, payloadDir); err != nil {
		return "", err
	}
	if err := os.Remove(archive); err != nil {
		return "", err
	}
	manifest, err := payload.Load(filepath.Join(payloadDir, "manifest.json"))
	if err != nil {
		return "", err
	}
	if manifest.Version != release.Version {
		return "", fmt.Errorf("UPDATE_VERSION_MISMATCH: the archive carries payload %s, not release %s", manifest.Version, release.Version)
	}
	// The caller owns the staging tree from here: it publishes payloadDir with
	// runtimecontrol and removes the rest of the directory afterwards.
	result := payloadDir
	staging = ""
	return result, nil
}

// cleanStale removes half-finished staging directories of a daemon killed
// mid-update. Only the .update-* prefix this package creates is touched.
func cleanStale(parent string) error {
	entries, err := os.ReadDir(parent)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), ".update-") {
			if err := os.RemoveAll(filepath.Join(parent, entry.Name())); err != nil {
				return fmt.Errorf("UPDATE_STAGING_CLEANUP: %v", err)
			}
		}
	}
	return nil
}

// unpack extracts a gzipped tar payload into destination. Paths are confined
// to destination outright — no symlinks, no absolute names, no escapes — and
// regular files keep only their executable bit, never a setuid or a wider
// permission than the umask would give.
func unpack(ctx context.Context, archive, destination string) error {
	file, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer file.Close()
	compressed, err := gzip.NewReader(file)
	if err != nil {
		return fmt.Errorf("UPDATE_ARCHIVE_INVALID: %v", err)
	}
	defer compressed.Close()
	reader := tar.NewReader(compressed)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("UPDATE_ARCHIVE_INVALID: %v", err)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		name := filepath.Clean(header.Name)
		if filepath.IsAbs(name) || name == ".." || strings.HasPrefix(name, ".."+string(filepath.Separator)) {
			return errors.New("UPDATE_ARCHIVE_PATH_ESCAPES")
		}
		target := filepath.Join(destination, name)
		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0700); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
				return err
			}
			mode := os.FileMode(0600)
			if header.FileInfo().Mode()&0111 != 0 {
				mode = 0700
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(out, io.LimitReader(reader, 1<<31))
			closeErr := out.Close()
			if copyErr != nil {
				return fmt.Errorf("UPDATE_ARCHIVE_WRITE: %v", copyErr)
			}
			if closeErr != nil {
				return closeErr
			}
		default:
			// Links, devices and fifos have no place in a runtime payload:
			// refusing the whole archive beats trusting a repackaged tree.
			return fmt.Errorf("UPDATE_ARCHIVE_ENTRY_UNSUPPORTED: %s", name)
		}
	}
}
