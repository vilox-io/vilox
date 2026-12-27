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
	"syscall"

	"github.com/vilox-io/vilox/engine/contracts"
)

type Manager struct {
	Root    string
	Catalog CatalogReader
	Builds  BuildResolver
	cache   *gitCache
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
	preview, err := manager.PreviewMount(ctx, workspace, binding)
	if err != nil {
		return Mount{}, err
	}
	mount, err := manager.PrepareMount(ctx, preview)
	if err != nil {
		return Mount{}, err
	}
	if err := manager.ApplyBindings(workspace, []Mount{mount}, nil, nil); err != nil {
		return Mount{}, err
	}
	return mount, nil
}

func (manager *Manager) PreviewMount(ctx context.Context, workspace string, binding contracts.ResourceBinding) (Mount, error) {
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
	catalog, err := manager.Catalog.Read(ctx, workspace, binding.EntryRef.SourceID)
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
	if binding.EntryRef.Version != "" && binding.EntryRef.Version != reference.Version {
		return Mount{}, errors.New("RESOURCE_CATALOG_VERSION_MISMATCH")
	}
	binding.EntryRef.Version = reference.Version
	if reference.hasInlineContent() {
		reference.DefaultVersionPolicy = VersionFixed
		binding.VersionPolicy = VersionFixed
		_, body, err := inlineFile(reference.Content)
		if err != nil {
			return Mount{}, err
		}
		binding.ResolvedRevision = inlineRevision(body)
	} else {
		if binding.VersionPolicy == "" {
			binding.VersionPolicy = reference.DefaultVersionPolicy
		}
		switch binding.VersionPolicy {
		case VersionFixed:
			if binding.ResolvedRevision == "" {
				return Mount{}, errors.New("RESOURCE_FIXED_REVISION_REQUIRED")
			}
			if !resourceCommitPattern.MatchString(binding.ResolvedRevision) {
				return Mount{}, errors.New("RESOURCE_FIXED_REVISION_INVALID")
			}
		case VersionTrackBranch, VersionFollowBuild:
			binding.ResolvedRevision = ""
		default:
			return Mount{}, errors.New("RESOURCE_VERSION_POLICY_INVALID")
		}
	}
	return Mount{Binding: binding, Reference: reference}, nil
}

func (manager *Manager) PrepareMount(ctx context.Context, mount Mount) (Mount, error) {
	if mount.Reference.hasInlineContent() {
		return mount, nil
	}
	switch mount.Binding.VersionPolicy {
	case VersionFixed:
		revision, err := manager.cache.resolveFixed(ctx, gitRemoteKey(mount.Reference.Repository), mount.Reference.Repository, mount.Binding.ResolvedRevision)
		if err != nil {
			return Mount{}, err
		}
		mount.Binding.ResolvedRevision = revision
	case VersionTrackBranch:
		revision, err := manager.cache.resolveTrack(ctx, mount.Reference)
		if err != nil {
			return Mount{}, err
		}
		mount.Binding.ResolvedRevision = revision
	case VersionFollowBuild:
		mount.Binding.ResolvedRevision = ""
	default:
		return Mount{}, errors.New("RESOURCE_VERSION_POLICY_INVALID")
	}
	return mount, nil
}

