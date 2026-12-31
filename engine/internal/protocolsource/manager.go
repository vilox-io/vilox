// Package protocolsource routes protocol descriptor compilation and source
// reads to CLI plugins. The Engine keeps no repository list or compiler of its
// own; a plugin resolves app commits and writes the descriptor file it owns.
package protocolsource

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/vilox-io/vilox/engine/internal/extensions"
	"github.com/vilox-io/vilox/engine/internal/redact"
	"github.com/vilox-io/vilox/engine/internal/resources"
	"github.com/vilox-io/vilox/sdk/protodescriptor"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
)

type App struct {
	Platform  string `json:"platform,omitempty"`
	Source    string `json:"source,omitempty"`
	Build     string `json:"build,omitempty"`
	Commit    string `json:"commit,omitempty"`
	Workspace string `json:"workspace,omitempty"`
}

type Resolution = resources.BuildResolution

type SourceInfo struct {
	ID            string
	Kind          string
	Plugin        string
	Name          string
	Repository    string
	Directory     string
	Commit        string
	Fallback      bool
	VersionPolicy string
	Mounted       bool
}

type SearchResult struct {
	PluginID string `json:"pluginId,omitempty"`
	Source   string `json:"source"`
	Ref      string `json:"ref"`
	Title    string `json:"title"`
	Snippet  string `json:"snippet"`
	Commit   string `json:"commit,omitempty"`
}

type Document struct {
	Ref    string `json:"ref"`
	Body   string `json:"body"`
	Commit string `json:"commit,omitempty"`
}

type PublishInput struct {
	Title  string   `json:"title"`
	Body   string   `json:"body"`
	Source string   `json:"source"`
	Ref    string   `json:"ref"`
	Tags   []string `json:"tags"`
}

type Manager struct {
	Root      string
	plugins   func(context.Context, string) ([]extensions.Installed, error)
	runtime   extensions.Executor
	Store     envVarStore
	Resources *resources.Manager

	mu        sync.Mutex
	lastRaw   map[string][]byte
	commits   map[string]string
	fallbacks map[string]bool
}

type envVarStore interface {
	Resolve(ctx context.Context, workspace string) (map[string]string, error)
}

type binding struct {
	plugin extensions.Installed
	source extensions.Source
}

func New(root string, plugins extensions.Manager) *Manager {
	return &Manager{Root: root, plugins: plugins.WorkspacePlugins, runtime: plugins.Executor(), commits: map[string]string{}, fallbacks: map[string]bool{}, lastRaw: map[string][]byte{}}
}

func (m *Manager) pluginsForWorkspace(workspace string) extensions.Executor {
	plugins := m.runtime
	plugins.WorkspaceID = workspace
	if m.Store == nil || workspace == "" {
		return plugins
	}
	service := m.Store
	plugins.Env = func(ctx context.Context) (map[string]string, error) {
		return service.Resolve(ctx, workspace)
	}
	return plugins
}

func NewForUser(plugins extensions.Manager) (*Manager, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	return New(filepath.Join(home, ".vilox"), plugins), nil
}

func (m *Manager) Resolve(ctx context.Context, app App) (Resolution, error) {
	result, err := m.ResolveBuildSources(ctx, resources.BuildInput(app))
	if err != nil || m.Resources == nil || app.Workspace == "" {
		return result, err
	}
	resolved, err := m.Resources.ResolveBuild(ctx, app.Workspace, resources.BuildInput(app), &result)
	if err != nil {
		return result, err
	}
	for id, commit := range resolved {
		result.Commits[id] = commit
		result.Fallback[id] = false
	}
	return result, nil
}

