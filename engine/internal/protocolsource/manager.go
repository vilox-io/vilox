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
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"dev.vilox/engine/internal/extensions"
	"dev.vilox/engine/internal/protodescriptor"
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

type Resolution struct {
	Commits  map[string]string `json:"commits"`
	Fallback map[string]bool   `json:"fallback,omitempty"`
}

type SourceInfo struct {
	ID         string
	Kind       string
	Plugin     string
	Name       string
	Repository string
	Commit     string
	Fallback   bool
}

type SearchResult struct {
	Source  string `json:"source"`
	Ref     string `json:"ref"`
	Title   string `json:"title"`
	Snippet string `json:"snippet"`
	Commit  string `json:"commit,omitempty"`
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
	Root    string
	Plugins extensions.Manager

	mu        sync.Mutex
	compileMu sync.Mutex
	lastRaw   []byte
	commits   map[string]string
	fallbacks map[string]bool
}

type binding struct {
	plugin extensions.Installed
	source extensions.Source
}

func New(root string, plugins extensions.Manager) *Manager {
	return &Manager{Root: root, Plugins: plugins, commits: map[string]string{}, fallbacks: map[string]bool{}}
}

func NewForUser(plugins extensions.Manager) (*Manager, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	return New(filepath.Join(home, ".vilox"), plugins), nil
}

func (m *Manager) Resolve(ctx context.Context, app App) (Resolution, error) {
	result := Resolution{Commits: map[string]string{}, Fallback: map[string]bool{}}
	plugins, err := m.contextPlugins()
	if err != nil {
		return result, err
	}
	for _, plugin := range plugins {
		if plugin.ResolveApp == nil {
			continue
		}
		input, err := json.Marshal(app)
		if err != nil {
			return result, err
		}
		_, output, err := m.Plugins.RunCommand(ctx, plugin.ID, plugin.Version, plugin.ResolveApp.Command, input)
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
			key := sourceKey(plugin.ID, id)
			result.Commits[id] = commit
			m.mu.Lock()
			m.commits[key] = commit
			m.fallbacks[key] = resolved.Fallback[id]
			m.mu.Unlock()
		}
	}
	return result, nil
}

// Descriptor returns the cached descriptor for the app commit. A protocol
// source with no resolved commit falls back to master.
func (m *Manager) Descriptor(ctx context.Context, workspace, appCommit string) (string, error) {
	m.compileMu.Lock()
	defer m.compileMu.Unlock()
	bindings, err := m.protocolBindings()
	if err != nil {
		return "", err
	}
	if len(bindings) == 0 {
		return "", errors.New("PROTOCOL_SOURCE_NOT_FOUND")
	}
	resolved := Resolution{Commits: map[string]string{}, Fallback: map[string]bool{}}
	if appCommit != "" {
		resolved, err = m.Resolve(ctx, App{Commit: appCommit, Workspace: workspace})
		if err != nil {
			return "", err
		}
	}
	paths := make([]string, 0, len(bindings))
	for _, item := range bindings {
		commit := resolved.Commits[item.source.ID]
		fallback := resolved.Fallback[item.source.ID]
		if commit == "" {
			commit = "master"
			fallback = true
		}
		if !validCommit(commit) {
			return "", errors.New("PROTOCOL_SOURCE_COMMIT_INVALID")
		}
		key := sourceKey(item.plugin.ID, item.source.ID)
		m.mu.Lock()
		m.commits[key] = commit
		m.fallbacks[key] = fallback
		m.mu.Unlock()
		path := m.descriptorPath(item.plugin.ID, commit)
		if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
			if err = m.compile(ctx, item.plugin, commit, path); err != nil {
				return "", err
			}
		} else if err != nil {
			return "", err
		}
		paths = append(paths, path)
	}
	path, raw, err := m.mergedDescriptor(paths)
	if err != nil {
		return "", err
	}
	m.mu.Lock()
	m.lastRaw = raw
	m.mu.Unlock()
	return path, nil
}

