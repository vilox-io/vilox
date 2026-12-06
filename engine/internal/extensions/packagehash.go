package extensions

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// packageHash is the sha256 of every regular file in a plugin package: its
// slash-separated relative path, one NUL, its bytes, one NUL. The lease file
// is engine bookkeeping, not package content, and is left aside. A package
// the user edits hashes differently, which is what refuses an automatic
// update.
func packageHash(dir string) (string, error) {
	names := []string{}
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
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
		if rel == ".lease" || rel == ".vilox-package-hash" {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		names = append(names, rel)
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Strings(names)
	h := sha256.New()
	for _, rel := range names {
		f, err := os.Open(filepath.Join(dir, rel))
		if err != nil {
			return "", err
		}
		_, copyErr := io.Copy(h, strings.NewReader(filepath.ToSlash(rel)+"\x00"))
		if copyErr == nil {
			_, copyErr = io.Copy(h, f)
		}
		if copyErr == nil {
			_, copyErr = io.Copy(h, strings.NewReader("\x00"))
		}
		closeErr := f.Close()
		if copyErr != nil {
			return "", copyErr
		}
		if closeErr != nil {
			return "", closeErr
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// readPackageHash returns the hash recorded at install time, or "" when the
// package predates hash recording. An unreadable marker is a modification:
// it refuses the update rather than silently treating the package as clean.
func readPackageHash(dir string) (string, error) {
	b, err := os.ReadFile(filepath.Join(dir, ".vilox-package-hash"))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	hash := strings.TrimSpace(string(b))
	if len(hash) != sha256.Size*2 {
		return "", nil
	}
	if _, err := hex.DecodeString(hash); err != nil {
		return "", nil
	}
	return hash, nil
}

func writePackageHash(dir string) error {
	hash, err := packageHash(dir)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, ".vilox-package-hash"), []byte(hash+"\n"), 0600)
}

// locallyModified is whether the package at dir differs from what was
// installed: the recorded hash and the current content disagree. A missing
// record means the package predates hash recording or is a plain local
// install, which update refuses on its own upstream check instead.
func locallyModified(dir string) (bool, error) {
	recorded, err := readPackageHash(dir)
	if err != nil {
		return true, nil
	}
	if recorded == "" {
		return false, nil
	}
	current, err := packageHash(dir)
	if err != nil {
		return false, err
	}
	return current != recorded, nil
}