func (m *Manager) ResolveBuildSources(ctx context.Context, app resources.BuildInput) (Resolution, error) {
	result := Resolution{Commits: map[string]string{}, Fallback: map[string]bool{}}
	plugins, err := m.plugins(ctx, app.Workspace)
	if err != nil {
		return result, err
	}
	input, err := json.Marshal(app)
	if err != nil {
		return result, err
	}
	execPlugins := m.pluginsForWorkspace(app.Workspace)
	for _, plugin := range plugins {
		if plugin.ResolveApp == nil {
			continue
		}
		_, output, err := execPlugins.RunCommand(ctx, plugin.ID, plugin.Version, plugin.ResolveApp.Command, input)
		if err != nil {
			return result, err
		}
		raw, err := json.Marshal(output)
		if err != nil {
			return result, err
		}
		var resolved Resolution
		if json.Unmarshal(raw, &resolved) != nil || resolved.Commits == nil {
			return result, errors.New("PLUGIN_RESOLVE_APP_OUTPUT_INVALID")
		}
		for id, commit := range resolved.Commits {
			if !validCommit(commit) {
				return result, errors.New("PLUGIN_RESOLVE_APP_COMMIT_INVALID")
			}
			if previous, exists := result.Commits[id]; exists && (previous != commit || result.Fallback[id] != resolved.Fallback[id]) {
				return result, fmt.Errorf("PLUGIN_RESOLVE_APP_SOURCE_CONFLICT: %s", id)
			}
			result.Commits[id] = commit
			result.Fallback[id] = resolved.Fallback[id]
			key := sourceKey(app.Workspace, plugin.ID, id)
			m.mu.Lock()
			m.commits[key] = commit
			m.fallbacks[key] = resolved.Fallback[id]
			m.mu.Unlock()
		}
	}
	return result, nil
}

// Descriptor returns the plugin-owned descriptor file for the app commit.
// Protocol sources without a resolved commit mapping fail before invocation.
func (m *Manager) Descriptor(ctx context.Context, workspace, appCommit string) (string, error) {
	bindings, err := m.bindings(ctx, workspace)
	if err != nil {
		return "", err
	}
	resolved := Resolution{Commits: map[string]string{}, Fallback: map[string]bool{}}
	if appCommit != "" {
		resolved, err = m.Resolve(ctx, App{Commit: appCommit, Workspace: workspace})
		if err != nil {
			return "", err
		}
	} else if m.Resources != nil && workspace != "" {
		values, err := m.Resources.ResolveBuild(ctx, workspace, resources.BuildInput{Workspace: workspace}, nil)
		if err != nil {
			return "", err
		}
		for id, commit := range values {
			resolved.Commits[id] = commit
			resolved.Fallback[id] = false
		}
	}
	paths := make([]string, 0, len(bindings))
	for _, item := range bindings {
		if item.source.Kind != "protocol" {
			continue
		}
		commit := resolved.Commits[item.source.ID]
		if commit == "" {
			return "", fmt.Errorf("PROTOCOL_SOURCE_COMMIT_MISSING: %s", item.source.ID)
		}
		if !validCommit(commit) {
			return "", errors.New("PROTOCOL_SOURCE_COMMIT_INVALID")
		}
		fallback := resolved.Fallback[item.source.ID]
		key := sourceKey(workspace, item.plugin.ID, item.source.ID)
		m.mu.Lock()
		m.commits[key] = commit
		m.fallbacks[key] = fallback
		m.mu.Unlock()
		path, err := m.descriptorFile(ctx, workspace, item.plugin, commit)
		if err != nil {
			return "", err
		}
		paths = append(paths, path)
	}
	if len(paths) == 0 {
		return "", errors.New("PROTOCOL_SOURCE_NOT_FOUND")
	}
	path, raw, err := m.mergedDescriptor(paths)
	if err != nil {
		return "", err
	}
	m.mu.Lock()
	m.lastRaw[workspace] = raw
	m.mu.Unlock()
	return path, nil
}

