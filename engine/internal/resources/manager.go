package resources

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"

	"github.com/vilox-io/vilox/engine/contracts"
)

type Manager struct {
	Root    string
	Catalog CatalogReader
	Builds  BuildResolver
	cache   *gitCache
	mutex   sync.Mutex
}

type diskState struct {
	Mounts []Mount `json:"mounts"`
}

func New(root string, catalog CatalogReader, builds BuildResolver) *Manager {
	if root != "" {
		root = filepath.Clean(root)
	}
	return &Manager{
		Root:    root,
		Catalog: catalog,
		Builds:  builds,
		cache:   &gitCache{root: filepath.Join(root, "git")},
	}
}

func (manager *Manager) Mount(ctx context.Context, workspace string, binding contracts.ResourceBinding) (Mount, error) {
	if err := manager.validate(workspace); err != nil {
		return Mount{}, err
	}
	if manager.Catalog == nil {
		return Mount{}, errors.New("RESOURCE_CATALOG_NOT_CONFIGURED")
	}
	if binding.Input == "" {
		return Mount{}, errors.New("RESOURCE_INPUT_REQUIRED")
	}
	if binding.EntryRef.Kind != "resource" {
		return Mount{}, errors.New("RESOURCE_ENTRY_KIND_INVALID")
	}
	catalog, err := manager.Catalog.Read(ctx, binding.EntryRef.SourceID)
	if err != nil {
		return Mount{}, err
	}
	if binding.EntryRef.SourceID != catalog.SourceID {
		return Mount{}, errors.New("RESOURCE_CATALOG_SOURCE_MISMATCH")
	}
	var reference Reference
	found := false
	for _, candidate := range catalog.Entries {
		if candidate.ID == binding.EntryRef.EntryID {
			reference = candidate
			found = true
			break
		}
	}
	if !found {
		return Mount{}, errors.New("RESOURCE_NOT_FOUND")
	}
	catalogRevision := catalog.Revision
	if reference.Revision != "" {
		catalogRevision = reference.Revision
	}
	if binding.EntryRef.Revision == "" {
		binding.EntryRef.Revision = catalogRevision
	} else if binding.EntryRef.Revision != catalogRevision {
		return Mount{}, errors.New("RESOURCE_CATALOG_REVISION_MISMATCH")
	}
	if reference.hasInlineContent() {
		reference.DefaultVersionPolicy = VersionFixed
		binding.VersionPolicy = VersionFixed
		binding.ResolvedRevision = inlineRevision(reference.Content)
		if err := manager.materializeInline(workspace, reference); err != nil {
			return Mount{}, err
		}
	} else {
		if binding.VersionPolicy == "" {
			binding.VersionPolicy = reference.DefaultVersionPolicy
		}
		switch binding.VersionPolicy {
		case VersionFixed:
			if binding.ResolvedRevision == "" {
				return Mount{}, errors.New("RESOURCE_FIXED_REVISION_REQUIRED")
			}
			revision, err := manager.cache.resolveFixed(ctx, reference.ID, reference.Repository, binding.ResolvedRevision)
			if err != nil {
				return Mount{}, err
			}
			binding.ResolvedRevision = revision
		case VersionTrackBranch:
			revision, err := manager.cache.resolveTrack(ctx, reference.ID, reference.Repository, reference.Directory)
			if err != nil {
				return Mount{}, err
			}
			binding.ResolvedRevision = revision
		case VersionFollowBuild:
			binding.ResolvedRevision = ""
		default:
			return Mount{}, errors.New("RESOURCE_VERSION_POLICY_INVALID")
		}
	}
	mount := Mount{Binding: binding, Reference: reference}
	if err := manager.updateMounts(workspace, func(mounts []Mount) ([]Mount, error) {
		for index := range mounts {
			if mounts[index].Binding.Input == binding.Input {
				mounts[index] = mount
				return mounts, nil
			}
		}
		return append(mounts, mount), nil
	}); err != nil {
		return Mount{}, err
	}
	return mount, nil
}

