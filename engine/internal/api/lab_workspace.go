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

	"github.com/vilox-io/vilox/engine/contracts"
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
	if config, present, err := readLabRegularFile(root, labExampleConfig, maxLabConfigBytes); err == nil && present && len(bytes.TrimSpace(config)) > 0 {
		for _, platform := range labPlatformOrder {
			fields, found, parseErr := parseLabConfigPlatform(config, platform)
			if parseErr != nil || !found {
				continue
			}
			entry := labInstalledPlatform{AppID: fields.AppID, Artifact: fields.Artifact}
			if providersValidLabAppID(entry.AppID) && validLabArtifactPath(platform, entry.Artifact) &&
				labArtifactHasContent(root, platform, entry.Artifact) {
				discovered[platform] = entry
			}
		}
	}
	hints := map[string]string{}
	if example, present, err := readLabRegularFile(root, labExampleManifest, maxLabReleaseMetadataBytes); err == nil && present {
		var document labExampleDocument
		if json.Unmarshal(example, &document) == nil {
			for platform, appID := range document.Apps {
				if isLabPlatform(platform) && providersValidLabAppID(appID) {
					hints[platform] = appID
				}
			}
		}
	}
	for platform, appID := range apps {
		if _, exists := hints[platform]; !exists && isLabPlatform(platform) && providersValidLabAppID(appID) {
			hints[platform] = appID
		}
	}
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
		appID := hints[platform]
		artifact := path.Join("apps", entry.Name())
		if !providersValidLabAppID(appID) || !validLabArtifactPath(platform, artifact) ||
			!labArtifactHasContent(root, platform, artifact) {
			continue
		}
		discovered[platform] = labInstalledPlatform{AppID: appID, Artifact: artifact}
	}
	return discovered
}

func projectWorkspaceExampleVersion(workspace contracts.Workspace) contracts.Workspace {
	workspace.ExampleVersion = ""
	if !isLabWorkspace(workspace) {
		return workspace
	}
	record, found, err := readLabInstallRecord(workspace.Root)
	if err != nil || !found {
		return workspace
	}
	workspace.ExampleVersion = record.Version
	return workspace
}

func projectLabWorkspace(workspace contracts.Workspace, entries map[string]labInstalledPlatform, exampleVersion string) (contracts.Workspace, bool) {
	changed := false
	if workspace.ExampleVersion != exampleVersion {
		workspace.ExampleVersion = exampleVersion
		changed = true
	}
	if workspace.AppID != labApplicationID {
		workspace.AppID = labApplicationID
		changed = true
	}
	apps := make(map[string]string, len(workspace.Apps)+len(entries))
	for key, value := range workspace.Apps {
		apps[key] = value
	}
	for _, platform := range labPlatformOrder {
		entry, installed := entries[platform]
		if installed {
			if apps[platform] != entry.AppID {
				apps[platform] = entry.AppID
				changed = true
			}
			continue
		}
		if _, exists := apps[platform]; exists {
			delete(apps, platform)
			changed = true
		}
	}
	if changed {
		workspace.Apps = apps
	}
	return workspace, changed
}

type labExampleDocument struct {
	Name string            `json:"name"`
	Case string            `json:"case"`
	Apps map[string]string `json:"apps"`
}

func mergeLabExampleUpdate(
	existing []byte,
	present bool,
	name string,
	entries map[string]labInstalledPlatform,
	prepared []labPreparedPlatform,
) ([]byte, bool, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = labWorkspaceName
	}
	if !present || len(bytes.TrimSpace(existing)) == 0 {
		apps := map[string]any{}
		for _, platform := range canonicalLabPlatforms(entries) {
			entry := entries[platform]
			if !providersValidLabAppID(entry.AppID) || !validLabArtifactPath(platform, entry.Artifact) {
				return nil, false, errors.New("LAB_INSTALL_METADATA_INVALID")
			}
			apps[platform] = entry.AppID
		}
		if len(apps) == 0 {
			return nil, false, errors.New("LAB_INSTALL_EMPTY")
		}
		raw, err := encodeLabJSON(map[string]any{
			"name": name,
			"case": labExampleCase,
			"apps": apps,
		})
		if err != nil {
			return nil, false, err
		}
		return raw, true, nil
	}
	var document map[string]any
	if err := decodeLabJSONObject(existing, &document); err != nil {
		return nil, false, fmt.Errorf("LAB_EXAMPLE_MANIFEST_INVALID: %w", err)
	}
	changed := false
	if value, ok := document["name"].(string); !ok || strings.TrimSpace(value) == "" {
		document["name"] = name
		changed = true
	}
	if value, ok := document["case"].(string); !ok || strings.TrimSpace(value) == "" {
		document["case"] = labExampleCase
		changed = true
	}
	apps, ok := document["apps"].(map[string]any)
	if !ok {
		if document["apps"] != nil {
			return nil, false, errors.New("LAB_EXAMPLE_MANIFEST_INVALID")
		}
		apps = map[string]any{}
		document["apps"] = apps
		changed = true
	}
	for _, item := range prepared {
		if !providersValidLabAppID(item.entry.AppID) {
			return nil, false, errors.New("LAB_INSTALL_METADATA_INVALID")
		}
		if current, exists := apps[item.platform]; !exists || current != item.entry.AppID {
			apps[item.platform] = item.entry.AppID
			changed = true
		}
	}
	if !changed {
		return existing, false, nil
	}
	raw, err := encodeLabJSON(document)
	if err != nil {
		return nil, false, err
	}
	return raw, true, nil
}

