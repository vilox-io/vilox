package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/vilox-io/vilox/engine/internal/providers"
)

const (
	maxLabCaseBytes   = 2 << 20
	maxLabConfigBytes = 1 << 20
)

var labPlatformOrder = [...]string{"android", "ios", "harmony"}

var labVersionPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-((0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*)(\.(0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*))*))?(\+([0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*))?$`)

func isLabPlatform(platform string) bool {
	for _, candidate := range labPlatformOrder {
		if platform == candidate {
			return true
		}
	}
	return false
}

func canonicalLabPlatforms(entries map[string]labInstalledPlatform) []string {
	platforms := make([]string, 0, len(entries))
	for _, platform := range labPlatformOrder {
		if _, exists := entries[platform]; exists {
			platforms = append(platforms, platform)
		}
	}
	return platforms
}

func validLabVersion(version string) bool {
	return labVersionPattern.MatchString(version)
}

func validLabSHA256(value string) bool {
	if len(value) != 64 {
		return false
	}
	for index := 0; index < len(value); index++ {
		character := value[index]
		if !(character >= '0' && character <= '9' || character >= 'a' && character <= 'f') {
			return false
		}
	}
	return true
}

func providersValidLabAppID(appID string) bool {
	return providers.ValidAppID(appID)
}

func validLabRelativePath(relative string) error {
	if relative == "" || len(relative) > 4096 || strings.HasPrefix(relative, "/") ||
		strings.ContainsAny(relative, "\\\x00") || path.IsAbs(relative) ||
		!filepath.IsLocal(filepath.FromSlash(relative)) {
		return errors.New("LAB_WORKSPACE_PATH_INVALID")
	}
	for _, character := range relative {
		if character < 0x20 || character == 0x7f {
			return errors.New("LAB_WORKSPACE_PATH_INVALID")
		}
	}
	for _, part := range strings.Split(relative, "/") {
		if part == "" || part == "." || part == ".." {
			return errors.New("LAB_WORKSPACE_PATH_INVALID")
		}
	}
	return nil
}

func labArtifactExtension(platform string) string {
	switch platform {
	case "android":
		return ".apk"
	case "ios":
		return ".app"
	case "harmony":
		return ".hap"
	default:
		return ""
	}
}

func validLabArtifactPath(platform, artifact string) bool {
	if !isLabPlatform(platform) || validLabRelativePath(artifact) != nil {
		return false
	}
	parts := strings.Split(artifact, "/")
	if len(parts) != 2 || parts[0] != "apps" {
		return false
	}
	extension := labArtifactExtension(platform)
	return len(parts[1]) > len(extension) && strings.HasSuffix(parts[1], extension)
}

func decodeLabJSON(raw []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return errors.New("INVALID_JSON_TRAILING_DATA")
	}
	return nil
}

func readLabRegularFile(root, relative string, max int64) ([]byte, bool, error) {
	if err := validLabRelativePath(relative); err != nil {
		return nil, false, err
	}
	base, err := os.OpenRoot(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	opened := []*os.Root{base}
	defer func() {
		for index := len(opened) - 1; index >= 0; index-- {
			_ = opened[index].Close()
		}
	}()

	parts := strings.Split(relative, "/")
	current := base
	for index := 0; index < len(parts)-1; index++ {
		part := parts[index]
		info, err := current.Lstat(part)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, false, nil
		}
		if err != nil {
			return nil, false, err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return nil, false, errors.New("LAB_WORKSPACE_PATH_INVALID")
		}
		next, err := current.OpenRoot(part)
		if err != nil {
			return nil, false, err
		}
		opened = append(opened, next)
		current = next
	}

	name := parts[len(parts)-1]
	info, err := current.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, false, errors.New("LAB_WORKSPACE_PATH_INVALID")
	}
	if info.Size() > max {
		return nil, false, errors.New("LAB_FILE_TOO_LARGE")
	}
	file, err := current.Open(name)
	if err != nil {
		return nil, false, err
	}
	openedInfo, statErr := file.Stat()
	if statErr != nil || !openedInfo.Mode().IsRegular() || !os.SameFile(info, openedInfo) {
		file.Close()
		if statErr != nil {
			return nil, false, statErr
		}
		return nil, false, errors.New("LAB_WORKSPACE_PATH_INVALID")
	}
	raw, readErr := io.ReadAll(io.LimitReader(file, max+1))
	closeErr := file.Close()
	if readErr != nil {
		return nil, false, readErr
	}
	if closeErr != nil {
		return nil, false, closeErr
	}
	if int64(len(raw)) > max {
		return nil, false, errors.New("LAB_FILE_TOO_LARGE")
	}
	return raw, true, nil
}

func labPathInfo(root, relative string) (fs.FileInfo, bool, error) {
	if err := validLabRelativePath(relative); err != nil {
		return nil, false, err
	}
	current := root
	parts := strings.Split(relative, "/")
	for index, part := range parts {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, false, nil
		}
		if err != nil {
			return nil, false, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, false, errors.New("LAB_WORKSPACE_PATH_INVALID")
		}
		if index < len(parts)-1 && !info.IsDir() {
			return nil, false, errors.New("LAB_WORKSPACE_PATH_INVALID")
		}
		if index == len(parts)-1 {
			return info, true, nil
		}
	}
	return nil, false, nil
}

func labArtifactHasContent(root, platform, artifact string) bool {
	if !validLabArtifactPath(platform, artifact) {
		return false
	}
	info, exists, err := labPathInfo(root, artifact)
	if err != nil || !exists {
		return false
	}
	if platform != "ios" {
		return info.Mode().IsRegular() && info.Size() > 0
	}
	if !info.IsDir() {
		return false
	}
	artifactRoot, err := os.OpenRoot(filepath.Join(root, filepath.FromSlash(artifact)))
	if err != nil {
		return false
	}
	defer artifactRoot.Close()
	nonempty := false
	invalid := false
	err = fs.WalkDir(artifactRoot.FS(), ".", func(_ string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.Type()&os.ModeSymlink != 0 {
			invalid = true
			return fs.SkipAll
		}
		if entry.IsDir() {
			return nil
		}
		entryInfo, infoErr := entry.Info()
		if infoErr != nil {
			return infoErr
		}
		if !entryInfo.Mode().IsRegular() {
			invalid = true
			return fs.SkipAll
		}
		if entryInfo.Size() > 0 {
			nonempty = true
			return fs.SkipAll
		}
		return nil
	})
	return err == nil && !invalid && nonempty
}

func discoverLabBundledPlatforms(root string, apps map[string]string) map[string]labInstalledPlatform {
	discovered := map[string]labInstalledPlatform{}
	appsDir := filepath.Join(root, "apps")
	info, err := os.Lstat(appsDir)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return discovered
	}
	entries, err := os.ReadDir(appsDir)
	if err != nil {
		return discovered
	}
	for _, entry := range entries {
		entryInfo, err := entry.Info()
		if err != nil || entryInfo.Mode()&os.ModeSymlink != 0 {
			continue
		}
		var platform string
		switch {
		case entryInfo.Mode().IsRegular() && strings.HasSuffix(entry.Name(), ".apk"):
			platform = "android"
		case entryInfo.Mode().IsRegular() && strings.HasSuffix(entry.Name(), ".hap"):
			platform = "harmony"
		case entryInfo.IsDir() && strings.HasSuffix(entry.Name(), ".app"):
			platform = "ios"
		default:
			continue
		}
		if _, exists := discovered[platform]; exists {
			continue
		}
		appID := apps[platform]
		artifact := path.Join("apps", entry.Name())
		if !providersValidLabAppID(appID) || !validLabArtifactPath(platform, artifact) ||
			!labArtifactHasContent(root, platform, artifact) {
			continue
		}
		discovered[platform] = labInstalledPlatform{AppID: appID, Artifact: artifact}
	}
	return discovered
}

type labExampleDocument struct {
	Name string            `json:"name"`
	Case string            `json:"case"`
	Apps map[string]string `json:"apps"`
}

func renderLabExample(name string, entries map[string]labInstalledPlatform) ([]byte, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(entries) == 0 {
		return nil, errors.New("LAB_INSTALL_EMPTY")
	}
	apps := map[string]string{}
	for _, platform := range canonicalLabPlatforms(entries) {
		entry := entries[platform]
		if !providersValidLabAppID(entry.AppID) || !validLabArtifactPath(platform, entry.Artifact) {
			return nil, errors.New("LAB_INSTALL_METADATA_INVALID")
		}
		apps[platform] = entry.AppID
	}
	return encodeLabJSON(labExampleDocument{Name: name, Case: labExampleCase, Apps: apps})
}

func renderLabConfig(entries map[string]labInstalledPlatform) ([]byte, error) {
	platforms := canonicalLabPlatforms(entries)
	if len(platforms) == 0 {
		return nil, errors.New("LAB_INSTALL_EMPTY")
	}
	for _, platform := range platforms {
		entry := entries[platform]
		if !providersValidLabAppID(entry.AppID) || !validLabArtifactPath(platform, entry.Artifact) {
			return nil, errors.New("LAB_INSTALL_METADATA_INVALID")
		}
	}
	sharedID := entries[platforms[0]].AppID
	var builder strings.Builder
	builder.WriteString("import { defineConfig } from '@vilox/test';\n\n")
	fmt.Fprintf(&builder, "const id = '%s';\n\n", jsSingleQuoted(sharedID))
	builder.WriteString("export default defineConfig({\n  app: {\n")
	for _, platform := range platforms {
		entry := entries[platform]
		idField := "id"
		if entry.AppID != sharedID {
			idField = "id: '" + jsSingleQuoted(entry.AppID) + "'"
		}
		artifact := jsSingleQuoted(entry.Artifact)
		switch platform {
		case "android":
			fmt.Fprintf(&builder, "    android: { %s, artifact: { simulator: '%s' } },\n", idField, artifact)
		case "ios":
			fmt.Fprintf(&builder, "    ios: { %s, artifact: { simulator: '%s' } },\n", idField, artifact)
		case "harmony":
			fmt.Fprintf(&builder, "    harmony: {\n      %s,\n      abilityName: 'EntryAbility',\n      launchType: 'singleton',\n      artifact: { simulator: '%s' },\n    },\n", idField, artifact)
		}
	}
	builder.WriteString("  },\n});\n")
	return []byte(builder.String()), nil
}

func renderLabInstallRecord(record labInstallRecord) ([]byte, error) {
	if err := validateLabInstallRecord(record); err != nil {
		return nil, err
	}
	return encodeLabJSON(record)
}

func encodeLabJSON(value any) ([]byte, error) {
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

func jsSingleQuoted(value string) string {
	value = strings.ReplaceAll(value, `\`, `\\`)
	return strings.ReplaceAll(value, `'`, `\'`)
}