func (manager *Manager) Bindings(workspace string) ([]contracts.ResourceBinding, error) {
	if err := manager.validate(workspace); err != nil {
		return nil, err
	}
	mounts, err := manager.readMounts(workspace)
	if err != nil {
		return nil, err
	}
	bindings := make([]contracts.ResourceBinding, 0, len(mounts))
	for _, mount := range mounts {
		bindings = append(bindings, mount.Binding)
	}
	return bindings, nil
}

func (manager *Manager) Sources(workspace string) ([]Source, error) {
	if err := manager.validate(workspace); err != nil {
		return nil, err
	}
	mounts, err := manager.readMounts(workspace)
	if err != nil {
		return nil, err
	}
	sources := make([]Source, 0, len(mounts))
	for _, mount := range mounts {
		sources = append(sources, Source{
			ID:            mount.Reference.ID,
			Kind:          mount.Reference.Kind,
			Name:          mount.Reference.Name,
			Repository:    mount.Reference.Repository,
			Directory:     mount.Reference.Directory,
			Revision:      mount.Binding.ResolvedRevision,
			VersionPolicy: mount.Binding.VersionPolicy,
			Mounted:       true,
		})
	}
	sort.Slice(sources, func(i, j int) bool { return sources[i].ID < sources[j].ID })
	return sources, nil
}

func (manager *Manager) ResolveBuild(ctx context.Context, workspace string, input BuildInput, resolved *BuildResolution) (map[string]string, error) {
	if err := manager.validate(workspace); err != nil {
		return nil, err
	}
	if err := validateBuildInput(input); err != nil {
		return nil, err
	}
	input.Workspace = workspace
	lock, err := manager.lock(workspace)
	if err != nil {
		return nil, err
	}
	defer unlock(lock)
	mounts, err := manager.readMountsUnlocked(workspace)
	if err != nil {
		return nil, err
	}
	follow := []int{}
	for index := range mounts {
		if mounts[index].Binding.VersionPolicy == VersionFollowBuild && (hasBuildInput(input) || mounts[index].Binding.ResolvedRevision == "") {
			follow = append(follow, index)
		}
	}
	if len(follow) > 0 {
		if !hasBuildInput(input) {
			return nil, errors.New("BUILD_INPUT_REQUIRED")
		}
		if resolved == nil {
			if manager.Builds == nil {
				return nil, errors.New("BUILD_RESOLVER_NOT_CONFIGURED")
			}
			value, err := manager.Builds.ResolveBuildSources(ctx, input)
			if err != nil {
				return nil, err
			}
			resolved = &value
		}
		for _, index := range follow {
			id := mounts[index].Binding.EntryRef.EntryID
			if resolved.Fallback[id] {
				return nil, fmt.Errorf("BUILD_REVISION_FALLBACK: %s", id)
			}
			revision := resolved.Commits[id]
			if revision == "" {
				return nil, fmt.Errorf("BUILD_REVISION_NOT_FOUND: %s", id)
			}
			if !resourceCommitPattern.MatchString(revision) {
				return nil, fmt.Errorf("BUILD_REVISION_INVALID: %s", id)
			}
			mounts[index].Binding.ResolvedRevision = revision
		}
		if err := manager.writeMountsUnlocked(workspace, mounts); err != nil {
			return nil, err
		}
	}
	revisions := map[string]string{}
	for _, mount := range mounts {
		if mount.Binding.ResolvedRevision == "" {
			continue
		}
		id := mount.Binding.EntryRef.EntryID
		if previous := revisions[id]; previous != "" && previous != mount.Binding.ResolvedRevision {
			return nil, fmt.Errorf("RESOURCE_REVISION_CONFLICT: %s", id)
		}
		revisions[id] = mount.Binding.ResolvedRevision
	}
	return revisions, nil
}

func (manager *Manager) Read(ctx context.Context, workspace, input, revision, path string) (Content, error) {
	mount, err := manager.mountByInput(workspace, input)
	if err != nil {
		return Content{}, err
	}
	resolved, err := resolveReadRevision(mount, revision)
	if err != nil {
		return Content{}, err
	}
	resourcePath := mount.Reference.contentPath(path)
	if resourcePath == "" {
		return Content{}, errors.New("RESOURCE_PATH_INVALID")
	}
	body, err := manager.readMounted(ctx, workspace, mount, resolved, resourcePath)
	if err != nil {
		return Content{}, err
	}
	return Content{Source: mount.Reference.ID, Revision: resolved, Path: resourcePath, Body: body}, nil
}

