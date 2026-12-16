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
	"strings"
	"syscall"

	"github.com/vilox-io/vilox/engine/contracts"
)

type buildResolutionContextKey struct{}

// WithBuildResolution supplies an already resolved build mapping to
// ResolveRunResources so the build resolver is not executed again.
func WithBuildResolution(ctx context.Context, resolution *BuildResolution) context.Context {
	return context.WithValue(ctx, buildResolutionContextKey{}, resolution)
}

func buildResolutionFromContext(ctx context.Context) *BuildResolution {
	if ctx == nil {
		return nil
	}
	resolution, _ := ctx.Value(buildResolutionContextKey{}).(*BuildResolution)
	return resolution
}

type lockedResourceMetadata struct {
	Binding   contracts.ResourceBinding `json:"binding"`
	Reference Reference                 `json:"reference"`
	Inline    bool                      `json:"inline,omitempty"`
	File      string                    `json:"file,omitempty"`
}

type pendingRunResource struct {
	binding   contracts.ResourceBinding
	reference Reference
	inline    bool
	file      string
	body      []byte
}

type gitBranchKey struct {
	remote string
	branch string
}

type gitDirectoryKey struct {
	remote    string
	branch    string
	directory string
}

func (manager *Manager) ResolveRunResources(
	ctx context.Context,
	workspace string,
	input BuildInput,
	selected []contracts.ResourceBinding,
) ([]contracts.ResourceBinding, error) {
	if err := manager.validate(workspace); err != nil {
		return nil, err
	}
	if err := validateBuildInput(input); err != nil {
		return nil, err
	}
	input.Workspace = workspace
	if len(selected) == 0 {
		return []contracts.ResourceBinding{}, nil
	}
	mounts, err := manager.readMounts(workspace)
	if err != nil {
		return nil, err
	}
	mountsByInput := make(map[string]Mount, len(mounts))
	for _, mount := range mounts {
		mountsByInput[mount.Binding.Input] = mount
	}

	pending := make([]pendingRunResource, 0, len(selected))
	inputs := map[string]bool{}
	for _, selectedBinding := range selected {
		binding := selectedBinding
		if binding.Input == "" {
			return nil, errors.New("RESOURCE_INPUT_REQUIRED")
		}
		if inputs[binding.Input] {
			return nil, fmt.Errorf("RESOURCE_BINDING_DUPLICATE: %s", binding.Input)
		}
		inputs[binding.Input] = true
		if binding.EntryRef.Kind != "resource" {
			return nil, errors.New("RESOURCE_ENTRY_KIND_INVALID")
		}
		mount, ok := mountsByInput[binding.Input]
		if !ok {
			return nil, fmt.Errorf("RESOURCE_MOUNT_NOT_FOUND: %s", binding.Input)
		}
		mounted := mount.Binding
		if mounted.EntryRef.Kind != "resource" ||
			mounted.EntryRef.SourceID != binding.EntryRef.SourceID ||
			mounted.EntryRef.EntryID != binding.EntryRef.EntryID {
			return nil, fmt.Errorf("RESOURCE_MOUNT_MISMATCH: %s", binding.Input)
		}
		if binding.EntryRef.Revision != "" && binding.EntryRef.Revision != mounted.EntryRef.Revision {
			return nil, fmt.Errorf("RESOURCE_MOUNT_MISMATCH: %s", binding.Input)
		}
		if mounted.EntryRef.Revision == "" {
			return nil, fmt.Errorf("RESOURCE_MOUNT_INVALID: %s", binding.Input)
		}
		if binding.VersionPolicy != "" && binding.VersionPolicy != mounted.VersionPolicy {
			return nil, fmt.Errorf("RESOURCE_MOUNT_MISMATCH: %s", binding.Input)
		}
		if mounted.VersionPolicy == VersionFixed &&
			binding.ResolvedRevision != "" &&
			binding.ResolvedRevision != mounted.ResolvedRevision {
			return nil, fmt.Errorf("RESOURCE_REVISION_MISMATCH: %s", binding.EntryRef.EntryID)
		}
		binding = mounted
		reference := mount.Reference
		if reference.ID != binding.EntryRef.EntryID {
			return nil, fmt.Errorf("RESOURCE_MOUNT_INVALID: %s", binding.Input)
		}
		reference.Revision = binding.EntryRef.Revision
		if reference.hasInlineContent() {
			file, body, err := inlineFile(reference.Content)
			if err != nil {
				return nil, err
			}
			revision := inlineRevision(body)
			if binding.ResolvedRevision == "" {
				binding.ResolvedRevision = revision
			} else if binding.ResolvedRevision != revision {
				return nil, fmt.Errorf("RESOURCE_REVISION_MISMATCH: %s", binding.EntryRef.EntryID)
			}
			reference.DefaultVersionPolicy = VersionFixed
			binding.VersionPolicy = VersionFixed
			reference.Content = nil
			pending = append(pending, pendingRunResource{
				binding: binding, reference: reference, inline: true, file: file, body: body,
			})
			continue
		}
		if binding.VersionPolicy == "" {
			binding.VersionPolicy = reference.DefaultVersionPolicy
		}
		switch binding.VersionPolicy {
		case VersionFixed, VersionTrackBranch, VersionFollowBuild:
		default:
			return nil, errors.New("RESOURCE_VERSION_POLICY_INVALID")
		}
		pending = append(pending, pendingRunResource{binding: binding, reference: reference})
	}

	buildRevisions := map[int]string{}
	needBuild := false
	for index := range pending {
		if pending[index].binding.VersionPolicy == VersionFollowBuild {
			needBuild = true
			break
		}
	}
	if needBuild {
		resolution := buildResolutionFromContext(ctx)
		if resolution == nil {
			if !hasBuildInput(input) {
				return nil, errors.New("BUILD_INPUT_REQUIRED")
			}
			if manager.Builds == nil {
				return nil, errors.New("BUILD_RESOLVER_NOT_CONFIGURED")
			}
			resolved, err := manager.Builds.ResolveBuildSources(ctx, input)
			if err != nil {
				return nil, err
			}
			resolution = &resolved
		}
		for index := range pending {
			binding := pending[index].binding
			if binding.VersionPolicy != VersionFollowBuild {
				continue
			}
			id := binding.EntryRef.EntryID
			if resolution.Fallback[id] {
				return nil, buildResolutionError("BUILD_REVISION_FALLBACK", binding, input)
			}
			revision := resolution.Commits[id]
			if revision == "" {
				return nil, buildResolutionError("BUILD_REVISION_NOT_FOUND", binding, input)
			}
			if !resourceCommitPattern.MatchString(revision) {
				return nil, buildResolutionError("BUILD_REVISION_INVALID", binding, input)
			}
			buildRevisions[index] = revision
		}
	}

	defaultBranches := map[string]string{}
	branchHeads := map[gitBranchKey]string{}
	directoryRevisions := map[gitDirectoryKey]string{}
	for index := range pending {
		item := &pending[index]
		if item.inline {
			continue
		}
		binding := &item.binding
		reference := &item.reference
		if !validGitArgument(reference.Repository) {
			return nil, errors.New("RESOURCE_REPOSITORY_INVALID")
		}
		if reference.Branch != "" && !validBranchName(reference.Branch) {
			return nil, errors.New("RESOURCE_BRANCH_INVALID")
		}
		if reference.Directory != "" && !validRelativePath(reference.Directory) {
			return nil, errors.New("RESOURCE_DIRECTORY_INVALID")
		}
		switch binding.VersionPolicy {
		case VersionFixed:
			if binding.ResolvedRevision == "" {
				return nil, errors.New("RESOURCE_FIXED_REVISION_REQUIRED")
			}
			if !resourceCommitPattern.MatchString(binding.ResolvedRevision) {
				return nil, errors.New("RESOURCE_FIXED_REVISION_INVALID")
			}
			resolved, err := manager.cache.resolveFixed(ctx, gitRemoteKey(reference.Repository), reference.Repository, binding.ResolvedRevision)
			if err != nil {
				return nil, err
			}
			if resolved != binding.ResolvedRevision {
				return nil, fmt.Errorf("RESOURCE_REVISION_MISMATCH: %s", binding.EntryRef.EntryID)
			}
		case VersionTrackBranch:
			branch := reference.Branch
			if branch == "" {
				cached, ok := defaultBranches[reference.Repository]
				if !ok {
					var err error
					branch, err = manager.cache.resolveDefaultBranch(ctx, reference.Repository)
					if err != nil {
						return nil, err
					}
					defaultBranches[reference.Repository] = branch
				} else {
					branch = cached
				}
			}
			branchKey := gitBranchKey{remote: reference.Repository, branch: branch}
			head, ok := branchHeads[branchKey]
			if !ok {
				var err error
				head, err = manager.cache.resolveBranchHead(ctx, branchKey.remote, branchKey.branch)
				if err != nil {
					return nil, err
				}
				branchHeads[branchKey] = head
			}
			revision := head
			if reference.Directory != "" {
				directoryKey := gitDirectoryKey{
					remote: reference.Repository, branch: branch, directory: reference.Directory,
				}
				cached, ok := directoryRevisions[directoryKey]
				if !ok {
					var err error
					cached, err = manager.cache.resolveBranchDirectory(ctx, reference.Repository, head, reference.Directory)
					if err != nil {
						return nil, err
					}
					directoryRevisions[directoryKey] = cached
				}
				revision = cached
			}
			reference.Branch = branch
			binding.ResolvedRevision = revision
		case VersionFollowBuild:
			revision := buildRevisions[index]
			if _, err := manager.cache.resolveFixed(ctx, gitRemoteKey(reference.Repository), reference.Repository, revision); err != nil {
				return nil, err
			}
			binding.ResolvedRevision = revision
		default:
			return nil, errors.New("RESOURCE_VERSION_POLICY_INVALID")
		}
	}

	result := make([]contracts.ResourceBinding, 0, len(pending))
	for _, item := range pending {
		snapshot := lockedResourceMetadata{
			Binding:   item.binding,
			Reference: item.reference,
			Inline:    item.inline,
			File:      item.file,
		}
		if err := manager.storeLockedSnapshot(ctx, snapshot, item.body); err != nil {
			return nil, err
		}
		result = append(result, item.binding)
	}
	return result, nil
}

