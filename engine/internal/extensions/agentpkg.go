package extensions

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

const (
	AgentComponentSkill   = "skill"
	AgentComponentCommand = "command"
	AgentComponentAgent   = "agent"
	AgentComponentHook    = "hook"
	AgentComponentMCP     = "mcp"
	AgentComponentCLI     = "cli"

	AgentHostClaudeCode = "claude-code"
	AgentHostCodex      = "codex"

	AgentComponentAvailable   = "available"
	AgentComponentUnavailable = "unavailable"
	AgentComponentUnsupported = "unsupported"
	AgentHostInferred         = "inferred"
	AgentHostReady            = "ready"
	AgentHostPartial          = "partial"
	AgentHostUnadapted        = "unadapted"
	AgentHostUnavailable      = "unavailable"
)

type AgentPackageSourceRef struct {
	SourceID string `json:"sourceId"`
	EntryID  string `json:"entryId"`
	Revision string `json:"revision"`
}

type AgentPackageManifest struct {
	Host        string `json:"host"`
	Path        string `json:"path"`
	Name        string `json:"name"`
	Version     string `json:"version,omitempty"`
	Description string `json:"description,omitempty"`
}

type AgentPackageHostState struct {
	Host   string `json:"host"`
	Status string `json:"status"`
	Scope  string `json:"scope,omitempty"`
	Root   string `json:"root,omitempty"`
	Reason string `json:"reason,omitempty"`
}

type AgentPackageComponentHost struct {
	Host      string `json:"host"`
	Available bool   `json:"available"`
	Status    string `json:"status"`
	Reason    string `json:"reason,omitempty"`
}

type AgentPackageComponent struct {
	Kind  string                      `json:"kind"`
	Name  string                      `json:"name"`
	Path  string                      `json:"path"`
	Hosts []AgentPackageComponentHost `json:"hosts"`
}

type AgentPackageLayout struct {
	Root        string                  `json:"root"`
	Name        string                  `json:"name"`
	Version     string                  `json:"version,omitempty"`
	Description string                  `json:"description,omitempty"`
	Manifests   []AgentPackageManifest  `json:"manifests"`
	Hosts       []AgentPackageHostState `json:"hosts"`
	Components  []AgentPackageComponent `json:"components"`
}

type AgentPackageFile struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	Digest string `json:"digest"`
}

type AgentPackageInstallOptions struct {
	SourceID        string `json:"sourceId"`
	EntryID         string `json:"entryId"`
	Revision        string `json:"revision"`
	Workspace       string `json:"workspace,omitempty"`
	ClaudeConfigDir string `json:"claudeConfigDir,omitempty"`
	CodexHome       string `json:"codexHome,omitempty"`
}

type AgentPackageInstallation struct {
	AgentPackageSourceRef
	Name          string                  `json:"name"`
	Version       string                  `json:"version,omitempty"`
	Description   string                  `json:"description,omitempty"`
	ContentDigest string                  `json:"contentDigest"`
	Enabled       bool                    `json:"enabled"`
	Workspace     string                  `json:"workspace,omitempty"`
	ClaudeRoot    string                  `json:"claudeRoot,omitempty"`
	CodexRoot     string                  `json:"codexRoot,omitempty"`
	Directory     string                  `json:"directory"`
	Files         []AgentPackageFile      `json:"files"`
	Manifests     []AgentPackageManifest  `json:"manifests"`
	Hosts         []AgentPackageHostState `json:"hosts"`
	Components    []AgentPackageComponent `json:"components"`
}

type AgentPackageManager struct {
	Root string
}

type agentPluginManifest struct {
	Name        string          `json:"name"`
	Version     string          `json:"version"`
	Description string          `json:"description"`
	Skills      json.RawMessage `json:"skills"`
	Commands    json.RawMessage `json:"commands"`
	Agents      json.RawMessage `json:"agents"`
	Hooks       json.RawMessage `json:"hooks"`
	MCPServers  json.RawMessage `json:"mcpServers"`
	ExternalCLI json.RawMessage `json:"externalCli"`
}

type agentManifestVariant struct {
	info   AgentPackageManifest
	plugin agentPluginManifest
}

type agentPackageFileRecord struct {
	Name          string                               `json:"name,omitempty"`
	Version       string                               `json:"version,omitempty"`
	Description   string                               `json:"description,omitempty"`
	Revision      string                               `json:"revision,omitempty"`
	ContentDigest string                               `json:"contentDigest,omitempty"`
	Enabled       bool                                 `json:"enabled,omitempty"`
	Workspace     string                               `json:"workspace,omitempty"`
	ClaudeRoot    string                               `json:"claudeRoot,omitempty"`
	CodexRoot     string                               `json:"codexRoot,omitempty"`
	Files         []AgentPackageFile                   `json:"files,omitempty"`
	Versions      map[string]agentPackageVersionRecord `json:"versions,omitempty"`
}

type agentPackageVersionRecord struct {
	Name          string             `json:"name"`
	Version       string             `json:"version,omitempty"`
	Description   string             `json:"description,omitempty"`
	Revision      string             `json:"revision"`
	ContentDigest string             `json:"contentDigest"`
	Enabled       bool               `json:"enabled"`
	InstalledAt   string             `json:"installedAt"`
	Workspaces    map[string]string  `json:"workspaces"`
	CodexRoot     string             `json:"codexRoot,omitempty"`
	Files         []AgentPackageFile `json:"files"`
}

func (manager AgentPackageManager) directory() string {
	return filepath.Join(manager.Root, "agent-packages")
}

func (manager AgentPackageManager) packageDirectory(source AgentPackageSourceRef) string {
	return filepath.Join(manager.directory(), "packages", source.SourceID, source.EntryID, source.Revision)
}

