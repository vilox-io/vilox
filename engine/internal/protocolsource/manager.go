// Package protocolsource owns the machine-wide bare clones and compiled
// protobuf descriptor sets contributed by CLI plugins.
package protocolsource

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/extensions"
	"dev.vilox/engine/internal/netplane/bilibili"
	"dev.vilox/engine/internal/protodescriptor"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
)

type Manager struct {
	Root    string
	Plugins extensions.Manager

	mu          sync.Mutex
	runMu       sync.Mutex
	updating    map[string]bool
	failures    map[string]contracts.ProtocolSourceError
	mergedKey   string
	mergedValue Current

	messageCache map[string]string
}

type Current struct {
	Base64  string
	SHA256  string
	Commits map[string]string
	Sources []contracts.ProtocolSource
	raw     []byte
}

type selection struct {
	Branch     string `json:"branch"`
	Commit     string `json:"commit"`
	CompiledAt string `json:"compiledAt"`
}

type source struct {
	plugin extensions.Installed
	def    extensions.DescriptorSource
}

func New(root string, plugins extensions.Manager) *Manager {
	return &Manager{Root: root, Plugins: plugins, updating: map[string]bool{}, failures: map[string]contracts.ProtocolSourceError{}, messageCache: map[string]string{}}
}

func NewForUser(plugins extensions.Manager) (*Manager, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	return New(filepath.Join(home, ".vilox"), plugins), nil
}

func (m *Manager) List() ([]contracts.ProtocolSource, error) {
	sources, err := m.sources()
	if err != nil {
		return nil, err
	}
	result := make([]contracts.ProtocolSource, 0, len(sources))
	for _, item := range sources {
		result = append(result, m.inspect(item))
	}
	return result, nil
}

func (m *Manager) HasSources(pluginID string) bool {
	sources, err := m.sources()
	if err != nil {
		return false
	}
	for _, item := range sources {
		if item.plugin.ID == pluginID {
			return true
		}
	}
	return false
}

func (m *Manager) Update(ctx context.Context, sourceID, branch string) (contracts.ProtocolSource, error) {
	item, err := m.source(sourceID)
	if err != nil {
		return contracts.ProtocolSource{}, err
	}
	if branch == "" {
		branch = item.def.DefaultBranch
	}
	if !validBranch(branch) {
		return contracts.ProtocolSource{}, errors.New("PROTOCOL_SOURCE_BRANCH_INVALID")
	}

	m.runMu.Lock()
	defer m.runMu.Unlock()
	key := m.sourceKey(item)
	m.mu.Lock()
	m.updating[key] = true
	delete(m.failures, key)
	m.mu.Unlock()

	if err := m.prepare(ctx, item); err != nil {
		m.recordFailure(key, protocolError(err))
		return m.finish(item, key), nil
	}
	commit, err := m.resolve(ctx, item, branch)
	if err != nil {
		m.recordFailure(key, protocolError(err))
		return m.finish(item, key), nil
	}
	data, err := m.compile(ctx, item, commit)
	if err != nil {
		m.recordFailure(key, protocolError(err))
		return m.finish(item, key), nil
	}
	if err := writeAtomic(m.descriptorPath(item, commit), data); err != nil {
		m.recordFailure(key, protocolError(err))
		return m.finish(item, key), nil
	}
	value := selection{Branch: branch, Commit: commit, CompiledAt: time.Now().UTC().Format(time.RFC3339Nano)}
	raw, err := json.MarshalIndent(value, "", "  ")
	if err == nil {
		err = writeAtomic(m.selectionPath(item), append(raw, '\n'))
	}
	if err != nil {
		m.recordFailure(key, protocolError(err))
		return m.finish(item, key), nil
	}
	m.mu.Lock()
	m.mergedKey = ""
	m.mergedValue = Current{}
	m.messageCache = map[string]string{}
	m.mu.Unlock()
	return m.finish(item, key), nil
}

func (m *Manager) CurrentDescriptor(ctx context.Context) (string, error) {
	current, err := m.Current(ctx)
	if err != nil {
		return "", err
	}
	return current.Base64, nil
}