func (m *Manager) SourcesForWorkspace(ctx context.Context, workspace string) ([]SourceInfo, error) {
	bindings, err := m.bindings(ctx, workspace)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]SourceInfo, len(bindings))
	for _, item := range bindings {
		key := sourceKey(workspace, item.plugin.ID, item.source.ID)
		m.mu.Lock()
		commit := m.commits[key]
		fallback := commit != "" && m.fallbacks[key]
		m.mu.Unlock()
		name := item.source.Name
		if name == "" {
			name = item.source.ID
		}
		if err := mergeSourceInfo(byID, SourceInfo{
			ID:         item.source.ID,
			Kind:       item.source.Kind,
			Plugin:     item.plugin.ID,
			Name:       name,
			Repository: item.source.Repository,
			Directory:  item.source.Directory,
			Commit:     commit,
			Fallback:   fallback,
		}); err != nil {
			return nil, err
		}
	}
	if m.Resources != nil && workspace != "" {
		mounted, err := m.Resources.Sources(workspace)
		if err != nil {
			return nil, err
		}
		for _, source := range mounted {
			if err := mergeSourceInfo(byID, SourceInfo{
				ID:            source.ID,
				Kind:          source.Kind,
				Name:          source.Name,
				Repository:    source.Repository,
				Directory:     source.Directory,
				Commit:        source.Revision,
				VersionPolicy: source.VersionPolicy,
				Mounted:       source.Mounted,
			}); err != nil {
				return nil, err
			}
		}
	}
	result := make([]SourceInfo, 0, len(byID))
	for _, source := range byID {
		result = append(result, source)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result, nil
}

func mergeSourceInfo(byID map[string]SourceInfo, incoming SourceInfo) error {
	existing, found := byID[incoming.ID]
	if !found {
		byID[incoming.ID] = incoming
		return nil
	}
	if existing.Kind != incoming.Kind || existing.Repository != incoming.Repository || existing.Directory != incoming.Directory {
		return fmt.Errorf("PROTOCOL_SOURCE_ID_CONFLICT: %s", incoming.ID)
	}
	if existing.Plugin == "" {
		existing.Plugin = incoming.Plugin
	}
	if (existing.Name == "" || existing.Name == existing.ID) && incoming.Name != "" {
		existing.Name = incoming.Name
	}
	if incoming.Mounted {
		existing.Mounted = true
	}
	if incoming.VersionPolicy != "" {
		existing.VersionPolicy = incoming.VersionPolicy
	}
	if incoming.Commit != "" {
		existing.Commit = incoming.Commit
		existing.Fallback = false
	}
	byID[incoming.ID] = existing
	return nil
}

type SearchFailure struct {
	Source string `json:"source"`
	Error  string `json:"error"`
}

type SearchResponse struct {
	Results  []SearchResult  `json:"results"`
	Skipped  int             `json:"skipped"`
	Failures []SearchFailure `json:"failures"`
}

func (m *Manager) Search(ctx context.Context, workspace, query string, kinds, sources []string, commit string) (SearchResponse, error) {
	result := SearchResponse{Results: []SearchResult{}, Failures: []SearchFailure{}}
	if len(kinds) > 0 && len(sources) > 0 {
		return result, errors.New("CONTEXT_SOURCE_FILTER_CONFLICT")
	}
	plugins, err := m.plugins(ctx, workspace)
	if err != nil {
		return result, err
	}
	// context.search is also callable directly, outside task planning.
	query = redact.RedactText(query)
	commit = redact.RedactText(commit)
	selected := map[string]bool{}
	for _, plugin := range plugins {
		if plugin.Problem != "" {
			// Explicit source IDs are accounted for below, even when a
			// damaged package cannot supply its source declarations.
			if len(sources) == 0 {
				result.Failures = append(result.Failures, SearchFailure{Source: plugin.ID, Error: "PLUGIN_PACKAGE_UNAVAILABLE"})
			}
			continue
		}
		if plugin.Context == nil {
			continue
		}
		payload := map[string]any{"query": query, "commit": commit}
		var local []string
		if len(sources) > 0 {
			for _, id := range sources {
				if slices.Contains(plugin.Context.SearchSources, id) || slices.ContainsFunc(plugin.Sources, func(source extensions.Source) bool { return source.ID == id }) {
					local = append(local, id)
					selected[id] = true
				}
			}
			if len(local) == 0 {
				continue
			}
			payload["sources"] = local
		} else if len(kinds) > 0 {
			payload["kinds"] = kinds
		}
		input, err := json.Marshal(payload)
		if err != nil {
			return result, err
		}
		_, output, err := m.pluginsForWorkspace(workspace).RunCommand(ctx, plugin.ID, plugin.Version, plugin.Context.Search, input)
		if err != nil {
			if ctx.Err() != nil {
				return result, ctx.Err()
			}
			result.Failures = append(result.Failures, SearchFailure{Source: plugin.ID, Error: err.Error()})
			continue
		}
		raw, err := json.Marshal(output)
		if err != nil {
			return result, err
		}
		var response SearchResponse
		if json.Unmarshal(raw, &response) != nil || response.Results == nil || response.Skipped < 0 {
			return result, errors.New("PLUGIN_CONTEXT_SEARCH_OUTPUT_INVALID")
		}
		for _, hit := range response.Results {
			if len(local) > 0 && !slices.Contains(local, hit.Source) {
				return result, errors.New("PLUGIN_CONTEXT_SOURCE_MISMATCH")
			}
			hit.PluginID = plugin.ID
			result.Results = append(result.Results, hit)
		}
		result.Skipped += response.Skipped
		result.Failures = append(result.Failures, response.Failures...)
	}
	for _, id := range sources {
		if !selected[id] {
			result.Failures = append(result.Failures, SearchFailure{Source: id, Error: "CONTEXT_SOURCE_NOT_AVAILABLE"})
		}
	}
	return result, nil
}