func renderLabConfig(entries map[string]labInstalledPlatform, blocks map[string]string) ([]byte, error) {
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
		raw := blocks[platform]
		if strings.TrimSpace(raw) == "" {
			raw = fallbackLabPlatformBlock(platform, entry, entry.AppID == sharedID)
		}
		block, err := normalizeLabPlatformBlock(raw, entry.AppID, entry.AppID == sharedID)
		if err != nil {
			return nil, err
		}
		lines := strings.Split(block, "\n")
		for index, line := range lines {
			if line != "" {
				builder.WriteString("    ")
				builder.WriteString(line)
			}
			if index == len(lines)-1 {
				builder.WriteString(",")
			}
			builder.WriteString("\n")
		}
	}
	builder.WriteString("  },\n});\n")
	return []byte(builder.String()), nil
}

func fallbackLabPlatformBlock(platform string, entry labInstalledPlatform, useShorthand bool) string {
	idField := "id"
	if !useShorthand {
		idField = "id: '" + jsSingleQuoted(entry.AppID) + "'"
	}
	artifact := jsSingleQuoted(entry.Artifact)
	switch platform {
	case "android":
		return fmt.Sprintf("android: { %s, artifact: { simulator: '%s' } }", idField, artifact)
	case "ios":
		return fmt.Sprintf("ios: { %s, artifact: { simulator: '%s' } }", idField, artifact)
	case "harmony":
		return fmt.Sprintf("harmony: {\n  %s,\n  abilityName: 'EntryAbility',\n  launchType: 'singleton',\n  artifact: { simulator: '%s' },\n}", idField, artifact)
	default:
		return ""
	}
}

func mergeLabConfig(existing []byte, entries map[string]labInstalledPlatform, prepared []labPreparedPlatform) ([]byte, bool, error) {
	if len(prepared) == 0 {
		return existing, false, nil
	}
	blocks := map[string]string{}
	for _, item := range prepared {
		blocks[item.platform] = item.configBlock
	}
	if len(bytes.TrimSpace(existing)) == 0 {
		rendered, err := renderLabConfig(entries, blocks)
		if err != nil {
			return nil, false, err
		}
		return rendered, true, nil
	}
	updated := existing
	changed := false
	for _, item := range prepared {
		useShorthand := labConfigDeclaresID(updated, item.entry.AppID)
		next, itemChanged, err := updateLabPlatformBlock(updated, item.platform, item.entry, useShorthand)
		if err != nil {
			return nil, false, fmt.Errorf("LAB_CONFIG_INVALID: %w", err)
		}
		if itemChanged {
			updated = next
			changed = true
		}
	}
	appOpen, appClose, appFound, err := labTSAppObject(updated)
	if err != nil {
		return nil, false, fmt.Errorf("LAB_CONFIG_INVALID: %w", err)
	}
	if !appFound {
		outerOpen, outerClose, found, err := findLabTSConfigObject(updated)
		if err != nil {
			return nil, false, fmt.Errorf("LAB_CONFIG_INVALID: %w", err)
		}
		if !found {
			return nil, false, errors.New("LAB_CONFIG_INVALID")
		}
		outerProps, err := findLabTSProperties(updated, outerOpen, outerClose)
		if err != nil {
			return nil, false, fmt.Errorf("LAB_CONFIG_INVALID: %w", err)
		}
		var appBuilder strings.Builder
		appBuilder.WriteString("app: {\n")
		for _, platform := range canonicalLabPlatforms(entries) {
			entry := entries[platform]
			raw := blocks[platform]
			if strings.TrimSpace(raw) == "" {
				raw = fallbackLabPlatformBlock(platform, entry, false)
			}
			normalized, err := normalizeLabPlatformBlock(raw, entry.AppID, false)
			if err != nil {
				return nil, false, fmt.Errorf("LAB_CONFIG_INVALID: %w", err)
			}
			lines := strings.Split(normalized, "\n")
			for index, line := range lines {
				appBuilder.WriteString("  ")
				appBuilder.WriteString(line)
				if index == len(lines)-1 {
					appBuilder.WriteString(",")
				}
				appBuilder.WriteString("\n")
			}
		}
		appBuilder.WriteString("}")
		updated, err = appendLabTSObjectProperties(updated, outerOpen, outerClose, outerProps, []string{appBuilder.String()})
		if err != nil {
			return nil, false, err
		}
		return updated, true, nil
	}
	appProps, err := findLabTSProperties(updated, appOpen, appClose)
	if err != nil {
		return nil, false, fmt.Errorf("LAB_CONFIG_INVALID: %w", err)
	}
	present := map[string]bool{}
	for _, prop := range appProps {
		present[prop.key] = true
	}
	var missing []labPreparedPlatform
	for _, item := range prepared {
		if !present[item.platform] {
			missing = append(missing, item)
		}
	}
	if len(missing) == 0 {
		return updated, changed, nil
	}
	var blocksToInsert []string
	for _, item := range missing {
		raw := item.configBlock
		if strings.TrimSpace(raw) == "" {
			raw = fallbackLabPlatformBlock(item.platform, item.entry, false)
		}
		useShorthand := labConfigDeclaresID(updated, item.entry.AppID)
		normalized, err := normalizeLabPlatformBlock(raw, item.entry.AppID, useShorthand)
		if err != nil {
			return nil, false, fmt.Errorf("LAB_CONFIG_INVALID: %w", err)
		}
		blocksToInsert = append(blocksToInsert, normalized)
	}
	updated, err = appendLabTSObjectProperties(updated, appOpen, appClose, appProps, blocksToInsert)
	if err != nil {
		return nil, false, err
	}
	return updated, true, nil
}

func labTSAppObject(src []byte) (int, int, bool, error) {
	outerOpen, outerClose, found, err := findLabTSConfigObject(src)
	if err != nil {
		return 0, 0, false, err
	}
	if !found {
		return 0, 0, false, nil
	}
	outerProps, err := findLabTSProperties(src, outerOpen, outerClose)
	if err != nil {
		return 0, 0, false, err
	}
	prop := lastLabTSProperty(outerProps, "app")
	if prop == nil {
		return 0, 0, false, nil
	}
	if prop.shorthand || prop.objectOpen < 0 {
		return 0, 0, false, errors.New("app must be an object literal")
	}
	return prop.objectOpen, prop.objectClose, true, nil
}