// The final workspace inputs include aliases retained across upgrades and
// exclude inputs pruned by a plugin manifest. Mount alone is incremental.
func (manager *Manager) ApplyBindings(workspace string, mounts []Mount, selected map[string]bool, commit func() error) error {
	if err := manager.validate(workspace); err != nil {
		return err
	}
	lock, err := manager.lock(workspace)
	if err != nil {
		return err
	}
	defer unlock(lock)
	previous, err := manager.readMountsUnlocked(workspace)
	if err != nil {
		return err
	}
	next := make([]Mount, 0, len(previous)+len(mounts))
	for _, mount := range previous {
		if selected == nil || selected[mount.Binding.Input] {
			next = append(next, mount)
		}
	}
	if len(mounts) == 0 && len(next) == len(previous) && commit != nil {
		return commit()
	}
	for _, mount := range mounts {
		replaced := false
		for index := range next {
			if next[index].Binding.Input == mount.Binding.Input {
				next[index] = mount
				replaced = true
				break
			}
		}
		if !replaced {
			next = append(next, mount)
		}
	}
	sort.Slice(next, func(i, j int) bool { return next[i].Binding.Input < next[j].Binding.Input })
	if err := validateMountEntryIDs(next); err != nil {
		return err
	}
	previousInline := make(map[string]Reference)
	for _, mount := range previous {
		if mount.Reference.hasInlineContent() {
			if _, exists := previousInline[mount.Reference.ID]; !exists {
				previousInline[mount.Reference.ID] = mount.Reference
			}
		}
	}
	nextInline := make(map[string]bool)
	for _, mount := range next {
		if mount.Reference.hasInlineContent() {
			nextInline[mount.Reference.ID] = true
		}
	}
	changedInline := []string{}
	changedRefs := make(map[string]Reference)
	for _, mount := range mounts {
		id := mount.Reference.ID
		if !mount.Reference.hasInlineContent() || !nextInline[id] {
			continue
		}
		if _, exists := changedRefs[id]; exists {
			continue
		}
		changedRefs[id] = mount.Reference
		changedInline = append(changedInline, id)
	}
	obsoleteInline := []string{}
	for id := range previousInline {
		if !nextInline[id] {
			obsoleteInline = append(obsoleteInline, id)
		}
	}
	sort.Strings(obsoleteInline)
	affectedInline := append([]string(nil), changedInline...)
	affectedSeen := make(map[string]bool, len(changedInline))
	for _, id := range changedInline {
		affectedSeen[id] = true
	}
	for _, id := range obsoleteInline {
		if affectedSeen[id] {
			continue
		}
		affectedSeen[id] = true
		affectedInline = append(affectedInline, id)
	}
	for _, id := range changedInline {
		if err := manager.materializeInline(workspace, changedRefs[id]); err != nil {
			if restoreErr := manager.restoreInline(workspace, affectedInline, previousInline); restoreErr != nil {
				return errors.Join(err, restoreErr)
			}
			return err
		}
	}
	for _, id := range obsoleteInline {
		if err := manager.removeInline(workspace, id); err != nil {
			if restoreErr := manager.restoreInline(workspace, affectedInline, previousInline); restoreErr != nil {
				return errors.Join(err, restoreErr)
			}
			return err
		}
	}
	if err := manager.writeMountsUnlocked(workspace, next); err != nil {
		if restoreErr := manager.restoreInline(workspace, affectedInline, previousInline); restoreErr != nil {
			return errors.Join(err, restoreErr)
		}
		return err
	}
	if commit == nil {
		return nil
	}
	if err := commit(); err != nil {
		mountErr := manager.writeMountsUnlocked(workspace, previous)
		inlineErr := manager.restoreInline(workspace, affectedInline, previousInline)
		if restoreErr := errors.Join(mountErr, inlineErr); restoreErr != nil {
			return errors.Join(err, restoreErr)
		}
		return err
	}
	return nil
}

