package api

import (
	"context"
	"errors"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/extensions"
)

// catalogOperation dispatches catalog.* methods. list/get/check are served by
// catalog.go from the unified source catalog; plan/apply mutate workspace
// selection through the extensions manager.
func (s *Server) catalogOperation(ctx context.Context, r contracts.APIRequest) (any, error) {
	s.CatalogSources.operations.Lock()
	defer s.CatalogSources.operations.Unlock()
	switch r.Method {
	case "catalog.list":
		return s.catalogList(ctx, r)
	case "catalog.sources":
		return s.catalogSources(ctx, r)
	case "catalog.source.add":
		return s.catalogSourceAdd(ctx, r)
	case "catalog.source.remove":
		return s.catalogSourceRemove(ctx, r)
	case "catalog.caseSource.get":
		return s.catalogCaseSourceGet(ctx, r)
	case "catalog.caseSource.set":
		return s.catalogCaseSourceSet(ctx, r)
	case "catalog.get":
		return s.catalogGet(ctx, r)
	case "catalog.check":
		return s.catalogCheck(ctx, r)
	case "catalog.plan":
		return s.catalogPlan(ctx, r)
	case "catalog.apply":
		return s.catalogApply(ctx, r)
	default:
		return nil, errors.New("UNKNOWN_METHOD")
	}
}

// workspaceCatalogInput resolves requested plan items into the package input
// the workspace planner needs: which already-published package provides each
// entry, the plugin ID it installs as, and the target version. Entries that
// cannot be resolved surface as missing-permission or conflict entries in the
// resulting plan rather than failing the whole plan.
func (s *Server) workspaceCatalogInput(ctx context.Context, workspace string, requested contracts.CatalogPlan) (extensions.WorkspaceCatalogInput, error) {
	catalog, err := s.catalog(ctx)
	if err != nil {
		return extensions.WorkspaceCatalogInput{}, err
	}
	input := extensions.WorkspaceCatalogInput{}
	for _, item := range requested.Items {
		if item.Action == "publish" || item.Action == "remove" {
			continue
		}
		if !s.CatalogSources.visible(workspace, item.Entry.Kind, item.Entry.SourceID) {
			return extensions.WorkspaceCatalogInput{}, errors.New("CATALOG_WORKSPACE_CASE_SOURCE_MISMATCH")
		}
		for _, entry := range catalog.Entries {
			if entry.SourceID == item.Entry.SourceID && entry.Kind == item.Entry.Kind && entry.EntryID == item.Entry.EntryID {
				value := extensions.WorkspaceCatalogPackage{
					Entry:    item.Entry,
					PluginID: entry.EntryID,
					Version:  entry.Version,
					Digest:   entry.Revision,
				}
				for _, variant := range entry.Variants {
					if variant.Host == extensions.CatalogHostVilox && variant.Digest != "" {
						value.Digest = variant.Digest
						break
					}
				}
				if entry.Kind == "case" || entry.Kind == "plugin" {
					value.Source = entry.PackageRoot
				}
				input.Packages = append(input.Packages, value)
				break
			}
		}
	}
	return input, nil
}

func (s *Server) catalogPlan(ctx context.Context, r contracts.APIRequest) (any, error) {
	x := r.Params
	var requested contracts.CatalogPlan
	if raw := x["plan"]; raw != nil {
		var derr error
		requested, derr = decodeParams[contracts.CatalogPlan](raw)
		if derr != nil {
			return nil, derr
		}
	} else {
		// Allow a bare items/bindings payload as the plan itself.
		var derr error
		requested, derr = decodeParams[contracts.CatalogPlan](x)
		if derr != nil {
			return nil, derr
		}
	}
	input, err := s.workspaceCatalogInput(ctx, r.WorkspaceID, requested)
	if err != nil {
		return nil, err
	}
	m := extensions.Manager{Root: s.Store.Root, WorkspaceStore: s.Store}
	plan, err := m.CatalogPlan(ctx, r.WorkspaceID, requested, input)
	if err != nil {
		return nil, err
	}
	if hasPublishAction(requested.Items) {
		publishInput, found, err := s.catalogPublishInput(ctx, r.WorkspaceID, requested, r.Params)
		if err != nil {
			return nil, err
		}
		if !found {
			return nil, errors.New("PUBLISH_SOURCE_NOT_FOUND")
		}
		plan.PublishPreview, err = PreviewPublishInput(ctx, s, r.WorkspaceID, publishInput)
		if err != nil {
			return nil, err
		}
	}
	return plan, nil
}

func (s *Server) catalogApply(ctx context.Context, r contracts.APIRequest) (any, error) {
	x := r.Params
	var requested contracts.CatalogPlan
	if raw := x["plan"]; raw != nil {
		var derr error
		requested, derr = decodeParams[contracts.CatalogPlan](raw)
		if derr != nil {
			return nil, derr
		}
	} else {
		var derr error
		requested, derr = decodeParams[contracts.CatalogPlan](x)
		if derr != nil {
			return nil, derr
		}
	}
	input, err := s.workspaceCatalogInput(ctx, r.WorkspaceID, requested)
	if err != nil {
		return nil, err
	}
	publishInput, publish, err := s.catalogPublishInput(ctx, r.WorkspaceID, requested, r.Params)
	if err != nil {
		return nil, err
	}
	m := extensions.Manager{Root: s.Store.Root, WorkspaceStore: s.Store}
	m.CompileProgress = func(entryID, phase, detail string) {
		_ = s.Store.Append(ctx, r.WorkspaceID, "catalog.install.progress", entryID, map[string]any{
			"type": "catalog.install.progress", "workspaceId": r.WorkspaceID, "entryId": entryID, "phase": phase, "detail": detail,
		})
	}
	if len(requested.Bindings) > 0 {
		if s.Resources == nil {
			return nil, errors.New("RESOURCE_MANAGER_UNAVAILABLE")
		}
		for index, binding := range requested.Bindings {
			mounted, err := s.Resources.Mount(ctx, r.WorkspaceID, binding)
			if err != nil {
				return nil, err
			}
			requested.Bindings[index] = mounted.Binding
		}
	}
	plan, err := m.CatalogApply(ctx, r.WorkspaceID, requested, input.Packages)
	if err != nil {
		return nil, err
	}
	var publishResult *contracts.PublishResult
	if publish {
		publishResult, err = ApplyPublishInput(ctx, s, r.WorkspaceID, publishInput)
		if err != nil {
			return nil, err
		}
		plan.PublishPreview = requested.PublishPreview
	}
	s.refreshCatalog()
	result := map[string]any{"plan": plan}
	if publishResult != nil {
		result["publishResult"] = publishResult
	}
	return result, nil
}
