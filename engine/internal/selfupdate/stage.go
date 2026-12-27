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

// Stage owns one private download directory until it returns successfully.
// Only the caller may remove it afterwards. Other .update-* directories may
// still be in use by concurrent downloads.
func Stage(ctx context.Context, release *Release, parent string) (string, error) {
	if err := os.MkdirAll(parent, 0700); err != nil {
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
