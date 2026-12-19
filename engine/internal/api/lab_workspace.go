package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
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

func (s *Server) discoverLabBundledPlatforms(ctx context.Context, root string, apps map[string]string) map[string]labInstalledPlatform {
	discovered := map[string]labInstalledPlatform{}
	if config, present, err := readLabRegularFile(root, labExampleConfig, maxLabConfigBytes); err == nil && present && len(bytes.TrimSpace(config)) > 0 {
		if analysis, analyzeErr := s.analyzeLabConfig(ctx, config); analyzeErr == nil {
			for _, platform := range labPlatformOrder {
				fields := analysis.Platforms[platform]
				if fields.Error != "" || !fields.Found || fields.AppID == nil || fields.Artifact == nil {
					continue
				}
				entry := labInstalledPlatform{AppID: *fields.AppID, Artifact: *fields.Artifact}
				if providersValidLabAppID(entry.AppID) && validLabArtifactPath(platform, entry.Artifact) &&
					labArtifactHasContent(root, platform, entry.Artifact) {
					discovered[platform] = entry
				}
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

// TypeScript config analysis and rewriting run in the Worker, which owns the
// TypeScript compiler AST. The Engine only validates and applies the results;
// it does not implement a TS parser of its own.
func (s *Server) labTSWorker() (string, string, error) {
	if s.Orchestrator == nil || s.Orchestrator.Workers == nil ||
		s.Orchestrator.Workers.Node == "" || s.Orchestrator.Workers.Bootstrap == "" {
		return "", "", errors.New("WORKER_UNAVAILABLE")
	}
	outline := filepath.Join(filepath.Dir(s.Orchestrator.Workers.Bootstrap), "outline.js")
	if _, err := os.Stat(outline); err != nil {
		return "", "", errors.New("WORKER_UNAVAILABLE")
	}
	return s.Orchestrator.Workers.Node, outline, nil
}

type labWorkerEnvelope struct {
	Result json.RawMessage `json:"result"`
	Error  string          `json:"error"`
}

func (s *Server) runLabConfigWorker(ctx context.Context, input any, result any) error {
	node, outline, err := s.labTSWorker()
	if err != nil {
		return err
	}
	body, err := json.Marshal(input)
	if err != nil {
		return err
	}
	command := exec.CommandContext(ctx, node, outline, "lab-config")
	command.Dir = filepath.Dir(outline)
	command.Env = os.Environ()
	command.Stdin = bytes.NewReader(body)
	output, err := command.Output()
	if err != nil {
		return fmt.Errorf("LAB_CONFIG_WORKER_FAILED: %w", err)
	}
	var envelope labWorkerEnvelope
	if err := json.Unmarshal(output, &envelope); err != nil {
		return fmt.Errorf("LAB_CONFIG_WORKER_FAILED: %w", err)
	}
	if envelope.Error != "" {
		return errors.New(envelope.Error)
	}
	if err := json.Unmarshal(envelope.Result, result); err != nil {
		return fmt.Errorf("LAB_CONFIG_WORKER_FAILED: %w", err)
	}
	return nil
}

type labConfigWorkerPlatform struct {
	Found    bool    `json:"found"`
	Block    string  `json:"block"`
	AppID    *string `json:"appId"`
	Artifact *string `json:"artifact"`
	Error    string  `json:"error"`
}

type labConfigWorkerAnalysis struct {
	IDConstant *string                            `json:"idConstant"`
	Platforms  map[string]labConfigWorkerPlatform `json:"platforms"`
}

func (s *Server) analyzeLabConfig(ctx context.Context, config []byte) (labConfigWorkerAnalysis, error) {
	var analysis labConfigWorkerAnalysis
	input := map[string]any{"mode": "analyze", "config": string(config)}
	if err := s.runLabConfigWorker(ctx, input, &analysis); err != nil {
		return analysis, err
	}
	return analysis, nil
}

type labMergeWorkerEntry struct {
	AppID    string `json:"appId"`
	Artifact string `json:"artifact"`
}

type labMergeWorkerPrepared struct {
	Platform string `json:"platform"`
	AppID    string `json:"appId"`
	Artifact string `json:"artifact"`
	Block    string `json:"block,omitempty"`
}

type labMergeWorkerResult struct {
	Config  string `json:"config"`
	Changed bool   `json:"changed"`
}

func labConfigWorkerError(err error) error {
	if err == nil {
		return nil
	}
	if err.Error() == "WORKER_UNAVAILABLE" || strings.HasPrefix(err.Error(), "LAB_CONFIG_") {
		return err
	}
	return fmt.Errorf("LAB_CONFIG_INVALID: %w", err)
}

func (s *Server) mergeLabConfig(ctx context.Context, existing []byte, entries map[string]labInstalledPlatform, prepared []labPreparedPlatform) ([]byte, bool, error) {
	if len(prepared) == 0 {
		return existing, false, nil
	}
	if len(bytes.TrimSpace(existing)) == 0 {
		if len(canonicalLabPlatforms(entries)) == 0 {
			return nil, false, errors.New("LAB_INSTALL_EMPTY")
		}
		for _, platform := range canonicalLabPlatforms(entries) {
			entry := entries[platform]
			if !providersValidLabAppID(entry.AppID) || !validLabArtifactPath(platform, entry.Artifact) {
				return nil, false, errors.New("LAB_INSTALL_METADATA_INVALID")
			}
		}
	}
	workerEntries := map[string]labMergeWorkerEntry{}
	for platform, entry := range entries {
		workerEntries[platform] = labMergeWorkerEntry{AppID: entry.AppID, Artifact: entry.Artifact}
	}
	workerPrepared := make([]labMergeWorkerPrepared, 0, len(prepared))
	for _, item := range prepared {
		workerPrepared = append(workerPrepared, labMergeWorkerPrepared{
			Platform: item.platform,
			AppID:    item.entry.AppID,
			Artifact: item.entry.Artifact,
			Block:    item.configBlock,
		})
	}
	input := map[string]any{
		"mode":     "merge",
		"config":   string(existing),
		"entries":  workerEntries,
		"prepared": workerPrepared,
	}
	var result labMergeWorkerResult
	if err := s.runLabConfigWorker(ctx, input, &result); err != nil {
		return nil, false, labConfigWorkerError(err)
	}
	return []byte(result.Config), result.Changed, nil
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
