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
	case "catalog.referenceChanges":
		return s.catalogReferenceChanges(ctx, r)
	case "catalog.publishStatus":
		return s.catalogPublishStatus(ctx, r)
	case "catalog.plan":
		return s.catalogPlan(ctx, r)
	case "catalog.apply":
		return s.catalogApply(ctx, r)
	default:
		return nil, errors.New("UNKNOWN_METHOD")
	}
}

func (s *workspaceCatalog) workspaceCatalogInput(ctx context.Context, workspace string, requested *contracts.CatalogPlan, applying bool) (extensions.Manager, extensions.WorkspaceCatalogInput, error) {
	readSource := func(id string) (extensions.Catalog, error) {
		return s.sources.read(ctx, id, false)
	}
	manager := s.workspaceExtensions(workspace)
	input, err := manager.ResolveDependencies(ctx, workspace, readSource, requested, applying)
	return manager, input, err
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
	m, input, err := s.workspaceCatalogInput(ctx, r.WorkspaceID, &requested, false)
	if err != nil {
		return nil, err
	}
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

func (s *workspaceCatalog) authorizeCatalogApply(plan contracts.CatalogPlan) error {
	if s.caller.IsOperator() {
		return nil
	}
	for _, item := range plan.Items {
		if item.Action == "publish" || item.Entry.Kind == "plugin" && (item.Action == "install" || item.Action == "upgrade") {
			return errors.New("HUMAN_REQUIRED")
		}
	}
	return nil
}

func (s *workspaceCatalog) catalogApply(ctx context.Context, r contracts.APIRequest) (any, error) {
	requested, publishing, err := requestedCatalogPlan(r.Params)
	if err != nil {
		return nil, err
	}
	// Reject explicit writes before reading sources. CatalogApply also checks
	// the effective actions after resolving the current workspace selection.
	if err := s.authorizeCatalogApply(requested); err != nil {
		return nil, err
	}
	if publishing {
		return s.applyPublish(ctx, r.WorkspaceID, requested)
	}
	m, input, err := s.workspaceCatalogInput(ctx, r.WorkspaceID, &requested, true)
	if err != nil {
		return nil, err
	}
	m.CompileProgress = func(entryID, phase, detail string) {
		_ = s.Store.Append(ctx, r.WorkspaceID, "catalog.install.progress", entryID, map[string]any{
			"type": "catalog.install.progress", "workspaceId": r.WorkspaceID, "entryId": entryID, "phase": phase, "detail": detail,
		})
	}
	plan, err := m.CatalogApply(ctx, requested, input, s.authorizeCatalogApply)
	if err != nil {
		return nil, err
	}
	_ = s.Store.Append(context.WithoutCancel(ctx), r.WorkspaceID, "plugin.inventory.changed", "", nil)
	return map[string]any{"plan": plan}, nil
}