func (m *Manager) Sources() ([]SourceInfo, error) {
	bindings, err := m.bindings()
	if err != nil {
		return nil, err
	}
	result := make([]SourceInfo, 0, len(bindings))
	for _, item := range bindings {
		key := sourceKey(item.plugin.ID, item.source.ID)
		m.mu.Lock()
		commit, fallback := m.commits[key], m.fallbacks[key]
		m.mu.Unlock()
		name := item.source.Name
		if name == "" {
			name = item.source.ID
		}
		result = append(result, SourceInfo{ID: item.source.ID, Kind: item.source.Kind, Plugin: item.plugin.ID, Name: name, Repository: item.source.Repository, Commit: commit, Fallback: fallback})
	}
	return result, nil
}

// Commits returns the most recent resolved commit per source ID for run.json.
func (m *Manager) Commits() map[string]string {
	m.mu.Lock()
	defer m.mu.Unlock()
	result := make(map[string]string, len(m.commits))
	for key, commit := range m.commits {
		_, id, ok := strings.Cut(key, "/")
		if ok {
			result[id] = commit
		}
	}
	return result
}

func (m *Manager) Search(ctx context.Context, query string, kinds []string, commit string) ([]SearchResult, error) {
	plugins, err := m.contextPlugins()
	if err != nil {
		return nil, err
	}
	payload := map[string]any{"query": query, "commit": commit}
	if len(kinds) != 0 {
		payload["kinds"] = kinds
	}
	input, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	result := []SearchResult{}
	for _, plugin := range plugins {
		if plugin.Context == nil {
			continue
		}
		_, output, err := m.Plugins.RunCommand(ctx, plugin.ID, plugin.Version, plugin.Context.Search, input)
		if err != nil {
			return nil, err
		}
		raw, err := json.Marshal(output["results"])
		if err != nil {
			return nil, err
		}
		var values []SearchResult
		if output["results"] == nil || json.Unmarshal(raw, &values) != nil {
			return nil, errors.New("PLUGIN_CONTEXT_SEARCH_OUTPUT_INVALID")
		}
		for index := range values {
			values[index].Commit = commit
		}
		result = append(result, values...)
	}
	return result, nil
}

func (m *Manager) Read(ctx context.Context, ref, commit string) (Document, error) {
	plugins, err := m.contextPlugins()
	if err != nil {
		return Document{}, err
	}
	input, err := json.Marshal(map[string]string{"ref": ref, "commit": commit})
	if err != nil {
		return Document{}, err
	}
	var last error
	for _, plugin := range plugins {
		if plugin.Context == nil {
			continue
		}
		_, output, err := m.Plugins.RunCommand(ctx, plugin.ID, plugin.Version, plugin.Context.Read, input)
		if err != nil {
			last = err
			continue
		}
		raw, err := json.Marshal(output)
		if err != nil {
			return Document{}, err
		}
		var document Document
		if json.Unmarshal(raw, &document) != nil || document.Ref == "" {
			return Document{}, errors.New("PLUGIN_CONTEXT_READ_OUTPUT_INVALID")
		}
		document.Commit = commit
		return document, nil
	}
	if last != nil {
		return Document{}, last
	}
	return Document{}, errors.New("CONTEXT_READ_FAILED")
}

func (m *Manager) Publish(ctx context.Context, input PublishInput) (string, error) {
	plugins, err := m.contextPlugins()
	if err != nil {
		return "", err
	}
	for _, plugin := range plugins {
		if plugin.Context == nil || !hasKind(plugin.Sources, "knowledge") {
			continue
		}
		payload, err := json.Marshal(input)
		if err != nil {
			return "", err
		}
		_, output, err := m.Plugins.RunCommand(ctx, plugin.ID, plugin.Version, plugin.Context.Publish, payload)
		if err != nil {
			return "", err
		}
		url, _ := output["url"].(string)
		if url == "" {
			return "", errors.New("PLUGIN_CONTEXT_PUBLISH_OUTPUT_INVALID")
		}
		return url, nil
	}
	return "", errors.New("PLUGIN_CONTEXT_PUBLISH_UNAVAILABLE")
}

func (m *Manager) HasSources(pluginID string) bool {
	bindings, err := m.protocolBindings()
	if err != nil {
		return false
	}
	for _, item := range bindings {
		if item.plugin.ID == pluginID {
			return true
		}
	}
	return false
}