func (m *Manager) contextProvider(ctx context.Context, workspace, id string, publish bool) (extensions.Installed, error) {
	plugins, err := m.plugins(ctx, workspace)
	if err != nil {
		return extensions.Installed{}, err
	}
	var selected extensions.Installed
	for _, plugin := range plugins {
		if id != "" && plugin.ID != id {
			continue
		}
		if plugin.Problem != "" {
			if id != "" {
				return extensions.Installed{}, errors.New("PLUGIN_PACKAGE_UNAVAILABLE")
			}
			// A missing or unreadable publisher cannot silently redirect a write.
			if publish {
				return extensions.Installed{}, errors.New("CONTEXT_PLUGIN_AMBIGUOUS")
			}
			continue
		}
		if plugin.Context == nil {
			continue
		}
		if publish && (plugin.Context.Publish == "" || !hasKind(plugin.Sources, "knowledge")) {
			continue
		}
		if !publish && plugin.Context.Read == "" {
			continue
		}
		if selected.ID != "" {
			return extensions.Installed{}, errors.New("CONTEXT_PLUGIN_AMBIGUOUS")
		}
		selected = plugin
	}
	if selected.ID == "" {
		if publish {
			return selected, errors.New("PLUGIN_CONTEXT_PUBLISH_UNAVAILABLE")
		}
		return selected, errors.New("CONTEXT_SOURCE_NOT_AVAILABLE")
	}
	return selected, nil
}

func (m *Manager) Read(ctx context.Context, workspace, ref, commit, pluginID string) (Document, error) {
	if pluginID == "" && m.Resources != nil && workspace != "" {
		sourceID, name, ok := splitSourceRef(ref)
		if ok {
			sources, err := m.Resources.Sources(workspace)
			if err != nil {
				return Document{}, err
			}
			for _, source := range sources {
				if source.ID != sourceID {
					continue
				}
				content, err := m.Resources.ReadSource(ctx, workspace, sourceID, commit, name)
				if err != nil {
					return Document{}, err
				}
				return Document{Ref: ref, Body: content.Body, Commit: content.Revision}, nil
			}
		}
	}
	plugin, err := m.contextProvider(ctx, workspace, pluginID, false)
	if err != nil {
		return Document{}, err
	}
	input, err := json.Marshal(map[string]string{"ref": ref, "commit": commit})
	if err != nil {
		return Document{}, err
	}
	_, output, err := m.pluginsForWorkspace(workspace).RunCommand(ctx, plugin.ID, plugin.Version, plugin.Context.Read, input)
	if err != nil {
		return Document{}, err
	}
	raw, err := json.Marshal(output)
	if err != nil {
		return Document{}, err
	}
	var document Document
	if json.Unmarshal(raw, &document) != nil || document.Ref == "" {
		return Document{}, errors.New("PLUGIN_CONTEXT_READ_OUTPUT_INVALID")
	}
	return document, nil
}

