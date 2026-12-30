package casepkg

import (
	"bytes"
	"context"
	"errors"
	"image/png"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
)

var referenceKeyPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,119}$`)

// ReferenceDirectory identifies the owning package even for a nested entry.
func ReferenceDirectory(entry string) string {
	parts := strings.SplitN(entry, "/", 3)
	if len(parts) != 3 || parts[0] != "cases" || !stableIDPattern.MatchString(parts[1]) {
		return ""
	}
	return path.Join("cases", parts[1], "references")
}

// ReferencePath returns the workspace-relative path of a case package
// reference image. The key identifies the reference, platform narrows it to
// "ios", "android" or "harmony"; an empty platform names the shared image.
func ReferencePath(casePath, key, platform string) (string, error) {
	clean, err := cleanRelativePath(casePath)
	if err != nil || !strings.HasSuffix(clean, ".vilox.ts") || clean != casePath || strings.Contains(casePath, "\\") {
		return "", invalid("CASE_REFERENCE_PATH_INVALID", casePath)
	}
	dir := ReferenceDirectory(clean)
	if dir == "" {
		return "", invalid("CASE_REFERENCE_PATH_INVALID", casePath)
	}
	name, err := referenceFileName(key, platform)
	if err != nil {
		return "", err
	}
	return path.Join(dir, name), nil
}

func referenceFileName(key, platform string) (string, error) {
	if !referenceKeyPattern.MatchString(key) {
		return "", invalid("CASE_REFERENCE_KEY_INVALID", key)
	}
	switch platform {
	case "":
		return key + ".png", nil
	case "ios", "android", "harmony":
		return key + "." + platform + ".png", nil
	default:
		return "", invalid("CASE_REFERENCE_PLATFORM_INVALID", platform)
	}
}

// Only expose the same package paths that the case executor can select.
func IsReferencePath(name string) bool {
	if !fs.ValidPath(name) || path.Dir(name) != ReferenceDirectory(name) {
		return false
	}
	base := path.Base(name)
	key, platform, _ := strings.Cut(strings.TrimSuffix(base, ".png"), ".")
	expected, err := referenceFileName(key, platform)
	return err == nil && expected == base
}

// References can be replaced by authors. Check the current file under the
// workspace root and reject symbolic links at every package boundary.
func OpenReference(root *os.Root, name string) (*os.File, error) {
	if !IsReferencePath(name) {
		return nil, fs.ErrInvalid
	}
	for current := name; current != "."; current = path.Dir(current) {
		info, err := root.Lstat(current)
		if err != nil {
			return nil, err
		}
		if current == name && !info.Mode().IsRegular() || current != name && !info.IsDir() {
			return nil, fs.ErrInvalid
		}
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	// A complete header alone also accepts truncated or corrupt image data.
	if _, err = png.Decode(file); err == nil {
		_, err = file.Seek(0, io.SeekStart)
	}
	if err != nil {
		file.Close()
		return nil, fs.ErrInvalid
	}
	return file, nil
}

// PackageReferences lists the existing reference images of the packages the
// selected entries live in. A missing references directory collects nothing;
// the run resolves the image at execution and reports it unverified.
func PackageReferences(root string, entries map[string]bool) (map[string]bool, error) {
	directories := map[string]bool{}
	for entry := range entries {
		if dir := ReferenceDirectory(entry); dir != "" {
			directories[dir] = true
		}
	}
	found := map[string]bool{}
	for relative := range directories {
		dir := filepath.Join(root, filepath.FromSlash(relative))
		info, err := os.Lstat(dir)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return nil, err
		}
		if !info.IsDir() {
			return nil, invalid("CASE_REFERENCE_DIR_INVALID", relative)
		}
		realDir, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return nil, err
		}
		packageDir := filepath.Dir(dir)
		escape, err := filepath.Rel(packageDir, realDir)
		if err != nil || escape == ".." || strings.HasPrefix(escape, ".."+string(filepath.Separator)) {
			return nil, invalid("CASE_REFERENCE_PATH_INVALID", relative)
		}
		items, err := os.ReadDir(realDir)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			if item.IsDir() || !strings.HasSuffix(item.Name(), ".png") {
				continue
			}
			if !item.Type().IsRegular() {
				return nil, invalid("CASE_REFERENCE_FILE_INVALID", path.Join(relative, item.Name()))
			}
			found[path.Join(relative, item.Name())] = true
		}
	}
	return found, nil
}

// ReferenceChanges compares only the active package's reference files.
// Remote files removed from a manifest are no longer distributed, even if
// Git still contains the blob. A missing local file never implies deletion.
func ReferenceChanges(ctx context.Context, root, entry, remoteDir string) (contracts.CaseReferenceChanges, error) {
	delta := contracts.CaseReferenceChanges{PackageID: path.Base(path.Dir(ReferenceDirectory(entry))), Added: []string{}, Modified: []string{}, MissingLocal: []string{}}
	local, err := PackageReferences(root, map[string]bool{entry: true})
	if err != nil {
		return delta, err
	}
	remote := map[string]string{}
	if remoteDir != "" {
		manifest, err := LoadManifest(remoteDir)
		if err != nil {
			return delta, err
		}
		if manifest.ID != delta.PackageID {
			return delta, errors.New("CASE_PACKAGE_ID_MISMATCH")
		}
		for _, item := range manifest.Files {
			if path.Dir(item.Target) == ReferenceDirectory(entry) && IsReferencePath(item.Target) {
				remote[item.Target] = item.Path
			}
		}
	}
	for name := range local {
		if err := ctx.Err(); err != nil {
			return delta, err
		}
		if !IsReferencePath(name) {
			continue
		}
		rel, found := remote[name]
		if !found {
			delta.Added = append(delta.Added, name)
			continue
		}
		delete(remote, name)
		current, err := readWithinRoot(root, name)
		if err != nil {
			return delta, err
		}
		other, err := readWithinRoot(remoteDir, rel)
		if err != nil {
			return delta, err
		}
		if !bytes.Equal(current, other) {
			delta.Modified = append(delta.Modified, name)
		}
	}
	for name := range remote {
		delta.MissingLocal = append(delta.MissingLocal, name)
	}
	slices.Sort(delta.Added)
	slices.Sort(delta.Modified)
	slices.Sort(delta.MissingLocal)
	return delta, nil
}