// CurrentDescriptor and DescriptorForMessage remain for the capture decoder
// until it reads a descriptor from the selected run.
func (m *Manager) CurrentDescriptor(context.Context) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.lastRaw) == 0 {
		return "", nil
	}
	return base64.StdEncoding.EncodeToString(m.lastRaw), nil
}

func (m *Manager) DescriptorForMessage(ctx context.Context, message string) (string, error) {
	current, err := m.CurrentDescriptor(ctx)
	if err != nil || current == "" || message == "" {
		return "", err
	}
	raw, err := base64.StdEncoding.DecodeString(current)
	if err != nil {
		return "", err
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

func (m *Manager) DecoderContext(ctx context.Context) ([]byte, error) {
	current, err := m.CurrentDescriptor(ctx)
	if err != nil || current == "" {
		return nil, err
	}
	m.mu.Lock()
	commits := make([]string, 0, len(m.commits))
	for key, commit := range m.commits {
		commits = append(commits, key+"@"+commit)
	}
	m.mu.Unlock()
	sort.Strings(commits)
	return json.Marshal(map[string]any{"descriptorBase64": current, "source": map[string]any{"kind": "desc", "reference": strings.Join(commits, ",")}, "complete": true})
}

func (m *Manager) compile(ctx context.Context, plugin extensions.Installed, commit, path string) error {
	if plugin.Descriptor == nil {
		return errors.New("PLUGIN_DESCRIPTOR_UNAVAILABLE")
	}
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(directory, ".desc-")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	if err := temp.Close(); err != nil {
		os.Remove(tempPath)
		return err
	}
	if err := os.Remove(tempPath); err != nil {
		return err
	}
	args := []string{"--commit", commit, "--out", tempPath}
	if _, _, err := m.Plugins.RunDeclared(ctx, plugin.ID, plugin.Version, plugin.Descriptor.Command, args, nil); err != nil {
		os.Remove(tempPath)
		return err
	}
	info, err := os.Stat(tempPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		os.Remove(tempPath)
		return errors.New("PLUGIN_DESCRIPTOR_FILE_INVALID")
	}
	if err := os.Rename(tempPath, path); err != nil {
		os.Remove(tempPath)
		return err
	}
	return nil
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

func (m *Manager) bindings() ([]binding, error) {
	plugins, err := m.Plugins.List()
	if err != nil {
		return nil, err
	}
	result := []binding{}
	for _, plugin := range plugins {
		if !plugin.Enabled || plugin.Problem != "" {
			continue
		}
		for _, source := range plugin.Sources {
			result = append(result, binding{plugin: plugin, source: source})
		}
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].source.ID < result[j].source.ID || result[i].source.ID == result[j].source.ID && result[i].plugin.ID < result[j].plugin.ID
	})
	return result, nil
}

func (m *Manager) protocolBindings() ([]binding, error) {
	values, err := m.bindings()
	if err != nil {
		return nil, err
	}
	result := []binding{}
	for _, item := range values {
		if item.source.Kind == "protocol" {
			result = append(result, item)
		}
	}
	return result, nil
}

func (m *Manager) contextPlugins() ([]extensions.Installed, error) {
	plugins, err := m.Plugins.List()
	if err != nil {
		return nil, err
	}
	result := []extensions.Installed{}
	for _, plugin := range plugins {
		if plugin.Enabled && plugin.Problem == "" && (plugin.Context != nil || plugin.ResolveApp != nil) {
			result = append(result, plugin)
		}
	}
	return result, nil
}

func (m *Manager) descriptorPath(pluginID, commit string) string {
	return filepath.Join(m.Root, pluginID, "descriptors", commit+".desc")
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

func sourceKey(pluginID, sourceID string) string {
	return pluginID + "/" + sourceID
}

func hasKind(sources []extensions.Source, kind string) bool {
	for _, source := range sources {
		if source.Kind == kind {
			return true
		}
	}
	return false
}

var commitPattern = regexp.MustCompile(`^(?:[0-9a-f]{4,64}|master)$`)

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
