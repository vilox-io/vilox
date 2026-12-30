package api

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/casepkg"
	"github.com/vilox-io/vilox/engine/internal/extensions"
	"github.com/vilox-io/vilox/engine/internal/publish"
)

// One source refresh covers all the packages. No per-image GitLab
// request or publication token is needed to identify pending images.
func (s *workspaceCatalog) catalogReferenceChanges(ctx context.Context, r contracts.APIRequest) ([]contracts.CaseReferenceChanges, error) {
	id := str(r.Params, "sourceId")
	source, ok := s.sources.source(id)
	if !ok || !source.Supports("case") {
		return nil, errors.New("CATALOG_CASE_SOURCE_NOT_FOUND")
	}
	catalog, err := s.sources.read(ctx, id, true)
	if err != nil {
		return nil, err
	}
	if len(catalog.Sources) != 1 || catalog.Sources[0].Error != "" {
		return nil, errors.New("CATALOG_SOURCE_UNREADABLE")
	}
	target := catalog.Sources[0]
	for _, problem := range target.Problems {
		if problem.EntryID == "" && catalogProblemMatchesKind(source, "case", problem) {
			return nil, errors.New("CATALOG_SOURCE_UNREADABLE: " + problem.Problem)
		}
	}
	packages := map[string]extensions.CatalogEntry{}
	for _, entry := range catalog.Entries {
		if entry.Kind == "case" {
			packages[entry.EntryID] = entry
		}
	}
	workspace, err := s.workspace(ctx, r.WorkspaceID)
	if err != nil {
		return nil, err
	}
	files, err := s.Orchestrator.ListCases(ctx, r.WorkspaceID)
	if err != nil {
		return nil, err
	}
	selected := str(r.Params, "entryId")
	seen := map[string]bool{}
	changes := []contracts.CaseReferenceChanges{}
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		key := file.PackageID
		if key == "" || seen[key] || selected != "" && key != selected {
			continue
		}
		seen[key] = true
		entry := packages[key]
		problem := catalogEntryProblem(source, target, "case", key)
		if entry.PackageRoot != "" && (entry.CaseAppID != file.AppID || !entry.MatchesApplication(workspace)) {
			problem = "CATALOG_CASE_APP_MISMATCH"
		}
		if problem != "" {
			changes = append(changes, contracts.CaseReferenceChanges{PackageID: key, Problem: problem, Added: []string{}, Modified: []string{}, MissingLocal: []string{}})
			continue
		}
		delta, err := casepkg.ReferenceChanges(ctx, workspace.Root, file.Path, entry.PackageRoot)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			delta.Problem = err.Error()
		}
		if delta.Problem != "" || len(delta.Added)+len(delta.Modified)+len(delta.MissingLocal) > 0 {
			changes = append(changes, delta)
		}
	}
	if selected != "" && !seen[selected] {
		return nil, errors.New("CASE_PACKAGE_NOT_FOUND")
	}
	return changes, nil
}

func (s *workspaceCatalog) catalogPublishStatus(ctx context.Context, r contracts.APIRequest) (any, error) {
	source, exists := s.sources.source(str(r.Params, "sourceId"))
	if !exists {
		return nil, errors.New("PUBLISH_TARGET_SOURCE_NOT_FOUND")
	}
	if source.Publish == "" {
		return nil, errors.New("PUBLISH_TARGET_SOURCE_READ_ONLY")
	}
	reference := publish.StatusReference{Commit: str(r.Params, "commit")}
	if value := str(r.Params, "mergeRequest"); value != "" {
		number, err := strconv.ParseInt(value, 10, 64)
		if err != nil || number <= 0 {
			return nil, errors.New("PUBLISH_REFERENCE_INVALID")
		}
		reference.MergeRequest = number
	}
	result, err := publish.Status(ctx, publish.Config{
		Repository: source.Repository, Branch: source.Ref, WorkspaceID: r.WorkspaceID, Environment: s.envVarsService(),
	}, reference)
	if err != nil {
		return nil, err
	}
	return result.Contract, nil
}