func buildResolutionError(code string, binding contracts.ResourceBinding, input BuildInput) error {
	details := []string{}
	if input.Platform != "" {
		details = append(details, "platform="+input.Platform)
	}
	if input.Source != "" {
		details = append(details, "source="+input.Source)
	}
	if input.Build != "" {
		details = append(details, "build="+input.Build)
	}
	if input.Commit != "" {
		details = append(details, "commit="+input.Commit)
	}
	identity := strings.Join(details, " ")
	if identity == "" {
		return fmt.Errorf("%s: %s (resource source %s)", code, binding.EntryRef.EntryID, binding.EntryRef.SourceID)
	}
	return fmt.Errorf("%s: %s (resource source %s, %s)", code, binding.EntryRef.EntryID, binding.EntryRef.SourceID, identity)
}

func (manager *Manager) ReadLocked(
	ctx context.Context,
	workspace string,
	binding contracts.ResourceBinding,
	path string,
) (Content, error) {
	if err := manager.validate(workspace); err != nil {
		return Content{}, err
	}
	if err := ctx.Err(); err != nil {
		return Content{}, err
	}
	directory, snapshot, err := manager.loadLockedSnapshot(binding)
	if err != nil {
		return Content{}, err
	}
	if snapshot.Inline {
		if !validRelativePath(path) {
			return Content{}, errors.New("RESOURCE_PATH_INVALID")
		}
		if path != snapshot.File {
			return Content{}, fmt.Errorf("RESOURCE_CONTENT_UNAVAILABLE: %s", path)
		}
		raw, err := os.ReadFile(filepath.Join(directory, "content", filepath.FromSlash(path)))
		if err != nil {
			return Content{}, fmt.Errorf("RESOURCE_CONTENT_UNAVAILABLE: %w", err)
		}
		if inlineRevision(raw) != binding.ResolvedRevision {
			return Content{}, errors.New("RESOURCE_LOCK_CONTENT_MISMATCH")
		}
		return Content{
			Source: snapshot.Reference.ID, Revision: binding.ResolvedRevision, Path: path, Body: string(raw),
		}, nil
	}
	resourcePath := snapshot.Reference.contentPath(path)
	if resourcePath == "" {
		return Content{}, errors.New("RESOURCE_PATH_INVALID")
	}
	body, err := manager.cache.read(
		ctx,
		gitRemoteKey(snapshot.Reference.Repository),
		snapshot.Reference.Repository,
		binding.ResolvedRevision,
		resourcePath,
	)
	if err != nil {
		return Content{}, err
	}
	return Content{
		Source: snapshot.Reference.ID, Revision: binding.ResolvedRevision, Path: resourcePath, Body: body,
	}, nil
}