func updateLabPlatformBlock(src []byte, platform string, entry labInstalledPlatform, useShorthand bool) ([]byte, bool, error) {
	appOpen, appClose, found, err := labTSAppObject(src)
	if err != nil || !found {
		return src, false, err
	}
	appProps, err := findLabTSProperties(src, appOpen, appClose)
	if err != nil {
		return nil, false, err
	}
	platformProp := lastLabTSProperty(appProps, platform)
	if platformProp == nil {
		return src, false, nil
	}
	if platformProp.shorthand || platformProp.objectOpen < 0 {
		return nil, false, errors.New("platform must be an object literal")
	}
	updated := src
	changed := false
	rawBlock := string(src[platformProp.keyStart:platformProp.valueEnd])
	normalized, err := normalizeLabPlatformBlock(rawBlock, entry.AppID, useShorthand)
	if err != nil {
		return nil, false, err
	}
	if normalized != rawBlock {
		replaced := make([]byte, 0, len(src)+len(normalized))
		replaced = append(replaced, src[:platformProp.keyStart]...)
		replaced = append(replaced, normalized...)
		replaced = append(replaced, src[platformProp.valueEnd:]...)
		updated = replaced
		changed = true
	}
	appOpen, appClose, found, err = labTSAppObject(updated)
	if err != nil || !found {
		return nil, false, err
	}
	appProps, err = findLabTSProperties(updated, appOpen, appClose)
	if err != nil {
		return nil, false, err
	}
	platformProp = lastLabTSProperty(appProps, platform)
	if platformProp == nil || platformProp.objectOpen < 0 {
		return nil, false, errors.New("platform must be an object literal")
	}
	platformProps, err := findLabTSProperties(updated, platformProp.objectOpen, platformProp.objectClose)
	if err != nil {
		return nil, false, err
	}
	quotedArtifact := "'" + jsSingleQuoted(entry.Artifact) + "'"
	artifactProp := lastLabTSProperty(platformProps, "artifact")
	if artifactProp == nil {
		next, err := appendLabTSObjectProperties(
			updated,
			platformProp.objectOpen,
			platformProp.objectClose,
			platformProps,
			[]string{"artifact: { simulator: " + quotedArtifact + " }"},
		)
		if err != nil {
			return nil, false, err
		}
		return next, true, nil
	}
	if artifactProp.shorthand || artifactProp.objectOpen < 0 {
		replaced := make([]byte, 0, len(updated)+len(quotedArtifact))
		replaced = append(replaced, updated[:artifactProp.valueStart]...)
		if artifactProp.shorthand {
			replaced = append(replaced, ": "...)
		}
		replaced = append(replaced, "{ simulator: "...)
		replaced = append(replaced, quotedArtifact...)
		replaced = append(replaced, " }"...)
		replaced = append(replaced, updated[artifactProp.valueEnd:]...)
		return replaced, true, nil
	}
	artifactProps, err := findLabTSProperties(updated, artifactProp.objectOpen, artifactProp.objectClose)
	if err != nil {
		return nil, false, err
	}
	simulatorProp := lastLabTSProperty(artifactProps, "simulator")
	if simulatorProp == nil {
		next, err := appendLabTSObjectProperties(
			updated,
			artifactProp.objectOpen,
			artifactProp.objectClose,
			artifactProps,
			[]string{"simulator: " + quotedArtifact},
		)
		if err != nil {
			return nil, false, err
		}
		return next, true, nil
	}
	if !simulatorProp.shorthand {
		if current, ok := labTSPropertyString(updated, *simulatorProp); ok && current == entry.Artifact {
			return updated, changed, nil
		}
	}
	replacement := quotedArtifact
	if simulatorProp.shorthand {
		replacement = "simulator: " + quotedArtifact
	}
	start, end := simulatorProp.valueStart, simulatorProp.valueEnd
	if simulatorProp.shorthand {
		start, end = simulatorProp.keyStart, simulatorProp.keyEnd
	}
	replaced := make([]byte, 0, len(updated)+len(replacement))
	replaced = append(replaced, updated[:start]...)
	replaced = append(replaced, replacement...)
	replaced = append(replaced, updated[end:]...)
	return replaced, true, nil
}

type labTSProperty struct {
	key         string
	keyStart    int
	keyEnd      int
	valueStart  int
	valueEnd    int
	objectOpen  int
	objectClose int
	shorthand   bool
}

func lastLabTSProperty(properties []labTSProperty, key string) *labTSProperty {
	for index := len(properties) - 1; index >= 0; index-- {
		if properties[index].key == key {
			return &properties[index]
		}
	}
	return nil
}

func labTSIsIdentifierStart(value byte) bool {
	return value >= 'a' && value <= 'z' || value >= 'A' && value <= 'Z' || value == '_' || value == '$'
}

func labTSIsIdentifierPart(value byte) bool {
	return labTSIsIdentifierStart(value) || value >= '0' && value <= '9'
}

func skipLabTSTrivia(src []byte, index, end int) (int, error) {
	for index < end {
		switch src[index] {
		case ' ', '\t', '\n', '\r', '\f', '\v':
			index++
			continue
		case '/':
			if index+1 >= end {
				return index, nil
			}
			if src[index+1] == '/' {
				index += 2
				for index < end && src[index] != '\n' {
					index++
				}
				continue
			}
			if src[index+1] == '*' {
				closeAt := bytes.Index(src[index+2:end], []byte("*/"))
				if closeAt < 0 {
					return 0, errors.New("unterminated comment")
				}
				index += 2 + closeAt + 2
				continue
			}
		}
		return index, nil
	}
	return index, nil
}

