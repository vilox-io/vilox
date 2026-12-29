package casepkg

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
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
	if !referenceKeyPattern.MatchString(key) {
		return "", invalid("CASE_REFERENCE_KEY_INVALID", key)
	}
	name := key
	if platform != "" {
		switch platform {
		case "ios", "android", "harmony":
		default:
			return "", invalid("CASE_REFERENCE_PLATFORM_INVALID", platform)
		}
		name += "." + platform
	}
	return path.Join(dir, name+".png"), nil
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