func (s *workspaceCatalog) publishPreview(ctx context.Context, workspace string, ref contracts.CatalogEntryRef, targetID, localPath string, reviewed *contracts.PublishPreview) (publish.Preview, error) {
	if targetID == "" {
		targetID = ref.SourceID
		if ref.Kind == "case" {
			targetID = s.sources.caseSource()
		}
		if targetID == "" {
			return publish.Preview{}, errors.New("PUBLISH_TARGET_SOURCE_REQUIRED")
		}
	}
	source, exists := s.sources.source(targetID)
	if !exists {
		return publish.Preview{}, errors.New("PUBLISH_TARGET_SOURCE_NOT_FOUND")
	}
	target, err := publish.TargetSource(source, ref)
	if err != nil {
		return publish.Preview{}, err
	}
	if reviewed != nil && target != reviewed.TargetSource {
		return publish.Preview{}, errors.New("PUBLISH_PLAN_STALE")
	}
	config := publish.Config{WorkspaceID: workspace, Environment: s.envVarsService()}
	destination, err := publish.BindTarget(ctx, config, target)
	if err != nil {
		return publish.Preview{}, err
	}
	var input publish.Input
	var confirmations []map[string]any
	if ref.Kind == "case" && localPath == "" {
		input, confirmations, err = s.workspaceCasePublishInput(ctx, workspace, ref.EntryID)
	} else {
		input, err = s.packagePublishInput(ctx, ref, localPath)
	}
	if err != nil {
		return publish.Preview{}, err
	}
	if reviewed != nil && len(confirmations) != 0 {
		return publish.Preview{}, authorConfirmationError(confirmations)
	}
	preview, err := destination.PreviewPublish(ctx, input)
	if err != nil {
		return publish.Preview{}, err
	}
	preview.Contract.LocalPath = localPath
	preview.Contract.AuthorConfirmations = confirmations
	return preview, nil
}

func (s *workspaceCatalog) packagePublishInput(ctx context.Context, ref contracts.CatalogEntryRef, localPath string) (publish.Input, error) {
	if localPath != "" {
		if ref.SourceID != "" {
			return publish.Input{}, errors.New("PUBLISH_LOCAL_SOURCE_ID_REQUIRED")
		}
		var input publish.Input
		var err error
		switch ref.Kind {
		case "plugin":
			input, err = publish.LocalPluginDirectoryInput(ctx, localPath)
		case "resource":
			input, err = publish.LocalResourceInput(localPath)
		default:
			return publish.Input{}, errors.New("PUBLISH_LOCAL_KIND_UNSUPPORTED")
		}
		if err != nil {
			return publish.Input{}, err
		}
		if ref.EntryID != input.EntryID {
			return publish.Input{}, errors.New("PUBLISH_ENTRY_ID_MISMATCH")
		}
		return input, nil
	}
	if ref.SourceID == "" {
		return publish.Input{}, errors.New("PUBLISH_SOURCE_NOT_FOUND")
	}
	catalog, err := s.sources.read(ctx, ref.SourceID, false)
	if err != nil {
		return publish.Input{}, err
	}
	for _, entry := range catalog.Entries {
		if entry.SourceID != ref.SourceID || entry.Kind != ref.Kind || entry.EntryID != ref.EntryID {
			continue
		}
		if ref.Revision != "" && ref.Revision != entry.Revision {
			return publish.Input{}, errors.New("PUBLISH_SOURCE_REVISION_MISMATCH")
		}
		switch entry.Kind {
		case "plugin":
			return publish.PluginDirectoryInput(ctx, entry)
		case "resource":
			return publish.ResourceInput(entry.EntryID, entry.Asset)
		default:
			return publish.Input{}, errors.New("PUBLISH_KIND_INVALID")
		}
	}
	return publish.Input{}, errors.New("PUBLISH_SOURCE_NOT_FOUND")
}

