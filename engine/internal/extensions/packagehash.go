package extensions

import (
	"crypto/sha256"
	"encoding/hex"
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
// the user edits hashes differently.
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

func writePackageHash(dir string) error {
	hash, err := packageHash(dir)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, ".vilox-package-hash"), []byte(hash+"\n"), 0600)
}
