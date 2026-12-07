package extensions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	AgentPackageInstalled   = "installed"
	AgentCLIDetected        = "detected"
	AgentCLIPendingInstall  = "pending-install"
	AgentBundledCLIReady    = "ready"
	AgentBundledCLIMissing  = "missing"
	AgentAccountVerified    = "verified"
	AgentAccountPending     = "pending-config"
	AgentAccountNotRequired = "not-required"
)

type AgentPackageBundledCLI struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	State string `json:"state"`
}

type AgentPackageExternalCLI struct {
	Name         string   `json:"name"`
	State        string   `json:"state"`
	Path         string   `json:"path,omitempty"`
	Version      string   `json:"version,omitempty"`
	VersionError string   `json:"versionError,omitempty"`
	Sources      []string `json:"sources"`
}

type AgentPackageAccountStatus struct {
	State    string   `json:"state"`
	Evidence []string `json:"evidence"`
	Reason   string   `json:"reason"`
}

type AgentPackageDependencyReport struct {
	PackageState string                    `json:"packageState"`
	BundledCLIs  []AgentPackageBundledCLI  `json:"bundledClis"`
	ExternalCLIs []AgentPackageExternalCLI `json:"externalClis"`
	Account      AgentPackageAccountStatus `json:"account"`
}

type AgentPackageDependencyOptions struct {
	CLIPaths    map[string]string `json:"cliPaths,omitempty"`
	Environment map[string]string `json:"-"`
	HomeDir     string            `json:"homeDir,omitempty"`
}

var externalCLIName = regexp.MustCompile(`\b[A-Za-z][A-Za-z0-9._-]*-cli\b|\bminions\b`)
var configVariable = regexp.MustCompile(`\b[A-Z][A-Z0-9_]{2,}\b`)
var homePathMention = regexp.MustCompile("`(~/[^`\\s]+)`")

func CheckAgentPackageDependencies(ctx context.Context, directory string, options AgentPackageDependencyOptions) (AgentPackageDependencyReport, error) {
	root, err := filepath.Abs(directory)
	if err != nil {
		return AgentPackageDependencyReport{}, err
	}
	layout, err := ParseAgentPackage(root)
	if err != nil {
		return AgentPackageDependencyReport{}, err
	}
	bundled, err := agentBundledCLIs(layout)
	if err != nil {
		return AgentPackageDependencyReport{}, err
	}
	names, sources, err := agentExternalCLICandidates(root)
	if err != nil {
		return AgentPackageDependencyReport{}, err
	}
	external := []AgentPackageExternalCLI{}
	for _, name := range names {
		state := AgentPackageExternalCLI{
			Name:    name,
			State:   AgentCLIPendingInstall,
			Sources: sources[name],
		}
		path := options.CLIPaths[name]
		if path != "" {
			path, err = filepath.Abs(path)
			if err != nil {
				return AgentPackageDependencyReport{}, err
			}
		} else {
			path, err = exec.LookPath(name)
			if err != nil {
				external = append(external, state)
				continue
			}
		}
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() || info.Mode()&0111 == 0 {
			external = append(external, state)
			continue
		}
		state.State = AgentCLIDetected
		state.Path = path
		version, versionErr := agentExternalCLIVersion(ctx, name, path)
		state.Version = version
		if versionErr != nil {
			state.VersionError = versionErr.Error()
		}
		external = append(external, state)
	}
	account, err := agentAccountStatus(root, options, len(external) != 0)
	if err != nil {
		return AgentPackageDependencyReport{}, err
	}
	return AgentPackageDependencyReport{
		PackageState: AgentPackageInstalled,
		BundledCLIs:  bundled,
		ExternalCLIs: external,
		Account:      account,
	}, nil
}