func (manager *Manager) ReadSource(ctx context.Context, workspace, sourceID, revision, path string) (Content, error) {
	mount, resolved, err := manager.mountBySource(workspace, sourceID, revision)
	if err != nil {
		return Content{}, err
	}
	resourcePath := mount.Reference.contentPath(path)
	if resourcePath == "" {
		return Content{}, errors.New("RESOURCE_PATH_INVALID")
	}
	body, err := manager.readMounted(ctx, workspace, mount, resolved, resourcePath)
	if err != nil {
		return Content{}, err
	}
	return Content{Source: mount.Reference.ID, Revision: resolved, Path: resourcePath, Body: body}, nil
}

func (manager *Manager) Checkout(ctx context.Context, workspace, input string) (Checkout, error) {
	mount, err := manager.mountByInput(workspace, input)
	if err != nil {
		return Checkout{}, err
	}
	resolved, err := resolveReadRevision(mount, "")
	if err != nil {
		return Checkout{}, err
	}
	if mount.Reference.hasInlineContent() {
		root := manager.resourceDirectory(workspace, mount.Reference.ID)
		info, err := os.Stat(root)
		if err != nil || !info.IsDir() {
			return Checkout{}, errors.New("RESOURCE_CHECKOUT_PATH_UNAVAILABLE")
		}
		return Checkout{Source: mount.Reference.ID, Revision: resolved, Path: root, Root: root}, nil
	}
	root, err := manager.cache.checkout(ctx, mount.Reference.ID, mount.Reference.Repository, resolved)
	if err != nil {
		return Checkout{}, err
	}
	checkoutRoot := root
	if mount.Reference.Directory != "" {
		root = filepath.Join(root, filepath.FromSlash(mount.Reference.Directory))
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return Checkout{}, errors.New("RESOURCE_CHECKOUT_PATH_UNAVAILABLE")
	}
	checkoutRoot, err = filepath.EvalSymlinks(checkoutRoot)
	if err != nil {
		return Checkout{}, errors.New("RESOURCE_CHECKOUT_PATH_UNAVAILABLE")
	}
	target, err := filepath.EvalSymlinks(root)
	if err != nil {
		return Checkout{}, errors.New("RESOURCE_CHECKOUT_PATH_UNAVAILABLE")
	}
	relative, err := filepath.Rel(checkoutRoot, target)
	if err != nil || relative == ".." || filepath.IsAbs(relative) || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return Checkout{}, errors.New("RESOURCE_CHECKOUT_PATH_ESCAPES_ROOT")
	}
	return Checkout{Source: mount.Reference.ID, Revision: resolved, Path: target, Root: checkoutRoot}, nil
}

func (manager *Manager) mountByInput(workspace, input string) (Mount, error) {
	if err := manager.validate(workspace); err != nil {
		return Mount{}, err
	}
	mounts, err := manager.readMounts(workspace)
	if err != nil {
		return Mount{}, err
	}
	for _, mount := range mounts {
		if mount.Binding.Input == input {
			return mount, nil
		}
	}
	return Mount{}, errors.New("RESOURCE_MOUNT_NOT_FOUND")
}

func (manager *Manager) mountBySource(workspace, sourceID, revision string) (Mount, string, error) {
	if err := manager.validate(workspace); err != nil {
		return Mount{}, "", err
	}
	mounts, err := manager.readMounts(workspace)
	if err != nil {
		return Mount{}, "", err
	}
	var selected *Mount
	resolved := revision
	for index := range mounts {
		if mounts[index].Reference.ID != sourceID {
			continue
		}
		candidate, err := resolveReadRevision(mounts[index], revision)
		if err != nil {
			return Mount{}, "", err
		}
		if resolved == "" {
			resolved = candidate
		} else if resolved != candidate {
			return Mount{}, "", fmt.Errorf("RESOURCE_REVISION_CONFLICT: %s", sourceID)
		}
		if selected == nil {
			selected = &mounts[index]
		}
	}
	if selected == nil {
		return Mount{}, "", errors.New("RESOURCE_SOURCE_NOT_MOUNTED")
	}
	return *selected, resolved, nil
}