func (m *Manager) DescriptorForMessage(ctx context.Context, message string) (string, error) {
	current, err := m.Current(ctx)
	if err != nil || current.Base64 == "" {
		return "", err
	}
	m.mu.Lock()
	key := m.mergedKey + "\x00" + message
	if cached, ok := m.messageCache[key]; ok {
		m.mu.Unlock()
		return cached, nil
	}
	m.mu.Unlock()
	var set descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(current.raw, &set); err != nil {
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
	value := base64.StdEncoding.EncodeToString(data)
	m.mu.Lock()
	m.messageCache[key] = value
	m.mu.Unlock()
	return value, nil
}

func (m *Manager) Current(ctx context.Context) (Current, error) {
	if err := ctx.Err(); err != nil {
		return Current{}, err
	}
	sources, err := m.sources()
	if err != nil {
		return Current{}, err
	}
	type ready struct {
		source
		value selection
		desc  string
		info  fs.FileInfo
	}
	values := []ready{}
	for _, item := range sources {
		value, err := readSelection(m.selectionPath(item))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return Current{}, err
		}
		desc := m.descriptorPath(item, value.Commit)
		info, err := os.Stat(desc)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return Current{}, err
		}
		values = append(values, ready{source: item, value: value, desc: desc, info: info})
	}
	sort.Slice(values, func(i, j int) bool {
		return values[i].def.ID < values[j].def.ID || values[i].def.ID == values[j].def.ID && values[i].plugin.ID < values[j].plugin.ID
	})
	var key strings.Builder
	for _, item := range values {
		fmt.Fprintf(&key, "%s/%s@%s:%d:%d\x00", item.plugin.ID, item.def.ID, item.value.Commit, item.info.Size(), item.info.ModTime().UnixNano())
	}
	m.mu.Lock()
	if m.mergedKey != "" && m.mergedKey == key.String() {
		cached := Current{Base64: m.mergedValue.Base64, SHA256: m.mergedValue.SHA256, Commits: cloneMap(m.mergedValue.Commits), Sources: append([]contracts.ProtocolSource{}, m.mergedValue.Sources...), raw: append([]byte(nil), m.mergedValue.raw...)}
		m.mu.Unlock()
		return cached, nil
	}
	m.mu.Unlock()

	set := &descriptorpb.FileDescriptorSet{}
	byName := map[string]*descriptorpb.FileDescriptorProto{}
	commits := map[string]string{}
	reported := []contracts.ProtocolSource{}
	for _, item := range values {
		raw, err := os.ReadFile(item.desc)
		if err != nil {
			return Current{}, err
		}
		var part descriptorpb.FileDescriptorSet
		if err := proto.Unmarshal(raw, &part); err != nil {
			return Current{}, fmt.Errorf("PROTOCOL_DESCRIPTOR_INVALID: %s", item.desc)
		}
		for _, file := range part.File {
			name := file.GetName()
			if previous := byName[name]; previous != nil {
				if !proto.Equal(previous, file) {
					return Current{}, fmt.Errorf("PROTOCOL_DESCRIPTOR_CONFLICT: %s", name)
				}
				continue
			}
			byName[name] = file
			set.File = append(set.File, file)
		}
		commits[item.def.ID] = item.value.Commit
		description := contracts.ProtocolSource{SourceID: item.def.ID, PluginID: item.plugin.ID, Name: item.def.Name, Repository: item.def.Repository,
			Branch: item.value.Branch, Commit: item.value.Commit, CompiledAt: item.value.CompiledAt, Branches: []string{}, State: "ready"}
		reported = append(reported, description)
	}
	if len(set.File) == 0 {
		return Current{Commits: map[string]string{}, Sources: []contracts.ProtocolSource{}}, nil
	}
	sort.Slice(set.File, func(i, j int) bool { return set.File[i].GetName() < set.File[j].GetName() })
	raw, err := proto.MarshalOptions{Deterministic: true}.Marshal(set)
	if err != nil {
		return Current{}, err
	}
	if _, err := protodescriptor.Parse(raw); err != nil {
		return Current{}, fmt.Errorf("PROTOCOL_DESCRIPTOR_INVALID: %s", err)
	}
	sum := sha256.Sum256(raw)
	current := Current{Base64: base64.StdEncoding.EncodeToString(raw), SHA256: hex.EncodeToString(sum[:]), Commits: commits, Sources: reported, raw: append([]byte(nil), raw...)}
	m.mu.Lock()
	m.mergedKey = key.String()
	m.mergedValue = Current{Base64: current.Base64, SHA256: current.SHA256, Commits: cloneMap(current.Commits), Sources: append([]contracts.ProtocolSource{}, current.Sources...), raw: append([]byte(nil), raw...)}
	m.messageCache = map[string]string{}
	m.mu.Unlock()
	return current, nil
}

func (m *Manager) Commits() map[string]string {
	current, err := m.Current(context.Background())
	if err != nil {
		return map[string]string{}
	}
	return cloneMap(current.Commits)
}

func (m *Manager) DecoderContext(ctx context.Context) ([]byte, error) {
	current, err := m.Current(ctx)
	if err != nil || current.Base64 == "" {
		return nil, err
	}
	references := make([]string, 0, len(current.Sources))
	for _, item := range current.Sources {
		references = append(references, item.SourceID+"@"+item.Commit)
	}
	sort.Strings(references)
	source := map[string]any{"kind": "desc", "reference": strings.Join(references, ","), "sha256": current.SHA256}
	if len(current.Sources) == 1 {
		source["commit"] = current.Sources[0].Commit
		source["endpoint"] = current.Sources[0].Repository
	}
	return json.Marshal(map[string]any{"descriptorBase64": current.Base64, "source": source, "complete": true})
}

