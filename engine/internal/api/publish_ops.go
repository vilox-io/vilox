package api

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"dev.vilox/engine/internal/casepkg"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/extensions"
	"dev.vilox/engine/internal/publish"
)

func hasPublishAction(items []contracts.CatalogPlanItem) bool {
	for _, item := range items {
		if item.Action == "publish" {
			return true
		}
	}
	return false
}

func (s *Server) catalogPublishInput(ctx context.Context, plan contracts.CatalogPlan, params ...map[string]any) (publish.Input, bool, error) {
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
	var localPath string
	if len(params) != 0 {
		localPath = str(params[0], "publishLocalPath")
	}
	input, err := s.publishInput(ctx, entry, plan.PublishPreview.TargetSource, localPath)
	if err != nil {
		return publish.Input{}, false, err
	}
	return input, true, nil
}

func (s *Server) publishInput(ctx context.Context, ref contracts.CatalogEntryRef, target contracts.CatalogSource, localPath string) (publish.Input, error) {
	if localPath != "" && ref.SourceID == "" {
		return s.localPluginPublishInput(ctx, ref, target, localPath)
	}
	catalog, err := s.catalog(ctx)
	if err != nil {
		return publish.Input{}, err
	}
	sourceByID := map[string]*extensions.CatalogSource{}
	for sourceIndex := range catalog.Sources {
		sourceByID[catalog.Sources[sourceIndex].ID] = &catalog.Sources[sourceIndex]
	}
	if ref.Kind == "case" {
		resolved, err := resolvePublishTarget(ref.Kind, ref.EntryID, target, sourceByID)
		if err != nil {
			return publish.Input{}, err
		}
		if !extensions.RelativePath(ref.EntryID) || filepath.Base(ref.EntryID) != ref.EntryID {
			return publish.Input{}, errors.New("PUBLISH_ENTRY_ID_INVALID")
		}
		return publish.Input{Kind: publish.KindCase, EntryID: ref.EntryID, TargetSource: resolved}, nil
	}
	var entry *extensions.CatalogEntry
	var source *extensions.CatalogSource
	for i := range catalog.Entries {
		value := &catalog.Entries[i]
		if value.SourceID == ref.SourceID && value.Kind == ref.Kind && value.EntryID == ref.EntryID {
			entry = value
			source = sourceByID[value.SourceID]
			break
		}
	}
	if entry == nil {
		return publish.Input{}, errors.New("PUBLISH_SOURCE_NOT_FOUND")
	}
	if target.SourceID == "" {
		if source == nil {
			return publish.Input{}, errors.New("PUBLISH_TARGET_SOURCE_NOT_FOUND")
		}
		target = catalogTargetSource(*entry, *source)
	}
	sourceRoot := filepath.Join(s.catalogCacheRoot(), entry.SourceID)
	var input publish.Input
	switch entry.Kind {
	case "case":
		if !extensions.RelativePath(entry.EntryID) || filepath.Base(entry.EntryID) != entry.EntryID {
			return publish.Input{}, errors.New("PUBLISH_ENTRY_ID_INVALID")
		}
		root := filepath.Join(sourceRoot, "cases", entry.EntryID)
		manifest, err := casepkg.LoadManifest(root)
		if err != nil {
			return publish.Input{}, err
		}
		if manifest.ID != entry.EntryID {
			return publish.Input{}, errors.New("PUBLISH_ENTRY_ID_MISMATCH")
		}
		digest, err := casepkg.ContentDigest(root)
		if err != nil {
			return publish.Input{}, err
		}
		input, err = publish.CasePackageInput(casepkg.PackageResult{
			Dir:      root,
			Digest:   digest,
			Manifest: manifest,
		})
		if err != nil {
			return publish.Input{}, err
		}
	case "plugin":
		root, err := catalogPackageRoot(sourceRoot, *entry)
		if err != nil {
			return publish.Input{}, err
		}
		input, err = publish.PluginDirectoryInput(entry.EntryID, root)
		if err != nil {
			return publish.Input{}, err
		}
	case "resource":
		if !extensions.RelativePath(entry.EntryID) || filepath.Base(entry.EntryID) != entry.EntryID {
			return publish.Input{}, errors.New("PUBLISH_ENTRY_ID_INVALID")
		}
		contentPath := filepath.Join(sourceRoot, "resources", entry.EntryID+".json")
		info, err := os.Lstat(contentPath)
		if err != nil {
			return publish.Input{}, fmt.Errorf("PUBLISH_RESOURCE_SOURCE_NOT_FOUND: %w", err)
		}
		if !info.Mode().IsRegular() {
			return publish.Input{}, errors.New("PUBLISH_SOURCE_PATH_INVALID")
		}
		content, err := os.ReadFile(contentPath)
		if err != nil {
			return publish.Input{}, err
		}
		input, err = publish.ResourceInput(entry.EntryID, content)
		if err != nil {
			return publish.Input{}, err
		}
	default:
		return publish.Input{}, errors.New("PUBLISH_KIND_INVALID")
	}
	input.TargetSource = target
	return input, nil
}