func scanLabTSString(src []byte, index, end int) (int, error) {
	quote := src[index]
	index++
	for index < end {
		switch src[index] {
		case '\\':
			index += 2
		case quote:
			return index + 1, nil
		default:
			index++
		}
	}
	return 0, errors.New("unterminated string")
}

type labTSScanState struct {
	regexAllowed        bool
	afterDot            bool
	pendingControlParen bool
	controlParens       []bool
}

func newLabTSScanState() labTSScanState {
	return labTSScanState{regexAllowed: true}
}

func (state *labTSScanState) takeValue() {
	state.regexAllowed = false
	state.afterDot = false
	state.pendingControlParen = false
}

func (state *labTSScanState) takeIdentifier(value string) {
	if state.afterDot {
		state.regexAllowed = false
		state.pendingControlParen = false
	} else {
		state.regexAllowed = labTSKeywordAllowsRegex(value)
		state.pendingControlParen = labTSKeywordStartsControlParen(value)
	}
	state.afterDot = false
}

func (state *labTSScanState) takeOperator() {
	state.regexAllowed = true
	state.afterDot = false
	state.pendingControlParen = false
}

func (state *labTSScanState) takePropertyDot() {
	state.regexAllowed = false
	state.afterDot = true
	state.pendingControlParen = false
}

func (state *labTSScanState) takeOpenDelimiter() {
	state.regexAllowed = true
	state.afterDot = false
	state.pendingControlParen = false
}

func (state *labTSScanState) takeOpenParen() {
	state.controlParens = append(state.controlParens, state.pendingControlParen)
	state.regexAllowed = true
	state.afterDot = false
	state.pendingControlParen = false
}

func (state *labTSScanState) takeCloseParen() {
	state.regexAllowed = false
	if len(state.controlParens) > 0 {
		last := len(state.controlParens) - 1
		state.regexAllowed = state.controlParens[last]
		state.controlParens = state.controlParens[:last]
	}
	state.afterDot = false
	state.pendingControlParen = false
}

func labTSKeywordAllowsRegex(value string) bool {
	switch value {
	case "return", "throw", "case", "delete", "void", "typeof", "new", "in",
		"instanceof", "yield", "await", "else", "do", "default":
		return true
	}
	return false
}

func labTSKeywordStartsControlParen(value string) bool {
	switch value {
	case "if", "while", "for", "with":
		return true
	}
	return false
}

func scanLabTSRegex(src []byte, index, end int) (int, error) {
	if index < 0 || index >= end || src[index] != '/' {
		return 0, errors.New("invalid regular expression literal")
	}
	if index+1 >= end || src[index+1] == '/' || src[index+1] == '*' {
		return 0, errors.New("unterminated regular expression literal")
	}
	inClass := false
	index++
	for index < end {
		switch src[index] {
		case '\\':
			if index+1 >= end || src[index+1] == '\n' || src[index+1] == '\r' {
				return 0, errors.New("unterminated regular expression literal")
			}
			index += 2
		case '\n', '\r':
			return 0, errors.New("unterminated regular expression literal")
		case '[':
			inClass = true
			index++
		case ']':
			inClass = false
			index++
		case '/':
			if inClass {
				index++
				continue
			}
			index++
			for index < end && labTSIsIdentifierPart(src[index]) {
				index++
			}
			return index, nil
		default:
			index++
		}
	}
	return 0, errors.New("unterminated regular expression literal")
}

type labTSScanStep struct {
	next       int
	identifier string
	delimiter  byte
}

func scanLabTSStep(src []byte, index, end int, state *labTSScanState) (labTSScanStep, error) {
	character := src[index]
	switch {
	case character == '\'' || character == '"' || character == '`':
		next, err := scanLabTSString(src, index, end)
		if err != nil {
			return labTSScanStep{}, err
		}
		state.takeValue()
		return labTSScanStep{next: next}, nil
	case character == '/':
		if state.regexAllowed {
			next, err := scanLabTSRegex(src, index, end)
			if err != nil {
				return labTSScanStep{}, err
			}
			state.takeValue()
			return labTSScanStep{next: next}, nil
		}
		state.takeOperator()
		return labTSScanStep{next: index + 1}, nil
	case labTSIsIdentifierStart(character):
		next := index + 1
		for next < end && labTSIsIdentifierPart(src[next]) {
			next++
		}
		identifier := string(src[index:next])
		state.takeIdentifier(identifier)
		return labTSScanStep{next: next, identifier: identifier}, nil
	case character >= '0' && character <= '9':
		state.takeValue()
		return labTSScanStep{next: index + 1}, nil
	case character == '{' || character == '[':
		state.takeOpenDelimiter()
		return labTSScanStep{next: index + 1, delimiter: character}, nil
	case character == '}' || character == ']':
		state.takeValue()
		return labTSScanStep{next: index + 1, delimiter: character}, nil
	case character == '(':
		state.takeOpenParen()
		return labTSScanStep{next: index + 1, delimiter: character}, nil
	case character == ')':
		state.takeCloseParen()
		return labTSScanStep{next: index + 1, delimiter: character}, nil
	case character == '.':
		if index+2 < end && src[index+1] == '.' && src[index+2] == '.' {
			state.takeOperator()
			return labTSScanStep{next: index + 3}, nil
		}
		state.takePropertyDot()
		return labTSScanStep{next: index + 1}, nil
	case character == '?':
		if index+1 < end && src[index+1] == '.' &&
			!(index+2 < end && src[index+2] >= '0' && src[index+2] <= '9') {
			state.takePropertyDot()
			return labTSScanStep{next: index + 2}, nil
		}
		state.takeOperator()
		return labTSScanStep{next: index + 1}, nil
	case character == '!' && !state.regexAllowed:
		state.takeValue()
		return labTSScanStep{next: index + 1}, nil
	case character == '+' || character == '-':
		if index+1 < end && src[index+1] == character {
			state.takeValue()
			return labTSScanStep{next: index + 2}, nil
		}
		state.takeOperator()
		return labTSScanStep{next: index + 1}, nil
	default:
		state.takeOperator()
		return labTSScanStep{next: index + 1}, nil
	}
}