func (m *Manager) sources() ([]source, error) {
	plugins, err := m.Plugins.List()
	if err != nil {
		return nil, err
	}
	result := []source{}
	for _, plugin := range plugins {
		if plugin.Problem != "" {
			continue
		}
		for _, item := range plugin.DescriptorSources {
			result = append(result, source{plugin: plugin, def: item})
		}
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].def.ID < result[j].def.ID || result[i].def.ID == result[j].def.ID && result[i].plugin.ID < result[j].plugin.ID
	})
	return result, nil
}

func (m *Manager) source(sourceID string) (source, error) {
	sources, err := m.sources()
	if err != nil {
		return source{}, err
	}
	var found *source
	for index := range sources {
		if sources[index].def.ID != sourceID {
			continue
		}
		if found != nil {
			return source{}, errors.New("PROTOCOL_SOURCE_AMBIGUOUS")
		}
		found = &sources[index]
	}
	if found == nil {
		return source{}, errors.New("PROTOCOL_SOURCE_NOT_FOUND")
	}
	return *found, nil
}

func (m *Manager) inspect(item source) contracts.ProtocolSource {
	key := m.sourceKey(item)
	m.mu.Lock()
	updating := m.updating[key]
	failure, failed := m.failures[key]
	m.mu.Unlock()
	result := contracts.ProtocolSource{SourceID: item.def.ID, PluginID: item.plugin.ID, Name: item.def.Name, Repository: item.def.Repository,
		Branches: branches(context.Background(), m.repositoryPath(item)), State: "missing"}
	if updating {
		result.State = "updating"
		return result
	}
	value, err := readSelection(m.selectionPath(item))
	if err == nil {
		result.Branch, result.Commit, result.CompiledAt = value.Branch, value.Commit, value.CompiledAt
		if info, statErr := os.Stat(m.descriptorPath(item, value.Commit)); statErr == nil && !info.IsDir() {
			result.State = "ready"
		} else {
			result.State = "failed"
			result.Error = contracts.ProtocolSourceError{Message: "descriptor file is missing"}
		}
	}
	if failed {
		result.State = "failed"
		result.Error = failure
	}
	return result
}

