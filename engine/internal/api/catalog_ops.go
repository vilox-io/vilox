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
func (s *workspaceCatalog) dispatchCatalog(ctx context.Context, r contracts.APIRequest) (any, error) {
	switch r.Method {
	case "catalog.list":
		return s.catalogList(ctx, r)
	case "catalog.sources":
		return s.catalogSources(ctx, r)
	case "catalog.source.preview":
		return s.catalogSourcePreview(ctx, r)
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

func (s *workspaceCatalog) workspaceCatalogInput(ctx context.Context, workspace string, requested *contracts.CatalogPlan, applying bool) (extensions.WorkspaceCatalogInput, error) {
	readSource := func(id string) (extensions.Catalog, error) {
		return s.sources.read(ctx, id, false)
	}
	manager := extensions.Manager{WorkspaceID: workspace, Root: s.Store.Root, WorkspaceStore: s.Store}
	manager.Env = func(ctx context.Context) (map[string]string, error) {
		return (&envvars.Service{Store: s.Store}).Resolve(ctx, workspace)
	}
	return manager.ResolveDependencies(ctx, workspace, readSource, requested, applying)
}

// A remote commit and a workspace selection cannot be committed atomically.
// Require separate plans before dependency resolution or mount preparation.
func requestedCatalogPlan(params map[string]any) (contracts.CatalogPlan, bool, error) {
	raw, applying := params["plan"]
	if !applying {
		raw = params
	}
	plan, err := decodeParams[contracts.CatalogPlan](raw)
	if err != nil {
		return contracts.CatalogPlan{}, false, err
	}
	for _, item := range plan.Items {
		if item.Action != "publish" {
			continue
		}
		if len(plan.Items) != 1 || len(plan.Bindings) != 0 {
			return contracts.CatalogPlan{}, false, errors.New("PUBLISH_SEPARATE_PLAN_REQUIRED")
		}
		if applying && plan.PublishPreview.TargetSource.SourceID == "" {
			return contracts.CatalogPlan{}, false, errors.New("PUBLISH_PREVIEW_REQUIRED")
		}
		return plan, true, nil
	}
	if plan.PublishPreview.TargetSource.SourceID != "" || params["publishLocalPath"] != nil || params["publishTargetSourceId"] != nil {
		return contracts.CatalogPlan{}, false, errors.New("PUBLISH_ACTION_REQUIRED")
	}
	return plan, false, nil
}

func (s *workspaceCatalog) catalogPlan(ctx context.Context, r contracts.APIRequest) (any, error) {
	requested, publishing, err := requestedCatalogPlan(r.Params)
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
	if publishing {
		preview, err := s.publishPreview(ctx, r.WorkspaceID, plan.Items[0].Entry,
			str(r.Params, "publishTargetSourceId"), str(r.Params, "publishLocalPath"), nil)
		if err != nil {
			return nil, err
		}
		plan.PublishPreview = preview.Contract
	}
	return plan, nil
}

func (s *workspaceCatalog) catalogApply(ctx context.Context, r contracts.APIRequest) (any, error) {
	requested, publishing, err := requestedCatalogPlan(r.Params)
	if err != nil {
		return nil, err
	}
	if publishing {
		return s.applyPublish(ctx, r.WorkspaceID, requested)
	}
	input, err := s.workspaceCatalogInput(ctx, r.WorkspaceID, &requested, true)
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
	return map[string]any{"plan": plan}, nil
}