func validateMountEntryIDs(mounts []Mount) error {
	sources := make(map[string]string, len(mounts))
	for _, mount := range mounts {
		id := mount.Binding.EntryRef.EntryID
		if id == "" {
			continue
		}
		sourceID := mount.Binding.EntryRef.SourceID
		if previous, exists := sources[id]; exists && previous != sourceID {
			return fmt.Errorf("RESOURCE_ENTRY_ID_CONFLICT: %s is mounted from %s and %s", id, previous, sourceID)
		}
		sources[id] = sourceID
	}
	return nil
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
	mounts, err := manager.readMounts(workspace)
	if err != nil {
		return nil, err
	}
	follow := []int{}
	for index := range mounts {
		if mounts[index].Binding.VersionPolicy == VersionFollowBuild {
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
	var mount Mount
	var resolved, resourcePath, body string
	err := manager.withReadMounts(workspace, func(mounts []Mount) error {
		var err error
		mount, err = findMountByInput(mounts, input)
		if err != nil {
			return err
		}
		resolved, err = resolveReadRevision(mount, revision)
		if err != nil {
			return err
		}
		resourcePath = mount.Reference.contentPath(path)
		if resourcePath == "" {
			return errors.New("RESOURCE_PATH_INVALID")
		}
		if !mount.Reference.hasInlineContent() {
			return nil
		}
		body, err = manager.readMounted(ctx, workspace, mount, resolved, resourcePath)
		return err
	})
	if err != nil {
		return Content{}, err
	}
	if !mount.Reference.hasInlineContent() {
		var err error
		body, err = manager.readMounted(ctx, workspace, mount, resolved, resourcePath)
		if err != nil {
			return Content{}, err
		}
	}
	return Content{Source: mount.Reference.ID, Revision: resolved, Path: resourcePath, Body: body}, nil
}

func (manager *Manager) ReadSource(ctx context.Context, workspace, sourceID, revision, path string) (Content, error) {
	var mount Mount
	var resolved, resourcePath, body string
	err := manager.withReadMounts(workspace, func(mounts []Mount) error {
		var err error
		mount, resolved, err = findMountBySource(mounts, sourceID, revision)
		if err != nil {
			return err
		}
		resourcePath = mount.Reference.contentPath(path)
		if resourcePath == "" {
			return errors.New("RESOURCE_PATH_INVALID")
		}
		if !mount.Reference.hasInlineContent() {
			return nil
		}
		body, err = manager.readMounted(ctx, workspace, mount, resolved, resourcePath)
		return err
	})
	if err != nil {
		return Content{}, err
	}
	if !mount.Reference.hasInlineContent() {
		var err error
		body, err = manager.readMounted(ctx, workspace, mount, resolved, resourcePath)
		if err != nil {
			return Content{}, err
		}
	}
	return Content{Source: mount.Reference.ID, Revision: resolved, Path: resourcePath, Body: body}, nil
}

func (manager *Manager) Checkout(ctx context.Context, workspace, input string) (Checkout, error) {
	var mount Mount
	var resolved, inlineRoot string
	err := manager.withReadMounts(workspace, func(mounts []Mount) error {
		var err error
		mount, err = findMountByInput(mounts, input)
		if err != nil {
			return err
		}
		resolved, err = resolveReadRevision(mount, "")
		if err != nil {
			return err
		}
		if !mount.Reference.hasInlineContent() {
			return nil
		}
		root := manager.resourceDirectory(workspace, mount.Reference.ID)
		info, err := os.Stat(root)
		if err != nil || !info.IsDir() {
			return errors.New("RESOURCE_CHECKOUT_PATH_UNAVAILABLE")
		}
		inlineRoot = root
		return nil
	})
	if err != nil {
		return Checkout{}, err
	}
	if mount.Reference.hasInlineContent() {
		return Checkout{Source: mount.Reference.ID, Revision: resolved, Path: inlineRoot, Root: inlineRoot}, nil
	}
	root, err := manager.cache.checkout(ctx, gitRemoteKey(mount.Reference.Repository), mount.Reference.Repository, resolved)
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

func findMountByInput(mounts []Mount, input string) (Mount, error) {
	for _, mount := range mounts {
		if mount.Binding.Input == input {
			return mount, nil
		}
	}
	return Mount{}, errors.New("RESOURCE_MOUNT_NOT_FOUND")
}

func findMountBySource(mounts []Mount, sourceID, revision string) (Mount, string, error) {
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
		return manager.cache.read(ctx, gitRemoteKey(mount.Reference.Repository), mount.Reference.Repository, revision, path)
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

func (manager *Manager) readMounts(workspace string) ([]Mount, error) {
	var mounts []Mount
	err := manager.withReadMounts(workspace, func(current []Mount) error {
		mounts = current
		return nil
	})
	if err != nil {
		return nil, err
	}
	return mounts, nil
}

func (manager *Manager) withReadMounts(workspace string, read func([]Mount) error) error {
	if err := manager.validate(workspace); err != nil {
		return err
	}
	lock, err := manager.readLock(workspace)
	if err != nil {
		return err
	}
	defer unlock(lock)
	mounts, err := manager.readMountsUnlocked(workspace)
	if err != nil {
		return err
	}
	if err := validateMountEntryIDs(mounts); err != nil {
		return err
	}
	// Older clients could omit the display version in entryRef.
	for i := range mounts {
		mount := &mounts[i]
		if mount.Binding.EntryRef.Version == "" {
			mount.Binding.EntryRef.Version = mount.Reference.Version
		}
	}
	return read(mounts)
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
	return manager.lockWorkspace(workspace, syscall.LOCK_EX)
}

func (manager *Manager) readLock(workspace string) (*os.File, error) {
	return manager.lockWorkspace(workspace, syscall.LOCK_SH)
}

func (manager *Manager) lockWorkspace(workspace string, mode int) (*os.File, error) {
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
	if err := syscall.Flock(int(file.Fd()), mode); err != nil {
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