func matchingLabTSDelimiter(src []byte, open, end int) (int, error) {
	if open < 0 || open >= end {
		return 0, errors.New("invalid delimiter")
	}
	var closeByte byte
	switch src[open] {
	case '{':
		closeByte = '}'
	case '[':
		closeByte = ']'
	case '(':
		closeByte = ')'
	default:
		return 0, errors.New("invalid delimiter")
	}
	openByte := src[open]
	depth := 0
	index := open
	state := newLabTSScanState()
	for index < end {
		next, err := skipLabTSTrivia(src, index, end)
		if err != nil {
			return 0, err
		}
		index = next
		if index >= end {
			break
		}
		step, err := scanLabTSStep(src, index, end, &state)
		if err != nil {
			return 0, err
		}
		if step.delimiter == openByte {
			depth++
		} else if step.delimiter == closeByte {
			depth--
			if depth == 0 {
				return step.next - 1, nil
			}
		}
		index = step.next
	}
	return 0, errors.New("unterminated delimiter")
}

func decodeLabTSTokenKey(src []byte, index, end int) (string, int, error) {
	if index >= end {
		return "", index, errors.New("missing property key")
	}
	character := src[index]
	if character == '\'' || character == '"' {
		next, err := scanLabTSString(src, index, end)
		if err != nil {
			return "", index, err
		}
		raw := src[index+1 : next-1]
		var builder strings.Builder
		for position := 0; position < len(raw); position++ {
			if raw[position] == '\\' && position+1 < len(raw) {
				position++
			}
			builder.WriteByte(raw[position])
		}
		return builder.String(), next, nil
	}
	if labTSIsIdentifierStart(character) {
		next := index + 1
		for next < end && labTSIsIdentifierPart(src[next]) {
			next++
		}
		return string(src[index:next]), next, nil
	}
	if character >= '0' && character <= '9' {
		next := index + 1
		for next < end && (src[next] >= '0' && src[next] <= '9' || src[next] == '.') {
			next++
		}
		return string(src[index:next]), next, nil
	}
	return "", index, errors.New("invalid property key")
}

func scanLabTSExpressionEnd(src []byte, index, end int) (int, error) {
	braceDepth, bracketDepth, parenDepth := 0, 0, 0
	lastEnd := index
	state := newLabTSScanState()
	for index < end {
		next, err := skipLabTSTrivia(src, index, end)
		if err != nil {
			return 0, err
		}
		index = next
		if index >= end {
			break
		}
		if braceDepth == 0 && bracketDepth == 0 && parenDepth == 0 && src[index] == ',' {
			break
		}
		step, err := scanLabTSStep(src, index, end, &state)
		if err != nil {
			return 0, err
		}
		switch step.delimiter {
		case '{':
			braceDepth++
		case '}':
			if braceDepth == 0 && bracketDepth == 0 && parenDepth == 0 {
				return 0, errors.New("unexpected closing brace")
			}
			if braceDepth > 0 {
				braceDepth--
			}
		case '[':
			bracketDepth++
		case ']':
			if bracketDepth > 0 {
				bracketDepth--
			}
		case '(':
			parenDepth++
		case ')':
			if parenDepth > 0 {
				parenDepth--
			}
		}
		index = step.next
		lastEnd = index
	}
	if braceDepth != 0 || bracketDepth != 0 || parenDepth != 0 {
		return 0, errors.New("unterminated expression")
	}
	return lastEnd, nil
}

func findLabTSConfigObject(src []byte) (int, int, bool, error) {
	state := newLabTSScanState()
	for index := 0; index < len(src); {
		next, err := skipLabTSTrivia(src, index, len(src))
		if err != nil {
			return 0, 0, false, err
		}
		index = next
		if index >= len(src) {
			break
		}
		step, err := scanLabTSStep(src, index, len(src), &state)
		if err != nil {
			return 0, 0, false, err
		}
		index = step.next
		if step.identifier != "export" {
			continue
		}
		defaultIndex, err := skipLabTSTrivia(src, index, len(src))
		if err != nil {
			return 0, 0, false, err
		}
		if defaultIndex >= len(src) || !labTSIsIdentifierStart(src[defaultIndex]) {
			continue
		}
		end := defaultIndex
		for end < len(src) && labTSIsIdentifierPart(src[end]) {
			end++
		}
		if string(src[defaultIndex:end]) != "default" {
			continue
		}
		state.takeIdentifier("default")
		index = end
		valueIndex, err := skipLabTSTrivia(src, end, len(src))
		if err != nil {
			return 0, 0, false, err
		}
		if valueIndex >= len(src) {
			break
		}
		if src[valueIndex] == '{' {
			closeIndex, err := matchingLabTSDelimiter(src, valueIndex, len(src))
			if err != nil {
				return 0, 0, false, err
			}
			return valueIndex, closeIndex, true, nil
		}
		if !labTSIsIdentifierStart(src[valueIndex]) {
			continue
		}
		nameEnd := valueIndex + 1
		for nameEnd < len(src) && labTSIsIdentifierPart(src[nameEnd]) {
			nameEnd++
		}
		if string(src[valueIndex:nameEnd]) != "defineConfig" {
			index = nameEnd
			continue
		}
		state.takeIdentifier("defineConfig")
		index = nameEnd
		openIndex, closeIndex, found, err := labTSDefineConfigObject(src, nameEnd)
		if err != nil {
			return 0, 0, false, err
		}
		if found {
			return openIndex, closeIndex, true, nil
		}
		index = nameEnd
	}
	state = newLabTSScanState()
	for index := 0; index < len(src); {
		next, err := skipLabTSTrivia(src, index, len(src))
		if err != nil {
			return 0, 0, false, err
		}
		index = next
		if index >= len(src) {
			break
		}
		step, err := scanLabTSStep(src, index, len(src), &state)
		if err != nil {
			return 0, 0, false, err
		}
		index = step.next
		if step.identifier != "defineConfig" {
			continue
		}
		openIndex, closeIndex, found, err := labTSDefineConfigObject(src, index)
		if err != nil {
			return 0, 0, false, err
		}
		if found {
			return openIndex, closeIndex, true, nil
		}
	}
	return 0, 0, false, nil
}