func (m *Manager) Publish(ctx context.Context, workspace, pluginID string, input PublishInput, confirmed bool, expectedVersion string) (string, error) {
	if !confirmed {
		return "", errors.New("PLUGIN_ACTION_CONFIRMATION_REQUIRED")
	}
	plugin, err := m.contextProvider(ctx, workspace, pluginID, true)
	if err != nil {
		return "", err
	}
	if expectedVersion != "" && expectedVersion != plugin.Version {
		return "", errors.New("PLUGIN_ACTION_VERSION_CHANGED")
	}
	var action *extensions.Action
	for index := range plugin.Actions {
		if plugin.Actions[index].ID == "context.publish" {
			action = &plugin.Actions[index]
			break
		}
	}
	if action != nil {
		if err := action.CheckGuard(confirmed); err != nil {
			return "", err
		}
		if err := extensions.ValidateActionValue(action.Input, input, "PLUGIN_ACTION_INPUT_INVALID"); err != nil {
			return "", err
		}
	}
	payload, err := json.Marshal(input)
	if err != nil {
		return "", err
	}
	_, output, err := m.pluginsForWorkspace(workspace).RunCommand(ctx, plugin.ID, plugin.Version, plugin.Context.Publish, payload)
	if err != nil {
		return "", err
	}
	if action != nil {
		if err := extensions.ValidateActionValue(action.Output, output, "PLUGIN_ACTION_OUTPUT_INVALID"); err != nil {
			return "", err
		}
	}
	url, _ := output["url"].(string)
	if url == "" {
		return "", errors.New("PLUGIN_CONTEXT_PUBLISH_OUTPUT_INVALID")
	}
	return url, nil
}

func (m *Manager) DescriptorForMessage(ctx context.Context, workspace, message string) (string, error) {
	m.mu.Lock()
	raw := m.lastRaw[workspace]
	m.mu.Unlock()
	if len(raw) == 0 || message == "" {
		return "", nil
	}
	var set descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(raw, &set); err != nil {
		return "", err
	}
	file := descriptorMessage(&set, message)
	if file == nil {
		return "", nil
	}
	byName := map[string]*descriptorpb.FileDescriptorProto{}
	for _, item := range set.File {
		byName[item.GetName()] = item
	}
	seen := map[string]bool{}
	queue := []string{file.GetName()}
	subset := &descriptorpb.FileDescriptorSet{}
	for len(queue) != 0 {
		name := queue[0]
		queue = queue[1:]
		if seen[name] {
			continue
		}
		seen[name] = true
		item := byName[name]
		if item == nil {
			return "", fmt.Errorf("PROTOCOL_DESCRIPTOR_INVALID: %s", name)
		}
		subset.File = append(subset.File, item)
		queue = append(queue, item.GetDependency()...)
	}
	sort.Slice(subset.File, func(i, j int) bool { return subset.File[i].GetName() < subset.File[j].GetName() })
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(subset)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(data), nil
}

func (m *Manager) descriptorFile(ctx context.Context, workspace string, plugin extensions.Installed, commit string) (string, error) {
	if plugin.Descriptor == nil {
		return "", errors.New("PLUGIN_DESCRIPTOR_UNAVAILABLE")
	}
	_, output, err := m.pluginsForWorkspace(workspace).RunDeclared(ctx, plugin.ID, plugin.Version, plugin.Descriptor.Command, []string{"--commit", commit}, nil)
	if err != nil {
		return "", err
	}
	var result struct {
		File string `json:"file"`
	}
	if json.Unmarshal(output, &result) != nil || result.File == "" {
		return "", errors.New("PLUGIN_DESCRIPTOR_FILE_INVALID")
	}
	return result.File, nil
}

