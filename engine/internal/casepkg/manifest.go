package casepkg

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

var stableIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

func LoadManifest(packageDir string) (Manifest, error) {
	root, err := filepath.Abs(packageDir)
	if err != nil {
		return Manifest{}, err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return Manifest{}, err
	}
	raw, err := readWithinRoot(root, ManifestName)
	if err != nil {
		return Manifest{}, err
	}
	var manifest Manifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return Manifest{}, invalid("CASE_MANIFEST_INVALID", err.Error())
	}
	if err := ValidateManifest(manifest); err != nil {
		return Manifest{}, err
	}
	return manifest, nil
}

func ValidApplicationID(id string) bool {
	return id != "." && id != ".." && stableIDPattern.MatchString(id)
}

func ValidateManifest(manifest Manifest) error {
	if manifest.SchemaVersion != 1 {
		return invalid("CASE_MANIFEST_SCHEMA_INVALID", "")
	}
	if !stableIDPattern.MatchString(manifest.ID) {
		return invalid("CASE_ID_INVALID", manifest.ID)
	}
	if strings.TrimSpace(manifest.App.ID) == "" {
		return invalid("CASE_APP_ID_REQUIRED", "")
	}
	if !ValidApplicationID(manifest.App.ID) {
		return invalid("CASE_APP_ID_INVALID", "")
	}
	if len(manifest.App.Platforms) == 0 {
		return invalid("CASE_PLATFORMS_REQUIRED", "")
	}
	seenPlatforms := map[string]bool{}
	for _, platform := range manifest.App.Platforms {
		switch platform {
		case "android", "ios", "harmony":
		default:
			return invalid("CASE_PLATFORM_INVALID", platform)
		}
		if seenPlatforms[platform] {
			return invalid("CASE_PLATFORM_DUPLICATE", platform)
		}
		seenPlatforms[platform] = true
	}
	if len(manifest.Entries) == 0 {
		return invalid("CASE_ENTRIES_REQUIRED", "")
	}
	if err := validateDependencies(manifest.Dependencies); err != nil {
		return err
	}
	byPath := map[string]File{}
	targets := map[string]string{}
	for _, item := range manifest.Files {
		cleanPath, err := cleanRelativePath(item.Path)
		if err != nil {
			return invalid("CASE_FILE_PATH_INVALID", item.Path)
		}
		cleanTarget, err := cleanWorkspaceTarget(item.Target)
		if err != nil {
			return invalid("CASE_FILE_TARGET_INVALID", item.Target)
		}
		if cleanPath == ManifestName {
			return invalid("CASE_FILE_PATH_RESERVED", cleanPath)
		}
		switch item.Kind {
		case KindCase, KindHelper, KindData, KindBaseline, KindMock:
		default:
			return invalid("CASE_FILE_KIND_INVALID", item.Kind)
		}
		if _, exists := byPath[cleanPath]; exists {
			return invalid("CASE_FILE_PATH_DUPLICATE", cleanPath)
		}
		if other, exists := targets[cleanTarget]; exists {
			return invalid("CASE_FILE_TARGET_DUPLICATE", other+" and "+cleanPath)
		}
		byPath[cleanPath] = File{Path: cleanPath, Target: cleanTarget, Kind: item.Kind}
		targets[cleanTarget] = cleanPath
	}
	seenEntries := map[string]bool{}
	for _, entry := range manifest.Entries {
		cleanEntry, err := cleanRelativePath(entry)
		if err != nil || !strings.HasSuffix(cleanEntry, ".vilox.ts") {
			return invalid("CASE_ENTRY_INVALID", entry)
		}
		if seenEntries[cleanEntry] {
			return invalid("CASE_ENTRY_DUPLICATE", cleanEntry)
		}
		seenEntries[cleanEntry] = true
		item, ok := byPath[cleanEntry]
		if !ok || item.Kind != KindCase {
			return invalid("CASE_ENTRY_NOT_LISTED", entry)
		}
		if !strings.HasPrefix(item.Target, "cases/"+manifest.ID+"/") {
			return invalid("CASE_ENTRY_TARGET_INVALID", item.Target)
		}
	}
	for _, confirmation := range manifest.AuthorConfirmations {
		if confirmation.Reason == "" {
			return invalid("CASE_AUTHOR_CONFIRMATION_INVALID", confirmation.File)
		}
	}
	return nil
}

func ContentDigest(packageDir string) (string, error) {
	manifest, err := LoadManifest(packageDir)
	if err != nil {
		return "", err
	}
	root, err := filepath.EvalSymlinks(packageDir)
	if err != nil {
		return "", err
	}
	files := append([]File{{Path: ManifestName}}, manifest.Files...)
	slices.SortFunc(files, func(a, b File) int {
		return strings.Compare(a.Path, b.Path)
	})
	hash := sha256.New()
	for _, item := range files {
		raw, err := readWithinRoot(root, item.Path)
		if err != nil {
			return "", err
		}
		hash.Write([]byte(item.Path))
		hash.Write([]byte{0})
		hash.Write(raw)
		hash.Write([]byte{0})
	}
	return "sha256:" + hex.EncodeToString(hash.Sum(nil)), nil
}

func cleanRelativePath(value string) (string, error) {
	if filepath.IsAbs(value) {
		return "", errors.New("absolute")
	}
	clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(value)))
	if !fs.ValidPath(clean) || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", errors.New("invalid")
	}
	return clean, nil
}

func cleanWorkspaceTarget(value string) (string, error) {
	if filepath.IsAbs(value) {
		return "", errors.New("absolute")
	}
	clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(value)))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || !fs.ValidPath(clean) {
		return "", errors.New("invalid")
	}
	return clean, nil
}

func fileDigest(raw []byte) string {
	hash := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(hash[:])
}

func digestIfPresent(root string, manifest Manifest, filePath string) (string, bool, error) {
	if filePath == ManifestName {
		raw, err := os.ReadFile(filepath.Join(root, ManifestName))
		if errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		}
		if err != nil {
			return "", false, err
		}
		return fileDigest(raw), true, nil
	}
	for _, item := range manifest.Files {
		if item.Path != filePath {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(item.Path)))
		if errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		}
		if err != nil {
			return "", false, err
		}
		return fileDigest(raw), true, nil
	}
	return "", false, nil
}