func labTSDefineConfigObject(src []byte, afterName int) (int, int, bool, error) {
	callIndex, err := skipLabTSTrivia(src, afterName, len(src))
	if err != nil {
		return 0, 0, false, err
	}
	if callIndex < len(src) && src[callIndex] == '<' {
		depth := 0
		for callIndex < len(src) {
			if src[callIndex] == '<' {
				depth++
			} else if src[callIndex] == '>' {
				depth--
				if depth == 0 {
					callIndex++
					break
				}
			}
			callIndex++
		}
		if depth != 0 {
			return 0, 0, false, nil
		}
		callIndex, err = skipLabTSTrivia(src, callIndex, len(src))
		if err != nil {
			return 0, 0, false, err
		}
	}
	if callIndex >= len(src) || src[callIndex] != '(' {
		return 0, 0, false, nil
	}
	argIndex, err := skipLabTSTrivia(src, callIndex+1, len(src))
	if err != nil {
		return 0, 0, false, err
	}
	if argIndex >= len(src) || src[argIndex] != '{' {
		return 0, 0, false, nil
	}
	closeIndex, err := matchingLabTSDelimiter(src, argIndex, len(src))
	if err != nil {
		return 0, 0, false, err
	}
	return argIndex, closeIndex, true, nil
}

func findLabTSProperties(src []byte, objectOpen, objectClose int) ([]labTSProperty, error) {
	properties := []labTSProperty{}
	index := objectOpen + 1
	for {
		next, err := skipLabTSTrivia(src, index, objectClose)
		if err != nil {
			return nil, err
		}
		index = next
		if index >= objectClose {
			break
		}
		if src[index] == ',' {
			index++
			continue
		}
		if index+2 < objectClose && src[index] == '.' && src[index+1] == '.' && src[index+2] == '.' {
			return nil, errors.New("spread properties are not supported")
		}
		keyStart := index
		key, keyEnd, err := decodeLabTSTokenKey(src, index, objectClose)
		if err != nil {
			return nil, err
		}
		index = keyEnd
		index, err = skipLabTSTrivia(src, index, objectClose)
		if err != nil {
			return nil, err
		}
		property := labTSProperty{
			key:         key,
			keyStart:    keyStart,
			keyEnd:      keyEnd,
			objectOpen:  -1,
			objectClose: -1,
		}
		if index < objectClose && src[index] == ':' {
			index++
			index, err = skipLabTSTrivia(src, index, objectClose)
			if err != nil {
				return nil, err
			}
			if index >= objectClose {
				return nil, errors.New("missing property value")
			}
			valueStart := index
			valueEnd, err := scanLabTSExpressionEnd(src, index, objectClose)
			if err != nil {
				return nil, err
			}
			property.valueStart = valueStart
			property.valueEnd = valueEnd
			if src[valueStart] == '{' {
				closeIndex, err := matchingLabTSDelimiter(src, valueStart, valueEnd)
				if err != nil {
					return nil, err
				}
				property.objectOpen = valueStart
				property.objectClose = closeIndex
			}
			index = valueEnd
		} else if index == objectClose || src[index] == ',' {
			property.shorthand = true
			property.valueStart = keyStart
			property.valueEnd = keyEnd
			index = keyEnd
		} else {
			return nil, errors.New("invalid property syntax")
		}
		properties = append(properties, property)
		index, err = skipLabTSTrivia(src, index, objectClose)
		if err != nil {
			return nil, err
		}
		if index < objectClose && src[index] != ',' {
			return nil, errors.New("missing property separator")
		}
	}
	return properties, nil
}

func extractLabConfigPlatformBlock(config []byte, platform string) (string, bool, error) {
	outerOpen, outerClose, found, err := findLabTSConfigObject(config)
	if err != nil {
		return "", false, err
	}
	if !found {
		return "", false, nil
	}
	outerProps, err := findLabTSProperties(config, outerOpen, outerClose)
	if err != nil {
		return "", false, err
	}
	appProp := lastLabTSProperty(outerProps, "app")
	if appProp == nil {
		return "", false, nil
	}
	if appProp.shorthand || appProp.objectOpen < 0 {
		return "", false, errors.New("app must be an object literal")
	}
	appProps, err := findLabTSProperties(config, appProp.objectOpen, appProp.objectClose)
	if err != nil {
		return "", false, err
	}
	prop := lastLabTSProperty(appProps, platform)
	if prop == nil {
		return "", false, nil
	}
	if prop.shorthand || prop.objectOpen < 0 {
		return "", false, errors.New("platform must be an object literal")
	}
	platformProps, err := findLabTSProperties(config, prop.objectOpen, prop.objectClose)
	if err != nil {
		return "", false, err
	}
	if lastLabTSProperty(platformProps, "id") == nil {
		return "", false, errors.New("platform declaration has no id")
	}
	blockStart := prop.keyStart
	lineStart := bytes.LastIndexByte(config[:prop.keyStart], '\n') + 1
	if lineStart < prop.keyStart && len(bytes.Trim(config[lineStart:prop.keyStart], " \t")) == 0 {
		blockStart = lineStart
	}
	return string(config[blockStart:prop.valueEnd]), true, nil
}