func (manager AgentPackageManager) lock() (*os.File, error) {
	if err := os.MkdirAll(manager.directory(), 0700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(filepath.Join(manager.directory(), ".lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

func (manager AgentPackageManager) registry() (map[string]agentPackageFileRecord, error) {
	records := map[string]agentPackageFileRecord{}
	body, err := os.ReadFile(filepath.Join(manager.directory(), "installed.json"))
	if errors.Is(err, os.ErrNotExist) {
		return records, nil
	}
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(body, &records); err != nil {
		return nil, fmt.Errorf("AGENT_PACKAGE_REGISTRY_INVALID: %w", err)
	}
	for key, record := range records {
		if record.Versions == nil {
			record.Versions = map[string]agentPackageVersionRecord{}
		}
		if record.Revision != "" {
			workspaces := map[string]string{}
			if record.ClaudeRoot != "" {
				workspaces[record.Workspace] = record.ClaudeRoot
			}
			record.Versions[record.Revision] = agentPackageVersionRecord{
				Name:          record.Name,
				Version:       record.Version,
				Description:   record.Description,
				Revision:      record.Revision,
				ContentDigest: record.ContentDigest,
				Enabled:       record.Enabled,
				CodexRoot:     record.CodexRoot,
				Workspaces:    workspaces,
				Files:         append([]AgentPackageFile(nil), record.Files...),
			}
			record.Name = ""
			record.Version = ""
			record.Description = ""
			record.Revision = ""
			record.ContentDigest = ""
			record.Enabled = false
			record.Workspace = ""
			record.ClaudeRoot = ""
			record.CodexRoot = ""
			record.Files = nil
		}
		records[key] = record
	}
	return records, nil
}

func (manager AgentPackageManager) saveRegistry(records map[string]agentPackageFileRecord) error {
	body, err := json.MarshalIndent(records, "", "  ")
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(manager.directory(), ".registry-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(body); err == nil {
		err = file.Sync()
	}
	err = errors.Join(err, file.Close())
	if err != nil {
		return err
	}
	return os.Rename(file.Name(), filepath.Join(manager.directory(), "installed.json"))
}

func ParseAgentPackage(directory string) (AgentPackageLayout, error) {
	root, err := filepath.Abs(directory)
	if err != nil {
		return AgentPackageLayout{}, err
	}
	info, err := os.Stat(root)
	if err != nil {
		return AgentPackageLayout{}, fmt.Errorf("AGENT_PACKAGE_UNREADABLE: %w", err)
	}
	if !info.IsDir() {
		return AgentPackageLayout{}, errors.New("AGENT_PACKAGE_DIRECTORY_REQUIRED")
	}
	variants, err := readAgentManifests(root)
	if err != nil {
		return AgentPackageLayout{}, err
	}
	layout := AgentPackageLayout{
		Root:      root,
		Manifests: make([]AgentPackageManifest, 0, len(variants)),
	}
	if len(variants) == 0 {
		layout.Name = filepath.Base(root)
	}
	for _, variant := range variants {
		if layout.Name == "" {
			layout.Name = variant.info.Name
			layout.Description = variant.info.Description
		}
		if layout.Name != variant.info.Name {
			return AgentPackageLayout{}, errors.New("AGENT_PACKAGE_MANIFEST_MISMATCH")
		}
		if layout.Version == "" {
			layout.Version = variant.info.Version
		} else if variant.info.Version != "" && layout.Version != variant.info.Version {
			return AgentPackageLayout{}, errors.New("AGENT_PACKAGE_MANIFEST_MISMATCH")
		}
		if layout.Description == "" {
			layout.Description = variant.info.Description
		}
		layout.Manifests = append(layout.Manifests, variant.info)
	}
	components, err := collectAgentComponents(root, variants)
	if err != nil {
		return AgentPackageLayout{}, err
	}
	if len(components) == 0 {
		return AgentPackageLayout{}, errors.New("AGENT_PACKAGE_COMPONENTS_NOT_FOUND")
	}
	layout.Components = components
	layout.Hosts = agentDeclaredHosts(layout.Manifests)
	return layout, nil
}

func readAgentManifests(root string) ([]agentManifestVariant, error) {
	locations := []struct {
		host string
		path string
	}{
		{host: AgentHostClaudeCode, path: ".claude-plugin/plugin.json"},
		{host: AgentHostCodex, path: ".codex-plugin/plugin.json"},
	}
	variants := []agentManifestVariant{}
	for _, location := range locations {
		path := filepath.Join(root, filepath.FromSlash(location.path))
		body, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("AGENT_PACKAGE_MANIFEST_UNREADABLE: %s: %w", location.path, err)
		}
		var plugin agentPluginManifest
		if err = json.Unmarshal(body, &plugin); err != nil {
			return nil, fmt.Errorf("AGENT_PACKAGE_MANIFEST_INVALID: %s: %w", location.path, err)
		}
		if plugin.Name == "" || plugin.Name != strings.TrimSpace(plugin.Name) || strings.ContainsAny(plugin.Name, "/\\\x00\r\n") {
			return nil, fmt.Errorf("AGENT_PACKAGE_MANIFEST_INVALID: %s: name", location.path)
		}
		variants = append(variants, agentManifestVariant{
			info: AgentPackageManifest{
				Host:        location.host,
				Path:        location.path,
				Name:        plugin.Name,
				Version:     plugin.Version,
				Description: plugin.Description,
			},
			plugin: plugin,
		})
	}
	return variants, nil
}

func agentDeclaredHosts(manifests []AgentPackageManifest) []AgentPackageHostState {
	codexState := AgentPackageHostState{
		Host:   AgentHostCodex,
		Status: AgentHostInferred,
		Reason: "skills use the conventional skills/ directory; Codex projects them into its user skills root",
	}
	if len(manifests) == 0 {
		return []AgentPackageHostState{
			{
				Host:   AgentHostClaudeCode,
				Status: AgentHostInferred,
				Reason: "package has no host manifest; Claude Code directory conventions were detected",
			},
			codexState,
		}
	}
	hosts := []AgentPackageHostState{}
	hasCodex := false
	for _, manifest := range manifests {
		state := AgentPackageHostState{Host: manifest.Host}
		switch manifest.Host {
		case AgentHostClaudeCode:
			state.Status = "declared"
			state.Reason = "skills, commands, and agents can be projected into Claude Code discovery paths"
		case AgentHostCodex:
			hasCodex = true
			state.Status = "declared"
			state.Reason = "skills can be projected into the Codex user skills root"
		}
		hosts = append(hosts, state)
	}
	if !hasCodex {
		hosts = append(hosts, codexState)
	}
	sort.Slice(hosts, func(i, j int) bool { return hosts[i].Host < hosts[j].Host })
	return hosts
}

func collectAgentComponents(root string, variants []agentManifestVariant) ([]AgentPackageComponent, error) {
	candidates := map[[2]string]map[string]bool{}
	explicitHosts := map[string]agentManifestVariant{}
	for _, variant := range variants {
		explicitHosts[variant.info.Host] = variant
	}
	manifestHosts := []string{}
	for host := range explicitHosts {
		manifestHosts = append(manifestHosts, host)
	}
	sort.Strings(manifestHosts)
	if len(manifestHosts) == 0 {
		manifestHosts = []string{AgentHostClaudeCode}
		explicitHosts[AgentHostClaudeCode] = agentManifestVariant{}
	}
	inferredCodex := false
	if _, explicitCodex := explicitHosts[AgentHostCodex]; !explicitCodex {
		if claudeVariant, hasClaude := explicitHosts[AgentHostClaudeCode]; hasClaude {
			explicitHosts[AgentHostCodex] = claudeVariant
			manifestHosts = append(manifestHosts, AgentHostCodex)
			sort.Strings(manifestHosts)
			inferredCodex = true
		}
	}
	bins, err := agentPackageBins(root)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	binNames := map[string]string{}
	for name, path := range bins {
		binNames[filepath.Clean(path)] = name
	}

	fixedByKind := map[string][]string{
		AgentComponentSkill:   {"skills"},
		AgentComponentCommand: {"commands", "src/commands", "opencode/commands", ".claude/commands"},
		AgentComponentAgent:   {"agents"},
		AgentComponentHook:    {"hooks/hooks.json"},
		AgentComponentMCP:     {".mcp.json"},
	}
	rawByKind := map[string]func(agentPluginManifest) json.RawMessage{
		AgentComponentSkill:   func(plugin agentPluginManifest) json.RawMessage { return plugin.Skills },
		AgentComponentCommand: func(plugin agentPluginManifest) json.RawMessage { return plugin.Commands },
		AgentComponentAgent:   func(plugin agentPluginManifest) json.RawMessage { return plugin.Agents },
		AgentComponentHook:    func(plugin agentPluginManifest) json.RawMessage { return plugin.Hooks },
		AgentComponentMCP:     func(plugin agentPluginManifest) json.RawMessage { return plugin.MCPServers },
	}

	for _, kind := range []string{AgentComponentSkill, AgentComponentCommand, AgentComponentAgent, AgentComponentHook, AgentComponentMCP} {
		for _, host := range manifestHosts {
			variant := explicitHosts[host]
			raw := rawByKind[kind](variant.plugin)
			hasDeclaration := len(raw) != 0 && string(raw) != "null"
			paths := []string{}
			if hasDeclaration {
				trimmed := strings.TrimSpace(string(raw))
				if strings.HasPrefix(trimmed, "{") && (kind == AgentComponentHook || kind == AgentComponentMCP) {
					key := [2]string{kind, filepath.Join(root, filepath.FromSlash(variant.info.Path))}
					if candidates[key] == nil {
						candidates[key] = map[string]bool{}
					}
					candidates[key][host] = true
					continue
				}
				declared, err := agentManifestPaths(root, raw)
				if err != nil {
					return nil, fmt.Errorf("AGENT_PACKAGE_MANIFEST_PATH_INVALID: %s: %w", kind, err)
				}
				paths = declared
			} else {
				for _, fixedPath := range fixedByKind[kind] {
					fixed := filepath.Join(root, filepath.FromSlash(fixedPath))
					if _, err := os.Stat(fixed); err == nil {
						paths = append(paths, fixed)
					} else if !errors.Is(err, os.ErrNotExist) {
						return nil, err
					}
				}
			}
			for _, path := range paths {
				files, err := agentComponentFiles(kind, path)
				if err != nil {
					return nil, err
				}
				for _, file := range files {
					key := [2]string{kind, file}
					if candidates[key] == nil {
						candidates[key] = map[string]bool{}
					}
					candidates[key][host] = true
				}
				if len(files) == 0 {
					return nil, fmt.Errorf("AGENT_PACKAGE_COMPONENT_MISSING: %s", agentPackageRelative(root, path))
				}
			}
		}
	}

	cliFiles, err := agentCLIFiles(root)
	if err != nil {
		return nil, err
	}
	for _, file := range cliFiles {
		key := [2]string{AgentComponentCLI, file}
		if candidates[key] == nil {
			candidates[key] = map[string]bool{}
		}
		for _, host := range manifestHosts {
			candidates[key][host] = true
		}
	}

	components := []AgentPackageComponent{}
	for key, hosts := range candidates {
		name := agentComponentName(key[0], key[1])
		if key[0] == AgentComponentCLI {
			if binName := binNames[filepath.Clean(key[1])]; binName != "" {
				name = binName
			}
		}
		component := AgentPackageComponent{
			Kind: key[0],
			Name: name,
			Path: agentPackageRelative(root, key[1]),
		}
		hostNames := []string{}
		for host := range hosts {
			hostNames = append(hostNames, host)
		}
		sort.Strings(hostNames)
		for _, host := range hostNames {
			component.Hosts = append(component.Hosts, agentComponentHostState(key[0], host))
		}
		if !inferredCodex {
			if key[0] == AgentComponentCommand || key[0] == AgentComponentAgent {
				hasClaude := false
				hasCodex := false
				for _, host := range component.Hosts {
					hasClaude = hasClaude || host.Host == AgentHostClaudeCode
					hasCodex = hasCodex || host.Host == AgentHostCodex
				}
				if hasClaude && !hasCodex {
					component.Hosts = append(component.Hosts, agentComponentHostState(key[0], AgentHostCodex))
				}
			}
		}
		sort.Slice(component.Hosts, func(i, j int) bool {
			return component.Hosts[i].Host < component.Hosts[j].Host
		})
		components = append(components, component)
	}
	sort.Slice(components, func(i, j int) bool {
		if components[i].Kind != components[j].Kind {
			return components[i].Kind < components[j].Kind
		}
		if components[i].Name != components[j].Name {
			return components[i].Name < components[j].Name
		}
		return components[i].Path < components[j].Path
	})
	return components, nil
}

func agentManifestPaths(root string, raw json.RawMessage) ([]string, error) {
	var single string
	if err := json.Unmarshal(raw, &single); err == nil {
		path, err := agentResolveManifestPath(root, single)
		if err != nil {
			return nil, err
		}
		return []string{path}, nil
	}
	var values []json.RawMessage
	if err := json.Unmarshal(raw, &values); err != nil {
		return nil, errors.New("manifest field must be a path string or array")
	}
	paths := []string{}
	for _, value := range values {
		var path string
		if err := json.Unmarshal(value, &path); err == nil {
			resolved, err := agentResolveManifestPath(root, path)
			if err != nil {
				return nil, err
			}
			paths = append(paths, resolved)
			continue
		}
		var object struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal(value, &object); err != nil || object.Path == "" {
			return nil, errors.New("manifest array entry must be a path string or an object with path")
		}
		resolved, err := agentResolveManifestPath(root, object.Path)
		if err != nil {
			return nil, err
		}
		paths = append(paths, resolved)
	}
	return paths, nil
}

func agentResolveManifestPath(root, value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" || strings.ContainsAny(value, "\\\x00") {
		return "", errors.New("path is empty or contains an invalid character")
	}
	path := filepath.FromSlash(value)
	if filepath.IsAbs(path) {
		relative, err := filepath.Rel(root, path)
		if err != nil || !RelativePath(relative) {
			return "", errors.New("absolute path escapes package root")
		}
		return filepath.Join(root, relative), nil
	}
	path = filepath.Clean(path)
	if !RelativePath(path) {
		return "", errors.New("relative path escapes package root")
	}
	return filepath.Join(root, path), nil
}

func agentComponentFiles(kind, target string) ([]string, error) {
	info, err := os.Stat(target)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		if !info.Mode().IsRegular() {
			return nil, errors.New("AGENT_PACKAGE_COMPONENT_NOT_REGULAR")
		}
		if agentComponentFile(kind, target) {
			return []string{filepath.Clean(target)}, nil
		}
		return nil, nil
	}
	files := []string{}
	err = filepath.WalkDir(target, func(path string, entry fs.DirEntry, walkErr error) error {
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
		if info.Mode().IsRegular() && agentComponentFile(kind, path) {
			files = append(files, filepath.Clean(path))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	return files, nil
}

func agentComponentFile(kind, path string) bool {
	switch kind {
	case AgentComponentSkill:
		return filepath.Base(path) == "SKILL.md"
	case AgentComponentCommand, AgentComponentAgent:
		return strings.EqualFold(filepath.Ext(path), ".md")
	case AgentComponentHook, AgentComponentMCP:
		return strings.EqualFold(filepath.Ext(path), ".json")
	}
	return false
}

func agentComponentName(kind, path string) string {
	switch kind {
	case AgentComponentSkill, AgentComponentAgent:
		if name, _ := skillDeclaredName(path); name != "" {
			return name
		}
	case AgentComponentCommand:
		return strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	case AgentComponentHook:
		return strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	case AgentComponentMCP:
		return "mcp"
	}
	if kind == AgentComponentSkill {
		return filepath.Base(filepath.Dir(path))
	}
	return strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
}

func agentComponentHostState(kind, host string) AgentPackageComponentHost {
	state := AgentPackageComponentHost{
		Host:      host,
		Available: false,
		Status:    AgentComponentUnavailable,
	}
	switch host {
	case AgentHostClaudeCode:
		switch kind {
		case AgentComponentSkill, AgentComponentCommand, AgentComponentAgent:
			state.Available = true
			state.Status = AgentComponentAvailable
			state.Reason = "Claude Code host adapter projects this component into an official discovery path"
		case AgentComponentCLI:
			state.Available = true
			state.Status = AgentComponentAvailable
			state.Reason = "bundled CLI file is preserved inside the installed package"
		case AgentComponentHook:
			state.Reason = "Claude Code hook registration is not implemented in this version"
		case AgentComponentMCP:
			state.Reason = "Claude Code MCP registration is not implemented in this version"
		}
	case AgentHostCodex:
		switch kind {
		case AgentComponentSkill:
			state.Available = true
			state.Status = AgentComponentAvailable
			state.Reason = "Codex host adapter projects this skill into the user skills root"
		case AgentComponentCLI:
			state.Available = true
			state.Status = AgentComponentAvailable
			state.Reason = "bundled CLI file is preserved inside the installed package"
		case AgentComponentCommand, AgentComponentAgent:
			state.Status = AgentComponentUnsupported
			state.Reason = "Codex has no command or agent package component concept"
		case AgentComponentHook:
			state.Reason = "Codex hook registration is not implemented in this version"
		case AgentComponentMCP:
			state.Reason = "Codex MCP registration is not implemented in this version"
		}
	default:
		state.Reason = "host adapter is not implemented"
	}
	return state
}

func agentCLIFiles(root string) ([]string, error) {
	paths := []string{}
	bins, err := agentPackageBins(root)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, path := range bins {
		paths = append(paths, path)
	}
	for _, directory := range []string{"cli", "scripts"} {
		base := filepath.Join(root, directory)
		err := filepath.WalkDir(base, func(path string, entry fs.DirEntry, walkErr error) error {
			if errors.Is(walkErr, os.ErrNotExist) {
				return nil
			}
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
			if !info.Mode().IsRegular() {
				return nil
			}
			extension := strings.ToLower(filepath.Ext(path))
			if scanScriptExts[extension] || info.Mode()&0111 != 0 {
				paths = append(paths, filepath.Clean(path))
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sort.Strings(paths)
	unique := []string{}
	for _, path := range paths {
		if len(unique) == 0 || unique[len(unique)-1] != path {
			unique = append(unique, path)
		}
	}
	return unique, nil
}

func agentPackageBins(root string) (map[string]string, error) {
	body, err := os.ReadFile(filepath.Join(root, "package.json"))
	if err != nil {
		return nil, err
	}
	var packageFile struct {
		Bin json.RawMessage `json:"bin"`
	}
	if err = json.Unmarshal(body, &packageFile); err != nil {
		return nil, err
	}
	bins := map[string]string{}
	if len(packageFile.Bin) == 0 || string(packageFile.Bin) == "null" {
		return bins, nil
	}
	var single string
	if err := json.Unmarshal(packageFile.Bin, &single); err == nil {
		name := filepath.Base(root)
		if name == "" || name == "." {
			return bins, nil
		}
		path, err := agentResolveManifestPath(root, single)
		if err != nil {
			return nil, errors.New("AGENT_PACKAGE_BIN_INVALID")
		}
		bins[name] = path
		return bins, nil
	}
	var values map[string]string
	if err := json.Unmarshal(packageFile.Bin, &values); err != nil {
		return nil, errors.New("AGENT_PACKAGE_BIN_INVALID")
	}
	for name, path := range values {
		if name == "" || strings.ContainsAny(name, "/\\\x00\r\n") {
			return nil, errors.New("AGENT_PACKAGE_BIN_INVALID")
		}
		resolved, err := agentResolveManifestPath(root, path)
		if err != nil {
			return nil, errors.New("AGENT_PACKAGE_BIN_INVALID")
		}
		bins[name] = resolved
	}
	return bins, nil
}

func agentPackageFiles(root string) ([]AgentPackageFile, string, error) {
	files := []AgentPackageFile{}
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
		if !info.Mode().IsRegular() {
			return nil
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if relative == ".lease" || relative == ".vilox-package-hash" {
			return nil
		}
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		hash := sha256.New()
		_, copyErr := io.Copy(hash, file)
		closeErr := file.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		files = append(files, AgentPackageFile{
			Path:   filepath.ToSlash(relative),
			Size:   info.Size(),
			Digest: hex.EncodeToString(hash.Sum(nil)),
		})
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	digest, err := agentPackageContentDigest(files, root)
	if err != nil {
		return nil, "", err
	}
	return files, digest, nil
}

func agentPackageContentDigest(files []AgentPackageFile, root string) (string, error) {
	hash := sha256.New()
	for _, summary := range files {
		file, err := os.Open(filepath.Join(root, filepath.FromSlash(summary.Path)))
		if err != nil {
			return "", err
		}
		_, writeErr := io.WriteString(hash, summary.Path+"\x00")
		if writeErr == nil {
			_, writeErr = io.Copy(hash, file)
		}
		if writeErr == nil {
			_, writeErr = io.WriteString(hash, "\x00")
		}
		closeErr := file.Close()
		if writeErr != nil {
			return "", writeErr
		}
		if closeErr != nil {
			return "", closeErr
		}
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func (manager AgentPackageManager) Install(ctx context.Context, source string, options AgentPackageInstallOptions) (AgentPackageInstallation, error) {
	if manager.Root == "" {
		return AgentPackageInstallation{}, errors.New("AGENT_PACKAGE_LIBRARY_ROOT_REQUIRED")
	}
	libraryRoot, err := filepath.Abs(manager.Root)
	if err != nil {
		return AgentPackageInstallation{}, err
	}
	manager.Root = libraryRoot
	sourceRoot, err := filepath.Abs(source)
	if err != nil {
		return AgentPackageInstallation{}, err
	}
	if err = validateAgentPackageSource(options); err != nil {
		return AgentPackageInstallation{}, err
	}
	layout, err := ParseAgentPackage(sourceRoot)
	if err != nil {
		return AgentPackageInstallation{}, err
	}
	files, digest, err := agentPackageFiles(sourceRoot)
	if err != nil {
		return AgentPackageInstallation{}, err
	}
	claudeRoot, scope, err := agentClaudeRoot(options)
	if err != nil {
		return AgentPackageInstallation{}, err
	}
	codexRoot, codexInstalled, err := agentCodexHome(options)
	if err != nil {
		return AgentPackageInstallation{}, err
	}
	workspace := ""
	if options.Workspace != "" {
		workspace, err = filepath.Abs(options.Workspace)
		if err != nil {
			return AgentPackageInstallation{}, err
		}
	}
	lock, err := manager.lock()
	if err != nil {
		return AgentPackageInstallation{}, err
	}
	defer unlock(lock)
	records, err := manager.registry()
	if err != nil {
		return AgentPackageInstallation{}, err
	}
	key := agentPackageKey(AgentPackageSourceRef{
		SourceID: options.SourceID,
		EntryID:  options.EntryID,
	})
	record := records[key]
	if record.Versions == nil {
		record.Versions = map[string]agentPackageVersionRecord{}
	}
	version, versionExists := record.Versions[options.Revision]
	if versionExists {
		if version.Revision != options.Revision || version.ContentDigest != digest || version.Name != layout.Name || version.Version != layout.Version {
			return AgentPackageInstallation{}, errors.New("AGENT_PACKAGE_REVISION_CONFLICT")
		}
		destination := manager.packageDirectory(AgentPackageSourceRef{
			SourceID: options.SourceID,
			EntryID:  options.EntryID,
			Revision: options.Revision,
		})
		if info, err := os.Stat(destination); err != nil || !info.IsDir() {
			return AgentPackageInstallation{}, errors.New("AGENT_PACKAGE_INSTALLED_DIRECTORY_MISSING")
		}
	}

	sourceRef := AgentPackageSourceRef{
		SourceID: options.SourceID,
		EntryID:  options.EntryID,
		Revision: options.Revision,
	}
	destination := manager.packageDirectory(sourceRef)
	installedNewDirectory := false
	destinationCommitted := false
	defer func() {
		if installedNewDirectory && !destinationCommitted {
			_ = os.RemoveAll(destination)
		}
	}()
	if !versionExists {
		if _, err = os.Stat(destination); err == nil {
			return AgentPackageInstallation{}, errors.New("AGENT_PACKAGE_REVISION_DIRECTORY_EXISTS")
		} else if !errors.Is(err, os.ErrNotExist) {
			return AgentPackageInstallation{}, err
		}
		if err = os.MkdirAll(filepath.Dir(destination), 0700); err != nil {
			return AgentPackageInstallation{}, err
		}
		temp, err := os.MkdirTemp(manager.directory(), ".install-")
		if err != nil {
			return AgentPackageInstallation{}, err
		}
		defer os.RemoveAll(temp)
		if err = copyDirectory(ctx, sourceRoot, temp); err != nil {
			return AgentPackageInstallation{}, err
		}
		if err = os.Rename(temp, destination); err != nil {
			return AgentPackageInstallation{}, err
		}
		installedNewDirectory = true
	}

	links, err := agentClaudeLinks(layout, sourceRef, destination, claudeRoot)
	if err != nil {
		return AgentPackageInstallation{}, err
	}
	codexLinkRoot := codexRoot
	if !codexInstalled {
		codexLinkRoot = ""
	}
	codexLinks, err := agentCodexLinks(layout, destination, codexLinkRoot)
	if err != nil {
		return AgentPackageInstallation{}, err
	}
	links = append(links, codexLinks...)
	previousLinks := []agentLink{}
	for revision, candidate := range record.Versions {
		if revision == options.Revision {
			continue
		}
		previousRoot, referenced := candidate.Workspaces[workspace]
		if !referenced {
			continue
		}
		previousSource := AgentPackageSourceRef{
			SourceID: options.SourceID,
			EntryID:  options.EntryID,
			Revision: revision,
		}
		previousLayout, parseErr := ParseAgentPackage(manager.packageDirectory(previousSource))
		if parseErr != nil {
			return AgentPackageInstallation{}, parseErr
		}
		previous, linkErr := agentClaudeLinks(previousLayout, previousSource, manager.packageDirectory(previousSource), previousRoot)
		if linkErr != nil {
			return AgentPackageInstallation{}, linkErr
		}
		previousLinks = append(previousLinks, previous...)
		previousCodexRoot, previousCodexInstalled, rootErr := agentCodexHome(AgentPackageInstallOptions{
			CodexHome: candidate.CodexRoot,
		})
		if rootErr != nil {
			return AgentPackageInstallation{}, rootErr
		}
		if previousCodexInstalled {
			previousCodexLinks, codexLinkErr := agentCodexLinks(previousLayout, manager.packageDirectory(previousSource), previousCodexRoot)
			if codexLinkErr != nil {
				return AgentPackageInstallation{}, codexLinkErr
			}
			previousLinks = append(previousLinks, previousCodexLinks...)
		}
	}
	if _, err = removeOwnedAgentLinks(previousLinks); err != nil {
		_, restoreErr := createAgentLinks(previousLinks)
		return AgentPackageInstallation{}, errors.Join(err, restoreErr)
	}
	created, err := createAgentLinks(links)
	if err != nil {
		removeAgentLinks(created)
		_, restoreErr := createAgentLinks(previousLinks)
		return AgentPackageInstallation{}, errors.Join(err, restoreErr)
	}
	if !versionExists {
		version = agentPackageVersionRecord{
			Name:          layout.Name,
			Version:       layout.Version,
			Description:   layout.Description,
			Revision:      options.Revision,
			ContentDigest: digest,
			Enabled:       true,
			InstalledAt:   time.Now().UTC().Format(time.RFC3339Nano),
			Workspaces:    map[string]string{},
			Files:         files,
		}
	} else if version.Workspaces == nil {
		version.Workspaces = map[string]string{}
	}
	version.Workspaces[workspace] = claudeRoot
	version.CodexRoot = codexRoot
	record.Versions[options.Revision] = version
	for revision, candidate := range record.Versions {
		if revision == options.Revision {
			continue
		}
		delete(candidate.Workspaces, workspace)
		record.Versions[revision] = candidate
	}
	staleRevisions := []string{}
	for revision, candidate := range record.Versions {
		if revision != options.Revision && len(candidate.Workspaces) == 0 {
			staleRevisions = append(staleRevisions, revision)
		}
	}
	for _, revision := range staleRevisions {
		delete(record.Versions, revision)
	}
	records[key] = record
	if err = manager.saveRegistry(records); err != nil {
		removeAgentLinks(created)
		_, restoreErr := createAgentLinks(previousLinks)
		return AgentPackageInstallation{}, errors.Join(err, restoreErr)
	}
	for _, revision := range staleRevisions {
		oldSource := AgentPackageSourceRef{
			SourceID: options.SourceID,
			EntryID:  options.EntryID,
			Revision: revision,
		}
		if err = os.RemoveAll(manager.packageDirectory(oldSource)); err != nil {
			return AgentPackageInstallation{}, fmt.Errorf("AGENT_PACKAGE_CLEANUP_FAILED: %w", err)
		}
	}
	destinationCommitted = true
	installation, err := manager.describeInstallation(AgentPackageInstallOptions{
		SourceID:        options.SourceID,
		EntryID:         options.EntryID,
		Revision:        options.Revision,
		Workspace:       workspace,
		ClaudeConfigDir: claudeRoot,
		CodexHome:       codexRoot,
	}, version, layout)
	if err != nil {
		return AgentPackageInstallation{}, err
	}
	for index := range installation.Hosts {
		if installation.Hosts[index].Host == AgentHostClaudeCode {
			installation.Hosts[index].Scope = scope
		}
	}
	return installation, nil
}

func validateAgentPackageSource(options AgentPackageInstallOptions) error {
	if !identifier.MatchString(options.SourceID) {
		return errors.New("AGENT_PACKAGE_SOURCE_ID_INVALID")
	}
	if !validCatalogEntryID(options.EntryID) {
		return errors.New("AGENT_PACKAGE_ENTRY_ID_INVALID")
	}
	if !validAgentPackageRevision(options.Revision) {
		return errors.New("AGENT_PACKAGE_REVISION_INVALID")
	}
	return nil
}

func validAgentPackageRevision(revision string) bool {
	return revision != "" && !strings.ContainsAny(revision, " \t\r\n/\\\x00") && !strings.HasPrefix(revision, ".")
}

func agentPackageKey(source AgentPackageSourceRef) string {
	return source.SourceID + "/" + source.EntryID
}

func (manager AgentPackageManager) List() ([]AgentPackageInstallation, error) {
	if manager.Root == "" {
		return nil, errors.New("AGENT_PACKAGE_LIBRARY_ROOT_REQUIRED")
	}
	libraryRoot, err := filepath.Abs(manager.Root)
	if err != nil {
		return nil, err
	}
	manager.Root = libraryRoot
	lock, err := manager.lock()
	if err != nil {
		return nil, err
	}
	defer unlock(lock)
	records, err := manager.registry()
	if err != nil {
		return nil, err
	}
	keys := []string{}
	for key := range records {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	result := []AgentPackageInstallation{}
	for _, key := range keys {
		record := records[key]
		parts := strings.SplitN(key, "/", 2)
		if len(parts) != 2 {
			return nil, errors.New("AGENT_PACKAGE_REGISTRY_INVALID")
		}
		revisions := make([]string, 0, len(record.Versions))
		for revision := range record.Versions {
			revisions = append(revisions, revision)
		}
		sort.Slice(revisions, func(i, j int) bool {
			left, right := record.Versions[revisions[i]], record.Versions[revisions[j]]
			if left.InstalledAt != right.InstalledAt {
				return left.InstalledAt > right.InstalledAt
			}
			return revisions[i] < revisions[j]
		})
		for _, revision := range revisions {
			version := record.Versions[revision]
			source := AgentPackageSourceRef{
				SourceID: parts[0],
				EntryID:  parts[1],
				Revision: version.Revision,
			}
			if err = validateAgentPackageSource(AgentPackageInstallOptions{
				SourceID: source.SourceID,
				EntryID:  source.EntryID,
				Revision: source.Revision,
			}); err != nil {
				return nil, errors.New("AGENT_PACKAGE_REGISTRY_INVALID")
			}
			layout, err := ParseAgentPackage(manager.packageDirectory(source))
			if err != nil {
				return nil, err
			}
			workspaces := make([]string, 0, len(version.Workspaces))
			for workspace := range version.Workspaces {
				workspaces = append(workspaces, workspace)
			}
			sort.Strings(workspaces)
			for _, workspace := range workspaces {
				options := AgentPackageInstallOptions{
					SourceID:        source.SourceID,
					EntryID:         source.EntryID,
					Revision:        source.Revision,
					Workspace:       workspace,
					ClaudeConfigDir: version.Workspaces[workspace],
					CodexHome:       version.CodexRoot,
				}
				installation, err := manager.describeInstallation(options, version, layout)
				if err != nil {
					return nil, err
				}
				result = append(result, installation)
			}
		}
	}
	return result, nil
}

func (manager AgentPackageManager) describeInstallation(options AgentPackageInstallOptions, record agentPackageVersionRecord, layout AgentPackageLayout) (AgentPackageInstallation, error) {
	source := AgentPackageSourceRef{
		SourceID: options.SourceID,
		EntryID:  options.EntryID,
		Revision: options.Revision,
	}
	claudeRoot, scope, err := agentClaudeRoot(options)
	if err != nil {
		return AgentPackageInstallation{}, err
	}
	codexRoot, codexInstalled, err := agentCodexHome(options)
	if err != nil {
		return AgentPackageInstallation{}, err
	}
	installation := AgentPackageInstallation{
		AgentPackageSourceRef: source,
		Name:                  layout.Name,
		Version:               layout.Version,
		Description:           layout.Description,
		ContentDigest:         record.ContentDigest,
		Enabled:               record.Enabled,
		Workspace:             options.Workspace,
		ClaudeRoot:            claudeRoot,
		CodexRoot:             codexRoot,
		Directory:             manager.packageDirectory(source),
		Files:                 append([]AgentPackageFile{}, record.Files...),
		Manifests:             append([]AgentPackageManifest{}, layout.Manifests...),
		Components:            append([]AgentPackageComponent{}, layout.Components...),
	}
	links, err := agentClaudeLinks(layout, source, installation.Directory, claudeRoot)
	if err != nil {
		return AgentPackageInstallation{}, err
	}
	codexLinkRoot := codexRoot
	if !codexInstalled {
		codexLinkRoot = ""
	}
	codexLinks, err := agentCodexLinks(layout, installation.Directory, codexLinkRoot)
	if err != nil {
		return AgentPackageInstallation{}, err
	}
	links = append(links, codexLinks...)
	linksByComponent := map[string][]agentLink{}
	for _, link := range links {
		key := link.Host + "\x00" + link.Kind + "\x00" + link.ComponentPath
		linksByComponent[key] = append(linksByComponent[key], link)
	}
	for index := range installation.Components {
		component := &installation.Components[index]
		for hostIndex := range component.Hosts {
			state := &component.Hosts[hostIndex]
			if !state.Available {
				continue
			}
			if component.Kind == AgentComponentCLI {
				switch state.Host {
				case AgentHostClaudeCode:
					state.Reason = "bundled CLI file is present at " + filepath.Join(installation.Directory, filepath.FromSlash(component.Path))
				case AgentHostCodex:
					state.Reason = "bundled CLI file is present at " + filepath.Join(installation.Directory, filepath.FromSlash(component.Path))
				}
				continue
			}
			if state.Host != AgentHostClaudeCode && state.Host != AgentHostCodex {
				continue
			}
			componentLinks := linksByComponent[state.Host+"\x00"+component.Kind+"\x00"+component.Path]
			state.Available = record.Enabled && agentLinksPresent(componentLinks)
			if !record.Enabled {
				state.Status = AgentComponentUnavailable
				state.Reason = "agent package is disabled"
			} else if !state.Available {
				state.Status = AgentComponentUnavailable
				if state.Host == AgentHostCodex && !codexInstalled {
					state.Reason = "Codex home was not found at " + codexRoot
				} else if state.Host == AgentHostCodex {
					state.Reason = "Codex discovery link is missing"
				} else {
					state.Reason = "Claude Code discovery link is missing"
				}
			} else {
				state.Status = AgentComponentAvailable
				if state.Host == AgentHostCodex {
					state.Reason = "Codex discovers the skill through " + componentLinks[0].Target
				} else {
					state.Reason = "Claude Code discovers the component through " + componentLinks[0].Target
				}
			}
		}
	}
	installation.Hosts = describeAgentHosts(installation.Manifests, installation.Components, codexRoot, codexInstalled)
	for index := range installation.Hosts {
		switch installation.Hosts[index].Host {
		case AgentHostClaudeCode:
			installation.Hosts[index].Scope = scope
			installation.Hosts[index].Root = claudeRoot
		case AgentHostCodex:
			installation.Hosts[index].Scope = "user"
			installation.Hosts[index].Root = codexRoot
		}
	}
	return installation, nil
}

func describeAgentHosts(manifests []AgentPackageManifest, components []AgentPackageComponent, codexRoot string, codexInstalled bool) []AgentPackageHostState {
	hostNames := map[string]bool{}
	for _, manifest := range manifests {
		hostNames[manifest.Host] = true
	}
	for _, component := range components {
		for _, host := range component.Hosts {
			hostNames[host.Host] = true
		}
	}
	if len(manifests) == 0 {
		hostNames[AgentHostClaudeCode] = true
		hostNames[AgentHostCodex] = true
	}
	hosts := []AgentPackageHostState{}
	for hostName := range hostNames {
		switch hostName {
		case AgentHostClaudeCode:
			state := AgentPackageHostState{
				Host:   AgentHostClaudeCode,
				Status: AgentHostReady,
				Reason: "Claude Code discovery links are installed",
			}
			for _, component := range components {
				for _, host := range component.Hosts {
					if host.Host == AgentHostClaudeCode && !host.Available {
						state.Status = AgentHostPartial
					}
				}
			}
			hosts = append(hosts, state)
		case AgentHostCodex:
			state := AgentPackageHostState{
				Host: AgentHostCodex,
			}
			if !codexInstalled {
				state.Status = AgentHostUnavailable
				state.Reason = "Codex home was not found at " + codexRoot
				hosts = append(hosts, state)
				continue
			}
			hasAvailable := false
			state.Status = AgentHostReady
			state.Reason = "Codex skill discovery links are installed"
			for _, component := range components {
				for _, host := range component.Hosts {
					if host.Host != AgentHostCodex {
						continue
					}
					if host.Available {
						hasAvailable = true
					} else {
						state.Status = AgentHostPartial
					}
				}
			}
			if !hasAvailable {
				state.Status = AgentHostPartial
				state.Reason = "package has no component that Codex can project"
			}
			hosts = append(hosts, state)
		}
	}
	sort.Slice(hosts, func(i, j int) bool { return hosts[i].Host < hosts[j].Host })
	return hosts
}

func agentPackageRelative(root, path string) string {
	relative, err := filepath.Rel(root, path)
	if err != nil {
		return filepath.ToSlash(path)
	}
	return filepath.ToSlash(relative)
}