func (manager *Manager) CheckoutLocked(
	ctx context.Context,
	workspace string,
	binding contracts.ResourceBinding,
) (Checkout, error) {
	if err := manager.validate(workspace); err != nil {
		return Checkout{}, err
	}
	if err := ctx.Err(); err != nil {
		return Checkout{}, err
	}
	directory, snapshot, err := manager.loadLockedSnapshot(binding)
	if err != nil {
		return Checkout{}, err
	}
	if snapshot.Inline {
		contentRoot := filepath.Join(directory, "content")
		info, err := os.Stat(contentRoot)
		if err != nil || !info.IsDir() {
			return Checkout{}, errors.New("RESOURCE_CHECKOUT_PATH_UNAVAILABLE")
		}
		contentFile, err := os.Lstat(filepath.Join(contentRoot, snapshot.File))
		if err != nil || !contentFile.Mode().IsRegular() {
			return Checkout{}, errors.New("RESOURCE_CHECKOUT_PATH_UNAVAILABLE")
		}
		snapshotRoot, err := filepath.EvalSymlinks(directory)
		if err != nil {
			return Checkout{}, errors.New("RESOURCE_CHECKOUT_PATH_UNAVAILABLE")
		}
		target, err := filepath.EvalSymlinks(contentRoot)
		if err != nil {
			return Checkout{}, errors.New("RESOURCE_CHECKOUT_PATH_UNAVAILABLE")
		}
		if !pathWithin(snapshotRoot, target) {
			return Checkout{}, errors.New("RESOURCE_CHECKOUT_PATH_ESCAPES_ROOT")
		}
		return Checkout{
			Source: snapshot.Reference.ID, Revision: binding.ResolvedRevision, Path: target, Root: target,
		}, nil
	}
	checkoutRoot, err := manager.cache.checkout(
		ctx,
		gitRemoteKey(snapshot.Reference.Repository),
		snapshot.Reference.Repository,
		binding.ResolvedRevision,
	)
	if err != nil {
		return Checkout{}, err
	}
	root := checkoutRoot
	if snapshot.Reference.Directory != "" {
		root = filepath.Join(checkoutRoot, filepath.FromSlash(snapshot.Reference.Directory))
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return Checkout{}, errors.New("RESOURCE_CHECKOUT_PATH_UNAVAILABLE")
	}
	resolvedRoot, err := filepath.EvalSymlinks(checkoutRoot)
	if err != nil {
		return Checkout{}, errors.New("RESOURCE_CHECKOUT_PATH_UNAVAILABLE")
	}
	target, err := filepath.EvalSymlinks(root)
	if err != nil {
		return Checkout{}, errors.New("RESOURCE_CHECKOUT_PATH_UNAVAILABLE")
	}
	if !pathWithin(resolvedRoot, target) {
		return Checkout{}, errors.New("RESOURCE_CHECKOUT_PATH_ESCAPES_ROOT")
	}
	return Checkout{
		Source: snapshot.Reference.ID, Revision: binding.ResolvedRevision, Path: target, Root: resolvedRoot,
	}, nil
}