func agentBundledCLIs(layout AgentPackageLayout) ([]AgentPackageBundledCLI, error) {
	bins, err := agentPackageBins(layout.Root)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	namesByPath := map[string]string{}
	for name, path := range bins {
		namesByPath[filepath.Clean(path)] = name
	}
	entries := map[string]AgentPackageBundledCLI{}
	for _, component := range layout.Components {
		if component.Kind != AgentComponentCLI {
			continue
		}
		path := filepath.Join(layout.Root, filepath.FromSlash(component.Path))
		name := component.Name
		if declared := namesByPath[filepath.Clean(path)]; declared != "" {
			name = declared
		}
		info, statErr := os.Stat(path)
		state := AgentBundledCLIMissing
		if statErr == nil && info.Mode().IsRegular() {
			state = AgentBundledCLIReady
		}
		entries[name+"\x00"+component.Path] = AgentPackageBundledCLI{
			Name:  name,
			Path:  component.Path,
			State: state,
		}
	}
	result := []AgentPackageBundledCLI{}
	for _, entry := range entries {
		result = append(result, entry)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Name != result[j].Name {
			return result[i].Name < result[j].Name
		}
		return result[i].Path < result[j].Path
	})
	return result, nil
}

func agentExternalCLICandidates(root string) ([]string, map[string][]string, error) {
	nameSources := map[string]map[string]bool{}
	manifestNames, err := agentManifestExternalCLIs(root)
	if err != nil {
		return nil, nil, err
	}
	for name, source := range manifestNames {
		if nameSources[name] == nil {
			nameSources[name] = map[string]bool{}
		}
		nameSources[name][source] = true
	}
	documents, err := agentDependencyDocuments(root)
	if err != nil {
		return nil, nil, err
	}
	for _, path := range documents {
		body, readErr := os.ReadFile(path)
		if readErr != nil {
			return nil, nil, readErr
		}
		for _, name := range externalCLIName.FindAllString(string(body), -1) {
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			if nameSources[name] == nil {
				nameSources[name] = map[string]bool{}
			}
			nameSources[name][agentPackageRelative(root, path)] = true
		}
	}
	bins, err := agentPackageBins(root)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, nil, err
	}
	for name := range bins {
		delete(nameSources, name)
	}
	names := []string{}
	sources := map[string][]string{}
	for name, files := range nameSources {
		names = append(names, name)
		for path := range files {
			sources[name] = append(sources[name], path)
		}
		sort.Strings(sources[name])
	}
	sort.Strings(names)
	return names, sources, nil
}

func agentManifestExternalCLIs(root string) (map[string]string, error) {
	result := map[string]string{}
	manifests := []string{
		filepath.Join(root, ".claude-plugin", "plugin.json"),
		filepath.Join(root, ".codex-plugin", "plugin.json"),
	}
	for _, path := range manifests {
		body, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		var object struct {
			ExternalCLI json.RawMessage `json:"externalCli"`
		}
		if err = json.Unmarshal(body, &object); err != nil {
			return nil, err
		}
		if len(object.ExternalCLI) == 0 || string(object.ExternalCLI) == "null" {
			continue
		}
		var names []string
		var single string
		if err := json.Unmarshal(object.ExternalCLI, &single); err == nil {
			names = []string{single}
		} else if err := json.Unmarshal(object.ExternalCLI, &names); err != nil {
			return nil, errors.New("AGENT_PACKAGE_EXTERNAL_CLI_INVALID")
		}
		for _, name := range names {
			name = strings.TrimSpace(name)
			if name == "" || strings.ContainsAny(name, "/\\\x00\r\n") {
				return nil, errors.New("AGENT_PACKAGE_EXTERNAL_CLI_INVALID")
			}
			result[name] = agentPackageRelative(root, path)
		}
	}
	return result, nil
}

func agentDependencyDocuments(root string) ([]string, error) {
	files := []string{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			if entry.Name() == ".git" || entry.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Mode().IsRegular() && strings.EqualFold(filepath.Ext(path), ".md") && info.Size() <= 2<<20 {
			files = append(files, path)
		}
		return nil
	})
	sort.Strings(files)
	return files, err
}

func agentExternalCLIVersion(ctx context.Context, name, path string) (string, error) {
	runContext, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	args := []string{"--version"}
	switch name {
	case "business-cli", "fawkes-cli", "minions":
		args = []string{"version"}
	}
	command := exec.CommandContext(runContext, path, args...)
	output, err := command.CombinedOutput()
	text := strings.TrimSpace(string(output))
	if index := strings.IndexByte(text, '\n'); index >= 0 {
		text = strings.TrimSpace(text[:index])
	}
	if len(text) > 256 {
		text = text[:256]
	}
	if err != nil {
		if text == "" {
			return "", fmt.Errorf("version command failed: %w", err)
		}
		return text, fmt.Errorf("version command failed: %w", err)
	}
	return text, nil
}

