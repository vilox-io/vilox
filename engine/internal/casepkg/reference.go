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

// ReferencePath returns the workspace-relative path of a case package
// reference image. The key identifies the reference, platform narrows it to
// "ios", "android" or "harmony"; an empty platform names the shared image.
func ReferencePath(casePath, key, platform string) (string, error) {
	clean, err := cleanRelativePath(casePath)
	if err != nil || !strings.HasSuffix(clean, ".vilox.ts") || clean != casePath || strings.Contains(casePath, "\\") {
		return "", invalid("CASE_REFERENCE_PATH_INVALID", casePath)
	}
	parts := strings.Split(clean, "/")
	if len(parts) < 3 || parts[0] != "cases" || !stableIDPattern.MatchString(parts[1]) {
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
	return path.Join("cases", parts[1], "references", name+".png"), nil
}

// packageReferences lists the existing reference images of the packages the
// selected entries live in. A missing references directory collects nothing;
// the run resolves the image at execution and reports it unverified.
func packageReferences(root string, entries map[string]bool) (map[string]bool, error) {
	packages := map[string]bool{}
	for entry := range entries {
		parent, pkg, ok := strings.Cut(entry, "/")
		if !ok || parent != "cases" {
			continue
		}
		pkg, _, ok = strings.Cut(pkg, "/")
		if !ok || pkg == "" || !stableIDPattern.MatchString(pkg) {
			continue
		}
		packages[pkg] = true
	}
	found := map[string]bool{}
	for pkg := range packages {
		dir := filepath.Join(root, "cases", pkg, "references")
		info, err := os.Lstat(dir)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return nil, err
		}
		if !info.IsDir() {
			return nil, invalid("CASE_REFERENCE_DIR_INVALID", "cases/"+pkg+"/references")
		}
		realDir, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return nil, err
		}
		packageDir := filepath.Join(root, "cases", pkg)
		escape, err := filepath.Rel(packageDir, realDir)
		if err != nil || escape == ".." || strings.HasPrefix(escape, ".."+string(filepath.Separator)) {
			return nil, invalid("CASE_REFERENCE_PATH_INVALID", "cases/"+pkg+"/references")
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
				return nil, invalid("CASE_REFERENCE_FILE_INVALID", "cases/"+pkg+"/references/"+item.Name())
			}
			found["cases/"+pkg+"/references/"+item.Name()] = true
		}
	}
	return found, nil
}
