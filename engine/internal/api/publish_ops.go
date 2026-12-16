package api

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/casepkg"
	"github.com/vilox-io/vilox/engine/internal/extensions"
	"github.com/vilox-io/vilox/engine/internal/publish"
)

func hasPublishAction(items []contracts.CatalogPlanItem) bool {
	for _, item := range items {
		if item.Action == "publish" {
			return true
		}
	}
	return false
}

func (s *workspaceCatalog) catalogPublishInput(ctx context.Context, workspace string, plan contracts.CatalogPlan, params map[string]any) (publish.Input, bool, error) {
	var entry contracts.CatalogEntryRef
	count := 0
	for _, item := range plan.Items {
		if item.Action != "publish" {
			continue
		}
		entry = item.Entry
		count++
	}
	if count == 0 {
		return publish.Input{}, false, nil
	}
	if count > 1 {
		return publish.Input{}, false, errors.New("PUBLISH_MULTIPLE_ACTIONS_UNSUPPORTED")
	}
	input, err := s.publishInput(ctx, workspace, entry, plan.PublishPreview.TargetSource.SourceID, str(params, "publishLocalPath"))
	if err != nil {
		return publish.Input{}, false, err
	}
	return input, true, nil
}

func (s *workspaceCatalog) publishInput(ctx context.Context, workspace string, ref contracts.CatalogEntryRef, targetID, localPath string) (publish.Input, error) {
	if ref.Kind == "case" && targetID == "" {
		targetID = s.sources.caseSource()
		if targetID == "" {
			return publish.Input{}, errors.New("PUBLISH_TARGET_SOURCE_REQUIRED")
		}
	}
	if targetID == "" {
		targetID = ref.SourceID
	}
	target, exists := s.sources.source(targetID)
	if !exists || !target.Supports(ref.Kind) || target.Publish == "" {
		return publish.Input{}, errors.New("PUBLISH_TARGET_SOURCE_NOT_FOUND")
	}
	if localPath != "" {
		if ref.SourceID != "" {
			return publish.Input{}, errors.New("PUBLISH_LOCAL_SOURCE_ID_REQUIRED")
		}
		var input publish.Input
		var err error
		switch ref.Kind {
		case "plugin":
			input, err = publish.LocalPluginDirectoryInput(ctx, localPath)
			if err != nil {
				return publish.Input{}, err
			}
		case "resource":
			input, err = publish.LocalResourceInput(localPath)
			if err != nil {
				return publish.Input{}, err
			}
		default:
			return publish.Input{}, errors.New("PUBLISH_LOCAL_KIND_UNSUPPORTED")
		}
		if ref.EntryID != "" && ref.EntryID != input.EntryID {
			return publish.Input{}, errors.New("PUBLISH_ENTRY_ID_MISMATCH")
		}
		return input.WithTarget(target)
	}
	if ref.Kind == "case" {
		input := publish.Input{Kind: publish.KindCase, EntryID: ref.EntryID}
		return input.WithTarget(target)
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
		var input publish.Input
		switch entry.Kind {
		case "plugin":
			input, err = publish.PluginDirectoryInput(entry.EntryID, entry.PackageRoot)
		case "resource":
			input, err = publish.ResourceInput(entry.EntryID, entry.Asset)
		default:
			return publish.Input{}, errors.New("PUBLISH_KIND_INVALID")
		}
		if err != nil {
			return publish.Input{}, err
		}
		return input.WithTarget(target)
	}
	return publish.Input{}, errors.New("PUBLISH_SOURCE_NOT_FOUND")
}

func (s *workspaceCatalog) workspaceCasePublishInput(ctx context.Context, workspaceID, entryID string, target extensions.GitSource) (publish.Input, []map[string]any, error) {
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
	})
	if err != nil {
		return publish.Input{}, nil, err
	}
	realCaseDir, err := filepath.EvalSymlinks(caseDir)
	if err != nil {
		return publish.Input{}, nil, err
	}
	collected := map[string]int{}
	for index, item := range collection.Files {
		collected[filepath.Clean(item.Source)] = index
		relative, err := filepath.Rel(realCaseDir, item.Source)
		if err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			collection.Files[index].Path = filepath.ToSlash(relative)
		}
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
	confirmations := make([]map[string]any, 0, len(collection.AuthorConfirmations))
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
	if err != nil {
		return publish.Input{}, nil, err
	}
	input, err = input.WithTarget(target)
	return input, confirmations, err
}

func (s *workspaceCatalog) workspacePublishInput(ctx context.Context, workspaceID string, input publish.Input) (publish.Input, []map[string]any, error) {
	if input.Kind != publish.KindCase {
		return input, []map[string]any{}, nil
	}
	target, _ := s.sources.source(input.TargetSource.SourceID)
	return s.workspaceCasePublishInput(ctx, workspaceID, input.EntryID, target)
}

func PreviewPublishInput(ctx context.Context, s *workspaceCatalog, workspaceID string, input publish.Input) (contracts.PublishPreview, error) {
	input, confirmations, err := s.workspacePublishInput(ctx, workspaceID, input)
	if err != nil {
		return contracts.PublishPreview{}, err
	}
	config := publish.Config{
		Repository:  input.TargetSource.Repository,
		Branch:      input.TargetSource.Branch,
		WorkspaceID: workspaceID,
		Environment: publish.NewWorkspaceEnvironment(s.Store),
	}
	preview, err := publish.PreviewPublish(ctx, config, input)
	if err != nil {
		return contracts.PublishPreview{}, err
	}
	preview.Contract.AuthorConfirmations = confirmations
	return preview.Contract, nil
}

func ApplyPublishInput(ctx context.Context, s *workspaceCatalog, workspaceID string, input publish.Input) (*contracts.PublishResult, error) {
	input, confirmations, err := s.workspacePublishInput(ctx, workspaceID, input)
	if err != nil {
		return nil, err
	}
	if len(confirmations) != 0 {
		values := make([]string, 0, len(confirmations))
		for _, confirmation := range confirmations {
			values = append(values, fmt.Sprintf("%s:%v %v", confirmation["file"], confirmation["line"], confirmation["reason"]))
		}
		return nil, fmt.Errorf("PUBLISH_AUTHOR_CONFIRMATION_REQUIRED: %s", strings.Join(values, " | "))
	}
	config := publish.Config{
		Repository:  input.TargetSource.Repository,
		Branch:      input.TargetSource.Branch,
		WorkspaceID: workspaceID,
		Environment: publish.NewWorkspaceEnvironment(s.Store),
	}
	preview, err := publish.PreviewPublish(ctx, config, input)
	if err != nil {
		return nil, err
	}
	result, err := publish.Publish(ctx, config, preview, input)
	if err != nil {
		return nil, err
	}
	return &result.Contract, nil
}