type labConfigPlatformFields struct {
	AppID    string
	Artifact string
}

func labTSStringLiteral(raw []byte) (string, bool) {
	if len(raw) < 2 {
		return "", false
	}
	quote := raw[0]
	if (quote != '\'' && quote != '"') || raw[len(raw)-1] != quote {
		return "", false
	}
	var builder strings.Builder
	for index := 1; index < len(raw)-1; index++ {
		character := raw[index]
		if character == '\n' || character == '\r' {
			return "", false
		}
		if character != '\\' {
			builder.WriteByte(character)
			continue
		}
		index++
		if index >= len(raw)-1 {
			return "", false
		}
		switch raw[index] {
		case '\\', '\'', '"':
			builder.WriteByte(raw[index])
		default:
			builder.WriteByte('\\')
			builder.WriteByte(raw[index])
		}
	}
	return builder.String(), true
}

func labTSPropertyString(src []byte, prop labTSProperty) (string, bool) {
	if prop.shorthand || prop.valueStart < 0 || prop.valueEnd > len(src) {
		return "", false
	}
	return labTSStringLiteral(bytes.TrimSpace(src[prop.valueStart:prop.valueEnd]))
}

func parseLabConfigPlatform(config []byte, platform string) (labConfigPlatformFields, bool, error) {
	var fields labConfigPlatformFields
	block, found, err := extractLabConfigPlatformBlock(config, platform)
	if err != nil || !found {
		return fields, found, err
	}
	src := []byte(dedentLabBlock(block))
	key, keyEnd, err := decodeLabTSTokenKey(src, 0, len(src))
	if err != nil || key != platform {
		return fields, false, errors.New("invalid platform block")
	}
	index, err := skipLabTSTrivia(src, keyEnd, len(src))
	if err != nil || index >= len(src) || src[index] != ':' {
		return fields, false, errors.New("invalid platform block")
	}
	index, err = skipLabTSTrivia(src, index+1, len(src))
	if err != nil || index >= len(src) || src[index] != '{' {
		return fields, false, errors.New("invalid platform block")
	}
	objectClose, err := matchingLabTSDelimiter(src, index, len(src))
	if err != nil {
		return fields, false, err
	}
	props, err := findLabTSProperties(src, index, objectClose)
	if err != nil {
		return fields, false, err
	}
	hasID, hasArtifact := false, false
	if prop := lastLabTSProperty(props, "id"); prop != nil {
		if prop.shorthand {
			if value, ok := labConfigIDConstant(config); ok {
				fields.AppID = value
				hasID = true
			}
		} else if value, ok := labTSPropertyString(src, *prop); ok {
			fields.AppID = value
			hasID = true
		} else if strings.TrimSpace(string(src[prop.valueStart:prop.valueEnd])) == "id" {
			if value, ok := labConfigIDConstant(config); ok {
				fields.AppID = value
				hasID = true
			}
		}
	}
	if prop := lastLabTSProperty(props, "artifact"); prop != nil {
		if value, ok := labTSPropertyString(src, *prop); ok {
			fields.Artifact = value
			hasArtifact = true
		} else if !prop.shorthand && prop.objectOpen >= 0 {
			artifactProps, err := findLabTSProperties(src, prop.objectOpen, prop.objectClose)
			if err != nil {
				return fields, false, err
			}
			if simulator := lastLabTSProperty(artifactProps, "simulator"); simulator != nil {
				if value, ok := labTSPropertyString(src, *simulator); ok {
					fields.Artifact = value
					hasArtifact = true
				}
			}
		}
	}
	if !hasID || !hasArtifact {
		return fields, false, nil
	}
	return fields, true, nil
}

func dedentLabBlock(raw string) string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.TrimLeft(raw, "\n")
	raw = strings.TrimRight(raw, " \t\n")
	if raw == "" {
		return ""
	}
	lines := strings.Split(raw, "\n")
	base := ""
	firstNonSpace := 0
	for firstNonSpace < len(lines[0]) && (lines[0][firstNonSpace] == ' ' || lines[0][firstNonSpace] == '\t') {
		firstNonSpace++
	}
	base = lines[0][:firstNonSpace]
	lines[0] = lines[0][firstNonSpace:]
	for index := 1; index < len(lines); index++ {
		line := lines[index]
		if base != "" && strings.HasPrefix(line, base) {
			lines[index] = line[len(base):]
		} else if strings.TrimSpace(line) == "" {
			lines[index] = ""
		}
	}
	return strings.Join(lines, "\n")
}

func normalizeLabPlatformBlock(raw, appID string, useShorthand bool) (string, error) {
	block := dedentLabBlock(raw)
	src := []byte(block)
	_, keyEnd, err := decodeLabTSTokenKey(src, 0, len(src))
	if err != nil {
		return "", errors.New("LAB_CONFIG_INVALID")
	}
	index, err := skipLabTSTrivia(src, keyEnd, len(src))
	if err != nil || index >= len(src) || src[index] != ':' {
		return "", errors.New("LAB_CONFIG_INVALID")
	}
	index, err = skipLabTSTrivia(src, index+1, len(src))
	if err != nil || index >= len(src) || src[index] != '{' {
		return "", errors.New("LAB_CONFIG_INVALID")
	}
	objectOpen := index
	objectClose, err := matchingLabTSDelimiter(src, objectOpen, len(src))
	if err != nil {
		return "", errors.New("LAB_CONFIG_INVALID")
	}
	props, err := findLabTSProperties(src, objectOpen, objectClose)
	if err != nil {
		return "", errors.New("LAB_CONFIG_INVALID")
	}
	idProp := lastLabTSProperty(props, "id")
	if idProp == nil {
		return "", errors.New("LAB_CONFIG_INVALID")
	}
	value := ""
	if !idProp.shorthand {
		value = strings.TrimSpace(block[idProp.valueStart:idProp.valueEnd])
	}
	start, end := -1, -1
	replacement := ""
	switch {
	case idProp.shorthand && useShorthand:
		return block, nil
	case idProp.shorthand:
		start, end = idProp.keyStart, idProp.keyEnd
		replacement = "id: '" + jsSingleQuoted(appID) + "'"
	case useShorthand && value == "id":
		return block, nil
	case value == "'"+jsSingleQuoted(appID)+"'" || value == `"`+jsSingleQuoted(appID)+`"`:
		return block, nil
	default:
		start, end = idProp.keyStart, idProp.valueEnd
		replacement = "id: '" + jsSingleQuoted(appID) + "'"
	}
	return block[:start] + replacement + block[end:], nil
}