func (m *Manager) mergedDescriptor(paths []string) (string, []byte, error) {
	if len(paths) == 1 {
		raw, err := os.ReadFile(paths[0])
		if err != nil {
			return "", nil, err
		}
		if _, err := protodescriptor.Parse(raw); err != nil {
			return "", nil, fmt.Errorf("PROTOCOL_DESCRIPTOR_INVALID: %s", err)
		}
		return paths[0], raw, nil
	}
	set := &descriptorpb.FileDescriptorSet{}
	byName := map[string]*descriptorpb.FileDescriptorProto{}
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			return "", nil, err
		}
		var part descriptorpb.FileDescriptorSet
		if err := proto.Unmarshal(raw, &part); err != nil {
			return "", nil, fmt.Errorf("PROTOCOL_DESCRIPTOR_INVALID: %s", path)
		}
		for _, file := range part.File {
			if previous := byName[file.GetName()]; previous != nil {
				if !proto.Equal(previous, file) {
					return "", nil, fmt.Errorf("PROTOCOL_DESCRIPTOR_CONFLICT: %s", file.GetName())
				}
				continue
			}
			byName[file.GetName()] = file
			set.File = append(set.File, file)
		}
	}
	sort.Slice(set.File, func(i, j int) bool { return set.File[i].GetName() < set.File[j].GetName() })
	raw, err := proto.MarshalOptions{Deterministic: true}.Marshal(set)
	if err != nil {
		return "", nil, err
	}
	if _, err := protodescriptor.Parse(raw); err != nil {
		return "", nil, fmt.Errorf("PROTOCOL_DESCRIPTOR_INVALID: %s", err)
	}
	sum := sha256.Sum256(raw)
	path := filepath.Join(m.Root, "protocol", "descriptors", hex.EncodeToString(sum[:8])+".desc")
	if err := writeAtomic(path, raw); err != nil {
		return "", nil, err
	}
	return path, raw, nil
}

func (m *Manager) bindings(ctx context.Context, workspace string) ([]binding, error) {
	plugins, err := m.plugins(ctx, workspace)
	if err != nil {
		return nil, err
	}
	result := []binding{}
	for _, plugin := range plugins {
		for _, source := range plugin.Sources {
			result = append(result, binding{plugin: plugin, source: source})
		}
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].source.ID < result[j].source.ID || result[i].source.ID == result[j].source.ID && result[i].plugin.ID < result[j].plugin.ID
	})
	return result, nil
}

func writeAtomic(name string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(name), ".tmp-")
	if err != nil {
		return err
	}
	temp := file.Name()
	defer os.Remove(temp)
	if _, err = file.Write(data); err == nil {
		err = file.Sync()
	}
	err = errors.Join(err, file.Close())
	if err != nil {
		return err
	}
	if err = os.Chmod(temp, 0o600); err != nil {
		return err
	}
	return os.Rename(temp, name)
}

func sourceKey(workspace, pluginID, sourceID string) string {
	return workspace + "/" + pluginID + "/" + sourceID
}

func hasKind(sources []extensions.Source, kind string) bool {
	for _, source := range sources {
		if source.Kind == kind {
			return true
		}
	}
	return false
}

func splitSourceRef(ref string) (string, string, bool) {
	index := strings.Index(ref, ":")
	if index <= 0 || index == len(ref)-1 {
		return "", "", false
	}
	return ref[:index], ref[index+1:], true
}

var commitPattern = regexp.MustCompile(`^[0-9a-f]{4,64}$`)

func validCommit(value string) bool {
	return commitPattern.MatchString(value)
}

func descriptorMessage(set *descriptorpb.FileDescriptorSet, name string) *descriptorpb.FileDescriptorProto {
	for _, file := range set.File {
		for _, message := range file.MessageType {
			if containsMessage(file.GetPackage(), message, name) {
				return file
			}
		}
	}
	return nil
}

func containsMessage(prefix string, message *descriptorpb.DescriptorProto, name string) bool {
	full := message.GetName()
	if prefix != "" {
		full = prefix + "." + full
	}
	if full == name {
		return true
	}
	for _, nested := range message.NestedType {
		if containsMessage(full, nested, name) {
			return true
		}
	}
	return false
}
