package api

import (
	"context"
	"errors"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/envvars"
	"github.com/vilox-io/vilox/engine/internal/extensions"
	"github.com/vilox-io/vilox/engine/internal/resources"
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

func (s *Server) workspaceCatalogInput(ctx context.Context, workspace string, requested *contracts.CatalogPlan, applying bool) (extensions.WorkspaceCatalogInput, error) {
	catalog, err := s.catalog(ctx)
	if err != nil {
		return extensions.WorkspaceCatalogInput{}, err
	}
	manager := extensions.Manager{WorkspaceID: workspace, Root: s.Store.Root, WorkspaceStore: s.Store}
	manager.Env = func(ctx context.Context) (map[string]string, error) {
		return (&envvars.Service{Store: s.Store}).Resolve(ctx, workspace)
	}
	input, err := manager.ResolveDependencies(ctx, workspace, catalog, requested, applying)
	if err != nil {
		return extensions.WorkspaceCatalogInput{}, err
	}
	for _, pkg := range input.Packages {
		if !s.CatalogSources.visible(workspace, pkg.Entry.Kind, pkg.Entry.SourceID) {
			return extensions.WorkspaceCatalogInput{}, errors.New("CATALOG_WORKSPACE_CASE_SOURCE_MISMATCH")
		}
	}
	return input, nil
}

func requestedCatalogPlan(params map[string]any) (contracts.CatalogPlan, error) {
	if raw := params["plan"]; raw != nil {
		return decodeParams[contracts.CatalogPlan](raw)
	}
	return decodeParams[contracts.CatalogPlan](params)
}

func (s *Server) catalogPlan(ctx context.Context, r contracts.APIRequest) (any, error) {
	requested, err := requestedCatalogPlan(r.Params)
	if err != nil {
		return nil, err
	}
	input, err := s.workspaceCatalogInput(ctx, r.WorkspaceID, &requested, false)
	if err != nil {
		return nil, err
	}
	if len(requested.Bindings) > 0 && s.Resources == nil {
		return nil, errors.New("RESOURCE_MANAGER_UNAVAILABLE")
	}
	for i, binding := range requested.Bindings {
		preview, err := s.Resources.PreviewMount(ctx, r.WorkspaceID, binding)
		if err != nil {
			return nil, err
		}
		requested.Bindings[i] = preview.Binding
	}
	m := extensions.Manager{Root: s.Store.Root, WorkspaceStore: s.Store}
	plan, err := m.CatalogPlan(ctx, requested, input)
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
	requested, err := requestedCatalogPlan(r.Params)
	if err != nil {
		return nil, err
	}
	input, err := s.workspaceCatalogInput(ctx, r.WorkspaceID, &requested, true)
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
	var mounts []resources.Mount
	var removed []contracts.CatalogEntryRef
	for _, item := range requested.Items {
		if item.Action == "remove" && item.Entry.Kind == "resource" {
			removed = append(removed, item.Entry)
		}
	}
	if (len(requested.Bindings) > 0 || len(removed) > 0) && s.Resources == nil {
		return nil, errors.New("RESOURCE_MANAGER_UNAVAILABLE")
	}
	for i, binding := range requested.Bindings {
		mounted, err := s.Resources.PrepareMount(ctx, r.WorkspaceID, binding)
		if err != nil {
			return nil, err
		}
		requested.Bindings[i] = mounted.Binding
		mounts = append(mounts, mounted)
	}
	applyResources := func(commit func() error) error {
		if len(mounts) == 0 && len(removed) == 0 {
			return commit()
		}
		return s.Resources.ApplyBindings(r.WorkspaceID, mounts, removed, commit)
	}
	plan, err := m.CatalogApply(ctx, requested, input, applyResources)
	if err != nil {
		return nil, err
	}
	_ = s.Store.Append(context.WithoutCancel(ctx), r.WorkspaceID, "plugin.inventory.changed", "", nil)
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
