package extensions

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"sync"
)

const packageHashVersion = "vilox-package-v2"

type packageFile struct {
	relative string
	mode     fs.FileMode
	size     int64
	modified int64
}

type packageVerification struct {
	digest      string
	fingerprint string
}

var packageVerifications = struct {
	sync.Mutex
	entries map[string]packageVerification
}{
	entries: map[string]packageVerification{},
}

var errPackageIntegrity = errors.New("PLUGIN_PACKAGE_INTEGRITY")

// packageHash is the sha256 of every regular file in a plugin package:
// length-prefixed slash-separated relative path, file mode, content length and
// bytes. Lease and legacy hash files are engine bookkeeping, not package
// content.
func packageHash(dir string) (string, error) {
	files, err := packageFiles(dir)
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	if err = writeDigestString(hash, packageHashVersion); err != nil {
		return "", err
	}
	for _, file := range files {
		if err = writeDigestString(hash, file.relative); err != nil {
			return "", err
		}
		if err = writeDigestUint64(hash, uint64(file.mode)); err != nil {
			return "", err
		}
		if err = writeDigestUint64(hash, uint64(file.size)); err != nil {
			return "", err
		}
		f, openErr := os.Open(filepath.Join(dir, filepath.FromSlash(file.relative)))
		if openErr != nil {
			return "", openErr
		}
		written, copyErr := io.Copy(hash, io.LimitReader(f, file.size+1))
		closeErr := f.Close()
		if copyErr != nil {
			return "", copyErr
		}
		if closeErr != nil {
			return "", closeErr
		}
		if written != file.size {
			return "", errors.New("PLUGIN_PACKAGE_CHANGED")
		}
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// packageFingerprint captures the metadata that changes when package files
// are edited. Integrity checks reuse a verified digest until this changes.
func packageFingerprint(dir string) (string, error) {
	files, err := packageFiles(dir)
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	if err = writeDigestString(hash, packageHashVersion); err != nil {
		return "", err
	}
	for _, file := range files {
		if err = writeDigestString(hash, file.relative); err != nil {
			return "", err
		}
		if err = writeDigestUint64(hash, uint64(file.mode)); err != nil {
			return "", err
		}
		if err = writeDigestUint64(hash, uint64(file.size)); err != nil {
			return "", err
		}
		if err = writeDigestUint64(hash, uint64(file.modified)); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func packageFiles(dir string) ([]packageFile, error) {
	root, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !root.IsDir() {
		return nil, errPackageIntegrity
	}
	files := []packageFile{}
	err = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == ".lease" || rel == ".vilox-package-hash" {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errPackageIntegrity
		}
		files = append(files, packageFile{
			relative: rel,
			mode:     info.Mode().Perm(),
			size:     info.Size(),
			modified: info.ModTime().UnixNano(),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(files, func(i, j int) bool { return files[i].relative < files[j].relative })
	return files, nil
}

func writeDigestString(hash io.Writer, value string) error {
	if err := writeDigestUint64(hash, uint64(len(value))); err != nil {
		return err
	}
	_, err := io.WriteString(hash, value)
	return err
}

func writeDigestUint64(hash io.Writer, value uint64) error {
	var encoded [8]byte
	binary.BigEndian.PutUint64(encoded[:], value)
	_, err := hash.Write(encoded[:])
	return err
}

func verifyPackageIntegrity(dir, expectedDigest string) error {
	if expectedDigest == "" {
		return errPackageIntegrity
	}
	key, err := packageVerificationKey(dir)
	if err != nil {
		return errPackageIntegrity
	}
	fingerprint, err := packageFingerprint(key)
	if err != nil {
		return errPackageIntegrity
	}
	packageVerifications.Lock()
	cached, cachedOK := packageVerifications.entries[key]
	packageVerifications.Unlock()
	if cachedOK && cached.digest == expectedDigest && cached.fingerprint == fingerprint {
		return nil
	}
	actual, err := packageHash(key)
	if err != nil || actual != expectedDigest {
		packageVerifications.Lock()
		delete(packageVerifications.entries, key)
		packageVerifications.Unlock()
		return errPackageIntegrity
	}
	after, err := packageFingerprint(key)
	if err != nil || after != fingerprint {
		packageVerifications.Lock()
		delete(packageVerifications.entries, key)
		packageVerifications.Unlock()
		return errPackageIntegrity
	}
	packageVerifications.Lock()
	packageVerifications.entries[key] = packageVerification{digest: expectedDigest, fingerprint: after}
	packageVerifications.Unlock()
	return nil
}

func packageVerificationKey(dir string) (string, error) {
	key, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	return filepath.Clean(key), nil
}