// PortableInline carries the archived bytes, never the current mount or a
// remote repository location supplied by an imported archive.
type PortableInline struct {
	File string `json:"file"`
	Body []byte `json:"body"`
}

func (manager *Manager) ExportInline(b contracts.ResourceBinding) (PortableInline, error) {
	dir, snapshot, err := manager.loadLockedSnapshot(b)
	if err != nil {
		return PortableInline{}, err
	}
	if !snapshot.Inline {
		return PortableInline{}, errors.New("RESOURCE_LOCK_INVALID")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "content", snapshot.File))
	if err != nil {
		return PortableInline{}, err
	}
	if inlineRevision(raw) != b.ResolvedRevision {
		return PortableInline{}, errors.New("RESOURCE_LOCK_CONTENT_MISMATCH")
	}
	return PortableInline{File: snapshot.File, Body: raw}, nil
}

func (manager *Manager) RestoreInline(ctx context.Context, b contracts.ResourceBinding, value PortableInline) error {
	snapshot := lockedResourceMetadata{
		Binding: b, Inline: true, File: value.File,
		Reference: Reference{ID: b.EntryRef.EntryID, DefaultVersionPolicy: VersionFixed},
	}
	if err := validateLockedSnapshot(b, snapshot); err != nil {
		return err
	}
	if b.VersionPolicy != VersionFixed || inlineRevision(value.Body) != b.ResolvedRevision {
		return errors.New("RESOURCE_LOCK_CONTENT_MISMATCH")
	}
	return manager.storeLockedSnapshot(ctx, snapshot, value.Body)
}