func (m *Manager) prepare(ctx context.Context, item source) error {
	directory := m.pluginDirectory(item)
	if err := os.MkdirAll(filepath.Join(directory, "descriptors"), 0o700); err != nil {
		return err
	}
	repository := m.repositoryPath(item)
	if _, err := os.Stat(repository); errors.Is(err, fs.ErrNotExist) {
		if err = gitClone(ctx, item.def.Repository, repository); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	return gitFetch(ctx, repository)
}

func (m *Manager) resolve(ctx context.Context, item source, branch string) (string, error) {
	out, err := gitOutput(ctx, m.repositoryPath(item), "rev-parse", "--verify", "--end-of-options", "refs/heads/"+branch+"^{commit}")
	if err != nil {
		return "", errors.New("PROTOCOL_SOURCE_BRANCH_UNAVAILABLE")
	}
	commit := strings.TrimSpace(string(out))
	if len(commit) != 40 && len(commit) != 64 {
		return "", errors.New("PROTOCOL_SOURCE_COMMIT_INVALID")
	}
	if _, err := hex.DecodeString(commit); err != nil {
		return "", errors.New("PROTOCOL_SOURCE_COMMIT_INVALID")
	}
	return commit, nil
}

func (m *Manager) compile(ctx context.Context, item source, commit string) ([]byte, error) {
	paths, err := tree(ctx, m.repositoryPath(item), commit, item.def.Directory)
	if err != nil {
		return nil, err
	}
	roots := []string{}
	for _, name := range paths {
		if strings.HasSuffix(name, ".proto") {
			roots = append(roots, name)
		}
	}
	if len(roots) == 0 {
		return nil, errors.New("PROTOCOL_SOURCE_NO_PROTOS")
	}
	includes := map[string]string{}
	thirdParty, err := tree(ctx, m.repositoryPath(item), commit, "third_party")
	if err != nil {
		return nil, err
	}
	for _, name := range thirdParty {
		if !strings.HasSuffix(name, ".proto") {
			continue
		}
		raw, err := gitOutput(ctx, m.repositoryPath(item), "show", commit+":"+name)
		if err != nil {
			return nil, err
		}
		includes[strings.TrimPrefix(name, "third_party/")] = string(raw)
	}
	bundle, err := bilibili.CompileBapis(ctx, bilibili.BapisInput{Repository: m.repositoryPath(item), Reference: commit, Roots: roots, Includes: includes})
	if err != nil {
		return nil, err
	}
	return bundle.Descriptor, nil
}

func (m *Manager) pluginDirectory(item source) string {
	return filepath.Join(m.Root, item.plugin.ID)
}

func (m *Manager) repositoryPath(item source) string {
	return filepath.Join(m.pluginDirectory(item), item.def.ID+".git")
}

func (m *Manager) selectionPath(item source) string {
	return filepath.Join(m.pluginDirectory(item), item.def.ID+".json")
}

func (m *Manager) descriptorPath(item source, commit string) string {
	return filepath.Join(m.pluginDirectory(item), "descriptors", commit+".desc")
}

func (m *Manager) sourceKey(item source) string {
	return item.plugin.ID + "/" + item.def.ID
}

func (m *Manager) recordFailure(key string, value contracts.ProtocolSourceError) {
	m.mu.Lock()
	m.failures[key] = value
	m.mergedKey = ""
	m.mergedValue = Current{}
	m.messageCache = map[string]string{}
	m.mu.Unlock()
}

func (m *Manager) finish(item source, key string) contracts.ProtocolSource {
	m.mu.Lock()
	delete(m.updating, key)
	m.mu.Unlock()
	return m.inspect(item)
}

func readSelection(name string) (selection, error) {
	var value selection
	raw, err := os.ReadFile(name)
	if err != nil {
		return value, err
	}
	err = json.Unmarshal(raw, &value)
	return value, err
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

func branches(ctx context.Context, repository string) []string {
	out, err := gitOutput(ctx, repository, "for-each-ref", "--format=%(refname:short)", "refs/heads")
	if err != nil {
		return []string{}
	}
	result := []string{}
	for _, line := range strings.Split(string(out), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			result = append(result, line)
		}
	}
	sort.Strings(result)
	return result
}

func tree(ctx context.Context, repository, commit, directory string) ([]string, error) {
	out, err := gitOutput(ctx, repository, "ls-tree", "-r", "-z", "--name-only", commit, "--", directory)
	if err != nil {
		if strings.Contains(err.Error(), "Not a valid object name") || strings.Contains(err.Error(), "pathspec") {
			return []string{}, nil
		}
		return nil, err
	}
	result := []string{}
	for _, name := range strings.Split(string(out), "\x00") {
		if name != "" && path.Clean(name) == name {
			result = append(result, name)
		}
	}
	sort.Strings(result)
	return result, nil
}

func gitClone(ctx context.Context, repository, directory string) error {
	command := exec.CommandContext(ctx, "git", "clone", "--bare", "--quiet", "--", repository, directory)
	var stderr bytes.Buffer
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		return fmt.Errorf("PROTOCOL_SOURCE_CLONE_FAILED: %s", strings.TrimSpace(stderr.String()))
	}
	return nil
}

func gitFetch(ctx context.Context, repository string) error {
	return gitRun(ctx, repository, "fetch", "--quiet", "origin", "+refs/heads/*:refs/heads/*")
}

func gitRun(ctx context.Context, repository string, args ...string) error {
	_, err := gitOutput(ctx, repository, args...)
	return err
}

func gitOutput(ctx context.Context, repository string, args ...string) ([]byte, error) {
	command := exec.CommandContext(ctx, "git", append([]string{"-C", repository}, args...)...)
	var stderr bytes.Buffer
	command.Stderr = &stderr
	out, err := command.Output()
	if err != nil {
		message := strings.TrimSpace(stderr.String())
		if message == "" {
			message = err.Error()
		}
		return nil, errors.New(message)
	}
	return out, nil
}

func validBranch(value string) bool {
	return value != "" && !strings.HasPrefix(value, "-") && !strings.ContainsAny(value, " ~^:?*[\\\x00") && !strings.Contains(value, "..") && !strings.HasSuffix(value, "/") && !strings.HasSuffix(value, ".lock")
}

var protocolPosition = regexp.MustCompile(`([^\s:]+\.proto):(\d+):(\d+):\s*(.+)`)

func protocolError(err error) contracts.ProtocolSourceError {
	message := err.Error()
	line := int64(0)
	file := ""
	if match := protocolPosition.FindStringSubmatch(message); match != nil {
		file = match[1]
		line, _ = strconv.ParseInt(match[2], 10, 64)
		message = strings.TrimSpace(match[4])
	}
	return contracts.ProtocolSourceError{File: file, Line: line, Message: message}
}

func cloneMap(source map[string]string) map[string]string {
	result := make(map[string]string, len(source))
	for key, value := range source {
		result[key] = value
	}
	return result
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