func (s *workspaceCatalog) workspaceCasePublishInput(ctx context.Context, workspaceID, entryID string) (publish.Input, []map[string]any, error) {
	var workspace contracts.Workspace
	if _, err := s.Store.GetInWorkspace(ctx, "workspace", workspaceID, workspaceID, &workspace); err != nil {
		return publish.Input{}, nil, err
	}
	workspaceRoot, err := filepath.EvalSymlinks(workspace.Root)
	if err != nil {
		return publish.Input{}, nil, err
	}
	caseDir := filepath.Join(workspaceRoot, "cases", entryID)
	manifest, err := casepkg.LoadManifest(caseDir)
	if err != nil {
		return publish.Input{}, nil, err
	}
	if manifest.ID != entryID {
		return publish.Input{}, nil, errors.New("CASE_PACKAGE_ID_MISMATCH")
	}
	if !(extensions.CatalogEntry{CatalogEntryRef: extensions.CatalogEntryRef{Kind: "case"}, CaseAppID: manifest.App.ID}).MatchesApplication(workspace) {
		return publish.Input{}, nil, errors.New("CATALOG_CASE_APP_MISMATCH")
	}
	entries := make([]string, 0, len(manifest.Entries))
	for _, entry := range manifest.Entries {
		entries = append(entries, filepath.ToSlash(filepath.Join("cases", entryID, entry)))
	}
	collection, err := casepkg.Collect(casepkg.CollectRequest{
		Root:         workspaceRoot,
		Entries:      entries,
		ID:           entryID,
		App:          manifest.App,
		Dependencies: manifest.Dependencies,
		InspectReplay: func(file string, source []byte) (contracts.ReplayInputs, error) {
			return s.Orchestrator.Workers.InspectReplay(ctx, file, source)
		},
	})
	if err != nil {
		return publish.Input{}, nil, err
	}
	collected := map[string]int{}
	for index, item := range collection.Files {
		collected[filepath.Clean(item.Source)] = index
	}
	for _, item := range manifest.Files {
		source := filepath.Join(workspaceRoot, filepath.FromSlash(item.Target))
		if index, exists := collected[filepath.Clean(source)]; exists {
			collection.Files[index].Path = item.Path
			collection.Files[index].Target = item.Target
			collection.Files[index].Kind = item.Kind
			continue
		}
		collection.Files = append(collection.Files, casepkg.CollectedFile{
			Path: item.Path, Target: item.Target, Kind: item.Kind, Source: source,
		})
	}
	collection.Entries = append([]string(nil), manifest.Entries...)
	for _, issue := range manifest.AuthorConfirmations {
		if !slices.Contains(collection.AuthorConfirmations, issue) {
			collection.AuthorConfirmations = append(collection.AuthorConfirmations, issue)
		}
	}
	var confirmations []map[string]any
	for _, confirmation := range collection.AuthorConfirmations {
		confirmations = append(confirmations, map[string]any{
			"file":   confirmation.File,
			"line":   confirmation.Line,
			"reason": confirmation.Reason,
		})
	}
	tempRoot, err := os.MkdirTemp("", "vilox-publish-case-*")
	if err != nil {
		return publish.Input{}, nil, err
	}
	defer os.RemoveAll(tempRoot)
	packaged, err := casepkg.BuildPackage(collection, filepath.Join(tempRoot, "package"))
	if err != nil {
		return publish.Input{}, nil, err
	}
	input, err := publish.CasePackageInput(packaged)
	return input, confirmations, err
}

func authorConfirmationError(confirmations []map[string]any) error {
	values := make([]string, 0, len(confirmations))
	for _, confirmation := range confirmations {
		values = append(values, fmt.Sprintf("%s:%v %v", confirmation["file"], confirmation["line"], confirmation["reason"]))
	}
	return fmt.Errorf("PUBLISH_AUTHOR_CONFIRMATION_REQUIRED: %s", strings.Join(values, " | "))
}

func (s *workspaceCatalog) applyPublish(ctx context.Context, workspace string, plan contracts.CatalogPlan) (any, error) {
	item := plan.Items[0]
	if len(item.Conflicts) != 0 {
		return nil, errors.New("CATALOG_PLAN_CONFLICT")
	}
	if len(item.MissingPermissions) != 0 {
		return nil, errors.New("CATALOG_PLAN_PERMISSION_MISSING")
	}
	reviewed := plan.PublishPreview
	if reviewed.WorkspaceID != workspace {
		return nil, errors.New("PUBLISH_PLAN_STALE")
	}
	if len(reviewed.AuthorConfirmations) != 0 {
		return nil, authorConfirmationError(reviewed.AuthorConfirmations)
	}
	preview, err := s.publishPreview(ctx, workspace, item.Entry, reviewed.TargetSource.SourceID, reviewed.LocalPath, &reviewed)
	if err != nil {
		return nil, err
	}
	result, err := publish.Publish(ctx, reviewed, preview)
	if err != nil {
		return nil, err
	}
	plan.PublishPreview = preview.Contract
	s.sources.mu.Lock()
	delete(s.sources.batches, preview.Contract.TargetSource.SourceID)
	s.sources.mu.Unlock()
	return map[string]any{"plan": plan, "publishResult": result}, nil
}