func (manager *Manager) HasLocked(ctx context.Context, workspace string, binding contracts.ResourceBinding) bool {
	if err := ctx.Err(); err != nil {
		return false
	}
	if err := manager.validate(workspace); err != nil {
		return false
	}
	directory, snapshot, err := manager.loadLockedSnapshot(binding)
	if err != nil {
		return false
	}
	if !snapshot.Inline {
		_, err := manager.cache.checkout(
			ctx,
			gitRemoteKey(snapshot.Reference.Repository),
			snapshot.Reference.Repository,
			binding.ResolvedRevision,
		)
		return err == nil
	}
	raw, err := os.ReadFile(filepath.Join(directory, "content", snapshot.File))
	return err == nil && inlineRevision(raw) == binding.ResolvedRevision
}

func (manager *Manager) loadLockedSnapshot(binding contracts.ResourceBinding) (string, lockedResourceMetadata, error) {
	directory, err := manager.snapshotDirectory(binding)
	if err != nil {
		return "", lockedResourceMetadata{}, err
	}
	snapshot, err := readLockedSnapshot(directory)
	if err != nil {
		return "", lockedResourceMetadata{}, err
	}
	if !bindingMatchesSnapshot(binding, snapshot) {
		return "", lockedResourceMetadata{}, errors.New("RESOURCE_LOCK_MISMATCH")
	}
	if err := validateLockedSnapshot(binding, snapshot); err != nil {
		return "", lockedResourceMetadata{}, err
	}
	return directory, snapshot, nil
}

func (manager *Manager) snapshotDirectory(binding contracts.ResourceBinding) (string, error) {
	if binding.EntryRef.Kind != "resource" ||
		binding.EntryRef.SourceID == "" ||
		binding.EntryRef.EntryID == "" ||
		binding.EntryRef.Revision == "" ||
		binding.ResolvedRevision == "" {
		return "", errors.New("RESOURCE_LOCK_IDENTITY_INVALID")
	}
	return filepath.Join(
		manager.Root,
		"snapshots",
		sha256Hex(binding.EntryRef.SourceID),
		sha256Hex(binding.EntryRef.EntryID),
		sha256Hex(binding.EntryRef.Revision),
		sha256Hex(binding.ResolvedRevision),
	), nil
}

func readLockedSnapshot(directory string) (lockedResourceMetadata, error) {
	raw, err := os.ReadFile(filepath.Join(directory, "snapshot.json"))
	if errors.Is(err, os.ErrNotExist) {
		return lockedResourceMetadata{}, errors.New("RESOURCE_LOCK_NOT_FOUND")
	}
	if err != nil {
		return lockedResourceMetadata{}, fmt.Errorf("RESOURCE_LOCK_UNAVAILABLE: %w", err)
	}
	var snapshot lockedResourceMetadata
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&snapshot); err != nil {
		return lockedResourceMetadata{}, fmt.Errorf("RESOURCE_LOCK_INVALID: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return lockedResourceMetadata{}, errors.New("RESOURCE_LOCK_INVALID")
	}
	return snapshot, nil
}

func bindingMatchesSnapshot(binding contracts.ResourceBinding, snapshot lockedResourceMetadata) bool {
	stored := snapshot.Binding
	return stored.EntryRef.Kind == "resource" &&
		stored.EntryRef.SourceID == binding.EntryRef.SourceID &&
		stored.EntryRef.EntryID == binding.EntryRef.EntryID &&
		stored.EntryRef.Revision == binding.EntryRef.Revision &&
		stored.ResolvedRevision == binding.ResolvedRevision
}