func agentAccountStatus(root string, options AgentPackageDependencyOptions, hasExternal bool) (AgentPackageAccountStatus, error) {
	documents, err := agentDependencyDocuments(root)
	if err != nil {
		return AgentPackageAccountStatus{}, err
	}
	envNames := map[string]bool{}
	fileMentions := map[string]bool{}
	for _, document := range documents {
		body, readErr := os.ReadFile(document)
		if readErr != nil {
			return AgentPackageAccountStatus{}, readErr
		}
		text := string(body)
		for _, name := range configVariable.FindAllString(text, -1) {
			if agentConfigVariable(name) {
				envNames[name] = true
			}
		}
		for _, match := range homePathMention.FindAllStringSubmatch(text, -1) {
			path := strings.TrimSpace(match[1])
			if agentCredentialFile(path) {
				fileMentions[path] = true
			}
		}
	}
	evidence := []string{}
	declared := []string{}
	for name := range envNames {
		declared = append(declared, "env:"+name)
		if agentEnvironmentValue(options.Environment, name) != "" {
			evidence = append(evidence, "env:"+name)
		}
	}
	home := options.HomeDir
	if home == "" {
		home, err = os.UserHomeDir()
		if err != nil {
			return AgentPackageAccountStatus{}, err
		}
	}
	for path := range fileMentions {
		declared = append(declared, "file:"+path)
		expanded := filepath.Join(home, filepath.FromSlash(strings.TrimPrefix(path, "~/")))
		info, statErr := os.Stat(expanded)
		if statErr == nil && info.Mode().IsRegular() {
			evidence = append(evidence, "file:"+path)
		}
	}
	sort.Strings(declared)
	sort.Strings(evidence)
	if len(evidence) != 0 {
		return AgentPackageAccountStatus{
			State:    AgentAccountVerified,
			Evidence: evidence,
			Reason:   "at least one declared credential or configuration location exists",
		}, nil
	}
	if len(declared) != 0 {
		return AgentPackageAccountStatus{
			State:    AgentAccountPending,
			Evidence: []string{},
			Reason:   "declared credential or configuration locations were not found: " + strings.Join(declared, ", "),
		}, nil
	}
	if hasExternal {
		return AgentPackageAccountStatus{
			State:    AgentAccountPending,
			Evidence: []string{},
			Reason:   "the package mentions an external CLI but documents no credential or configuration location",
		}, nil
	}
	return AgentPackageAccountStatus{
		State:    AgentAccountNotRequired,
		Evidence: []string{},
		Reason:   "the package documents no external CLI credential requirement",
	}, nil
}

func agentConfigVariable(name string) bool {
	switch name {
	case "PATH", "HOME", "USER", "SHELL", "TMPDIR", "XDG_CONFIG_HOME",
		"CLAUDE_PLUGIN_ROOT", "CLAUDE_ENV_FILE", "CLAUDE_CONFIG_DIR",
		"CODEX_THREAD_ID", "CODEX_HOME", "PWD", "LANG":
		return false
	}
	for _, marker := range []string{"TOKEN", "COOKIE", "PASSWORD", "SECRET", "API_KEY", "SERVER_URL", "BASE_URL", "ENDPOINT", "CONFIG"} {
		if strings.Contains(name, marker) {
			return true
		}
	}
	return strings.HasSuffix(name, "_ENV")
}

func agentCredentialFile(path string) bool {
	lower := strings.ToLower(filepath.ToSlash(path))
	if !(strings.HasSuffix(lower, ".json") || strings.HasSuffix(lower, ".toml") || strings.HasSuffix(lower, ".yaml") || strings.HasSuffix(lower, ".yml")) {
		return false
	}
	for _, marker := range []string{"config", "credential", "auth", "secret", "client.json"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func agentEnvironmentValue(values map[string]string, name string) string {
	if values != nil {
		return values[name]
	}
	return os.Getenv(name)
}