func (s *Server) localPluginPublishInput(ctx context.Context, ref contracts.CatalogEntryRef, target contracts.CatalogSource, localPath string) (publish.Input, error) {
	if ref.Kind != "plugin" {
		return publish.Input{}, errors.New("PUBLISH_LOCAL_PLUGIN_REQUIRED")
	}
	input, err := publish.LocalPluginDirectoryInput(ctx, localPath)
	if err != nil {
		return publish.Input{}, err
	}
	if ref.EntryID != "" && ref.EntryID != input.EntryID {
		return publish.Input{}, errors.New("PUBLISH_ENTRY_ID_MISMATCH")
	}
	if target.SourceID == "" {
		target, err = resolvePublishTarget(ref.Kind, input.EntryID, target, presetPublishSourcesByID())
		if err != nil {
			return publish.Input{}, err
		}
	}
	input.TargetSource = target
	return input, nil
}

func presetPublishSourcesByID() map[string]*extensions.CatalogSource {
	out := map[string]*extensions.CatalogSource{}
	for _, spec := range presetCatalogSources() {
		branch := spec.Ref
		if branch == "" {
			branch = "main"
		}
		out[spec.ID] = &extensions.CatalogSource{
			ID:         spec.ID,
			Name:       spec.Name,
			Kind:       spec.Kind,
			Repository: spec.Repository,
			Ref:        branch,
		}
	}
	return out
}

func catalogTargetSource(entry extensions.CatalogEntry, source extensions.CatalogSource) contracts.CatalogSource {
	target := contracts.CatalogSource{
		SourceID:   source.ID,
		Repository: source.Repository,
		Branch:     source.Ref,
		Enabled:    true,
	}
	switch entry.Kind {
	case "case":
		target.Kind = "gitlab-cases"
		target.ManifestPath = "cases/" + entry.EntryID + "/case.json"
	case "resource":
		target.Kind = "gitlab-resources"
		target.ManifestPath = "resources/" + entry.EntryID + ".json"
	case "plugin":
		target.Kind = "vilox-native"
		target.ManifestPath = "plugins/" + entry.EntryID
	}
	return target
}

func resolvePublishTarget(kind, entryID string, target contracts.CatalogSource, sourceByID map[string]*extensions.CatalogSource) (contracts.CatalogSource, error) {
	if target.SourceID != "" {
		return target, nil
	}
	for _, spec := range presetCatalogSources() {
		if spec.Kind != kind {
			continue
		}
		accepts := false
		for _, published := range spec.Publishes {
			if published == kind {
				accepts = true
			}
		}
		if !accepts {
			continue
		}
		source, exists := sourceByID[spec.ID]
		if !exists {
			continue
		}
		entry := extensions.CatalogEntry{}
		entry.Kind = kind
		entry.EntryID = entryID
		return catalogTargetSource(entry, *source), nil
	}
	return contracts.CatalogSource{}, errors.New("PUBLISH_TARGET_SOURCE_NOT_FOUND")
}

func catalogPackageRoot(sourceRoot string, entry extensions.CatalogEntry) (string, error) {
	if len(entry.Variants) != 1 {
		return "", errors.New("PUBLISH_SOURCE_AMBIGUOUS")
	}
	variant := entry.Variants[0]
	if variant.Unreadable != "" || variant.Directory == "" {
		return "", errors.New("PUBLISH_SOURCE_NOT_FOUND")
	}
	if !extensions.RelativePath(variant.Directory) {
		return "", errors.New("PUBLISH_SOURCE_PATH_INVALID")
	}
	return filepath.Join(sourceRoot, filepath.FromSlash(variant.Directory)), nil
}

func (s *Server) workspaceCasePublishInput(ctx context.Context, workspaceID, entryID string, target contracts.CatalogSource) (publish.Input, []map[string]any, error) {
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
	input.TargetSource = target
	return input, confirmations, nil
}

func (s *Server) workspacePublishInput(ctx context.Context, workspaceID string, input publish.Input) (publish.Input, []map[string]any, error) {
	if input.Kind != publish.KindCase {
		return input, []map[string]any{}, nil
	}
	return s.workspaceCasePublishInput(ctx, workspaceID, input.EntryID, input.TargetSource)
}

func PreviewPublishInput(ctx context.Context, s *Server, workspaceID string, input publish.Input) (contracts.PublishPreview, error) {
	input, confirmations, err := s.workspacePublishInput(ctx, workspaceID, input)
	if err != nil {
		return contracts.PublishPreview{}, err
	}
	config := publish.Config{
		Workspace:   s.Store,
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

func ApplyPublishInput(ctx context.Context, s *Server, workspaceID string, input publish.Input) (*contracts.PublishResult, error) {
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
		Workspace:   s.Store,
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