func validateLockedSnapshot(binding contracts.ResourceBinding, snapshot lockedResourceMetadata) error {
	if snapshot.Binding.ResolvedRevision != binding.ResolvedRevision ||
		snapshot.Reference.ID != binding.EntryRef.EntryID {
		return errors.New("RESOURCE_LOCK_INVALID")
	}
	if snapshot.Inline {
		if !strings.HasPrefix(binding.ResolvedRevision, "sha256:") || len(binding.ResolvedRevision) != len("sha256:")+64 {
			return errors.New("RESOURCE_REVISION_INVALID")
		}
		if snapshot.File != inlineJSONFile && snapshot.File != inlineTextFile {
			return errors.New("RESOURCE_LOCK_INVALID")
		}
		if snapshot.Reference.Repository != "" || len(snapshot.Reference.Content) != 0 || snapshot.Reference.Branch != "" {
			return errors.New("RESOURCE_LOCK_INVALID")
		}
		return nil
	}
	if !resourceCommitPattern.MatchString(binding.ResolvedRevision) {
		return errors.New("RESOURCE_REVISION_INVALID")
	}
	if snapshot.File != "" ||
		!validGitArgument(snapshot.Reference.Repository) ||
		snapshot.Reference.Directory != "" && !validRelativePath(snapshot.Reference.Directory) ||
		snapshot.Reference.Branch != "" && !validBranchName(snapshot.Reference.Branch) {
		return errors.New("RESOURCE_LOCK_INVALID")
	}
	return nil
}

func (manager *Manager) storeLockedSnapshot(ctx context.Context, snapshot lockedResourceMetadata, inlineBody []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	directory, err := manager.snapshotDirectory(snapshot.Binding)
	if err != nil {
		return err
	}
	lock, err := manager.lockSnapshots()
	if err != nil {
		return err
	}
	defer unlock(lock)

	if info, err := os.Stat(directory); err == nil {
		if !info.IsDir() {
			return errors.New("RESOURCE_LOCK_INVALID")
		}
		existing, err := readLockedSnapshot(directory)
		if err != nil {
			return errors.New("RESOURCE_LOCK_INVALID")
		}
		if !sameLockedResource(existing, snapshot) {
			return fmt.Errorf(
				"RESOURCE_LOCK_CONFLICT: %s/%s@%s",
				snapshot.Binding.EntryRef.SourceID,
				snapshot.Binding.EntryRef.EntryID,
				snapshot.Binding.ResolvedRevision,
			)
		}
		if snapshot.Inline {
			info, err := os.Lstat(filepath.Join(directory, "content", snapshot.File))
			if err != nil || !info.Mode().IsRegular() {
				return errors.New("RESOURCE_LOCK_INVALID")
			}
		}
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	parent := filepath.Dir(directory)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return err
	}
	temp, err := os.MkdirTemp(parent, ".snapshot-")
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if committed {
			return
		}
		_ = os.Remove(filepath.Join(temp, "snapshot.json"))
		if snapshot.Inline {
			_ = os.Remove(filepath.Join(temp, "content", snapshot.File))
			_ = os.Remove(filepath.Join(temp, "content"))
		}
		_ = os.Remove(temp)
	}()
	if snapshot.Inline {
		contentDirectory := filepath.Join(temp, "content")
		if err := os.Mkdir(contentDirectory, 0o700); err != nil {
			return err
		}
		if err := writeContentFile(contentDirectory, snapshot.File, inlineBody); err != nil {
			return err
		}
	}
	raw, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return err
	}
	if err := writeContentFile(temp, "snapshot.json", raw); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Rename(temp, directory); err != nil {
		return err
	}
	committed = true
	return nil
}

func sameLockedResource(existing, wanted lockedResourceMetadata) bool {
	left := existing.Binding
	right := wanted.Binding
	return left.EntryRef.SourceID == right.EntryRef.SourceID &&
		left.EntryRef.Kind == right.EntryRef.Kind &&
		left.EntryRef.EntryID == right.EntryRef.EntryID &&
		left.EntryRef.Revision == right.EntryRef.Revision &&
		left.ResolvedRevision == right.ResolvedRevision &&
		existing.Reference.ID == wanted.Reference.ID &&
		existing.Reference.Repository == wanted.Reference.Repository &&
		existing.Reference.Directory == wanted.Reference.Directory &&
		existing.Inline == wanted.Inline &&
		existing.File == wanted.File
}

func (manager *Manager) lockSnapshots() (*os.File, error) {
	root := filepath.Join(manager.Root, "snapshots")
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(filepath.Join(root, ".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}

func pathWithin(root, target string) bool {
	relative, err := filepath.Rel(root, target)
	return err == nil &&
		relative != ".." &&
		!filepath.IsAbs(relative) &&
		!strings.HasPrefix(relative, ".."+string(filepath.Separator))
}