func resolveReadRevision(mount Mount, revision string) (string, error) {
	if revision == "" {
		revision = mount.Binding.ResolvedRevision
	}
	if mount.Reference.hasInlineContent() {
		if revision != mount.Binding.ResolvedRevision {
			return "", errors.New("RESOURCE_REVISION_MISMATCH")
		}
		if !strings.HasPrefix(revision, "sha256:") || len(revision) != len("sha256:")+64 {
			return "", errors.New("RESOURCE_REVISION_INVALID")
		}
		return revision, nil
	}
	if !resourceCommitPattern.MatchString(revision) {
		if mount.Binding.VersionPolicy == VersionFollowBuild {
			return "", errors.New("RESOURCE_REVISION_UNRESOLVED")
		}
		return "", errors.New("RESOURCE_REVISION_INVALID")
	}
	return revision, nil
}

func (manager *Manager) readMounted(ctx context.Context, workspace string, mount Mount, revision, path string) (string, error) {
	if !mount.Reference.hasInlineContent() {
		return manager.cache.read(ctx, mount.Reference.ID, mount.Reference.Repository, revision, path)
	}
	body, err := os.ReadFile(filepath.Join(manager.resourceDirectory(workspace, mount.Reference.ID), filepath.FromSlash(path)))
	if err != nil {
		return "", fmt.Errorf("RESOURCE_CONTENT_UNAVAILABLE: %w", err)
	}
	return string(body), nil
}

func hasBuildInput(input BuildInput) bool {
	return input.Platform != "" || input.Source != "" || input.Build != "" || input.Commit != ""
}

func (manager *Manager) validate(workspace string) error {
	if manager.Root == "" {
		return errors.New("RESOURCE_ROOT_REQUIRED")
	}
	if !workspaceIDPattern.MatchString(workspace) {
		return errors.New("WORKSPACE_ID_INVALID")
	}
	return nil
}

func (manager *Manager) updateMounts(workspace string, update func([]Mount) ([]Mount, error)) error {
	lock, err := manager.lock(workspace)
	if err != nil {
		return err
	}
	defer unlock(lock)
	mounts, err := manager.readMountsUnlocked(workspace)
	if err != nil {
		return err
	}
	mounts, err = update(mounts)
	if err != nil {
		return err
	}
	sort.Slice(mounts, func(i, j int) bool { return mounts[i].Binding.Input < mounts[j].Binding.Input })
	return manager.writeMountsUnlocked(workspace, mounts)
}

func (manager *Manager) readMounts(workspace string) ([]Mount, error) {
	manager.mutex.Lock()
	defer manager.mutex.Unlock()
	return manager.readMountsUnlocked(workspace)
}

func (manager *Manager) readMountsUnlocked(workspace string) ([]Mount, error) {
	path, err := manager.statePath(workspace)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return []Mount{}, nil
	}
	if err != nil {
		return nil, err
	}
	var state diskState
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&state); err != nil {
		return nil, errors.New("RESOURCE_STATE_INVALID")
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, errors.New("RESOURCE_STATE_INVALID")
	}
	if state.Mounts == nil {
		state.Mounts = []Mount{}
	}
	return state.Mounts, nil
}

func (manager *Manager) writeMountsUnlocked(workspace string, mounts []Mount) error {
	path, err := manager.statePath(workspace)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(diskState{Mounts: mounts}, "", "  ")
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".mounts-")
	if err != nil {
		return err
	}
	temp := file.Name()
	defer os.Remove(temp)
	if _, err = file.Write(raw); err == nil {
		err = file.Sync()
	}
	err = errors.Join(err, file.Close())
	if err != nil {
		return err
	}
	if err = os.Chmod(temp, 0o600); err != nil {
		return err
	}
	return os.Rename(temp, path)
}

func (manager *Manager) lock(workspace string) (*os.File, error) {
	path, err := manager.statePath(workspace)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

func unlock(file *os.File) {
	_ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
	_ = file.Close()
}

func (manager *Manager) statePath(workspace string) (string, error) {
	if !workspaceIDPattern.MatchString(workspace) {
		return "", errors.New("WORKSPACE_ID_INVALID")
	}
	return filepath.Join(manager.Root, "workspaces", workspace, "resources.json"), nil
}