func appendLabTSObjectProperties(src []byte, objectOpen, objectClose int, properties []labTSProperty, blocks []string) ([]byte, error) {
	if len(blocks) == 0 {
		return src, nil
	}
	text := string(src)
	lineStart := strings.LastIndexByte(text[:objectClose], '\n') + 1
	closingLine := text[lineStart:objectClose]
	closingIndent := ""
	if strings.Trim(closingLine, " \t") == "" {
		closingIndent = closingLine
	} else {
		indentEnd := lineStart
		for indentEnd < len(text) && (text[indentEnd] == ' ' || text[indentEnd] == '\t') {
			indentEnd++
		}
		closingIndent = text[lineStart:indentEnd]
	}
	propertyIndent := closingIndent + "  "
	if len(properties) > 0 {
		first := properties[0]
		firstLineStart := strings.LastIndexByte(text[:first.keyStart], '\n') + 1
		candidate := text[firstLineStart:first.keyStart]
		if strings.Trim(candidate, " \t") == "" {
			propertyIndent = candidate
		}
	}
	if len(properties) > 0 {
		last := properties[len(properties)-1]
		after, err := skipLabTSTrivia(src, last.valueEnd, objectClose)
		if err != nil {
			return nil, err
		}
		if after < objectClose && src[after] != ',' {
			return nil, errors.New("LAB_CONFIG_INVALID")
		}
		if after >= objectClose {
			text = text[:last.valueEnd] + "," + text[last.valueEnd:]
			objectClose++
		}
	}
	var rendered []string
	for _, block := range blocks {
		block = dedentLabBlock(block)
		lines := strings.Split(block, "\n")
		for index, line := range lines {
			renderedLine := propertyIndent + line
			if index == len(lines)-1 {
				renderedLine += ","
			}
			rendered = append(rendered, renderedLine)
		}
	}
	lastNewline := strings.LastIndexByte(text[:objectClose], '\n')
	if lastNewline >= 0 && strings.Trim(text[lastNewline+1:objectClose], " \t") == "" {
		insertPos := lastNewline + 1
		insertion := strings.Join(rendered, "\n") + "\n"
		return []byte(text[:insertPos] + insertion + text[insertPos:]), nil
	}
	insertion := "\n" + strings.Join(rendered, "\n") + "\n" + closingIndent
	return []byte(text[:objectClose] + insertion + text[objectClose:]), nil
}

func labConfigIDConstant(src []byte) (string, bool) {
	braceDepth, bracketDepth, parenDepth := 0, 0, 0
	state := newLabTSScanState()
	for index := 0; index < len(src); {
		next, err := skipLabTSTrivia(src, index, len(src))
		if err != nil {
			return "", false
		}
		index = next
		if index >= len(src) {
			break
		}
		step, err := scanLabTSStep(src, index, len(src), &state)
		if err != nil {
			return "", false
		}
		index = step.next
		switch step.delimiter {
		case '{':
			braceDepth++
		case '}':
			if braceDepth > 0 {
				braceDepth--
			}
		case '[':
			bracketDepth++
		case ']':
			if bracketDepth > 0 {
				bracketDepth--
			}
		case '(':
			parenDepth++
		case ')':
			if parenDepth > 0 {
				parenDepth--
			}
		}
		if step.identifier == "" || braceDepth != 0 || bracketDepth != 0 || parenDepth != 0 {
			continue
		}
		keyword := step.identifier
		if keyword != "const" && keyword != "let" && keyword != "var" {
			continue
		}
		nameIndex, err := skipLabTSTrivia(src, index, len(src))
		if err != nil || nameIndex >= len(src) || !labTSIsIdentifierStart(src[nameIndex]) {
			continue
		}
		nameEnd := nameIndex
		for nameEnd < len(src) && labTSIsIdentifierPart(src[nameEnd]) {
			nameEnd++
		}
		if string(src[nameIndex:nameEnd]) != "id" {
			index = nameEnd
			continue
		}
		assignIndex, err := skipLabTSTrivia(src, nameEnd, len(src))
		if err != nil || assignIndex >= len(src) || src[assignIndex] != '=' {
			index = nameEnd
			continue
		}
		valueIndex, err := skipLabTSTrivia(src, assignIndex+1, len(src))
		if err != nil || valueIndex >= len(src) || (src[valueIndex] != '\'' && src[valueIndex] != '"') {
			index = nameEnd
			continue
		}
		valueEnd, err := scanLabTSString(src, valueIndex, len(src))
		if err != nil {
			return "", false
		}
		if value, ok := labTSStringLiteral(src[valueIndex:valueEnd]); ok {
			return value, true
		}
		index = valueEnd
	}
	return "", false
}

func labConfigDeclaresID(src []byte, appID string) bool {
	value, ok := labConfigIDConstant(src)
	return ok && value == appID
}

func decodeLabJSONObject(raw []byte, target *map[string]any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if *target == nil {
		return errors.New("INVALID_JSON_OBJECT")
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return errors.New("INVALID_JSON_TRAILING_DATA")
	}
	return nil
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
