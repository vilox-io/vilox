package api

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/extensions"
	"dev.vilox/engine/internal/store"
)

const agentPackageSelectionPolicyKey = "extensionSelection"

type agentPackageCatalogSource struct {
	entry extensions.CatalogEntry
	root  string
}

type agentPackageApplyOperation struct {
	source agentPackageCatalogSource
	item   contracts.CatalogPlanItem
}

func (s *Server) catalogGetWithAgentPackages(ctx context.Context, r contracts.APIRequest) (any, error) {
	value, err := s.catalogGet(ctx, r)
	if err != nil {
		return nil, err
	}
	detail, ok := value.(contracts.CatalogEntryDetail)
	if !ok {
		return value, nil
	}
	catalog, err := s.catalog(ctx)
	if err != nil {
		return nil, err
	}
	entry, found := catalogEntryByRef(catalog, contracts.CatalogEntryRef{
		SourceID: detail.SourceID,
		Kind:     detail.Kind,
		EntryID:  detail.EntryID,
	})
	if !found {
		return detail, nil
	}
	workspaceRoot := ""
	workspaceEntryFound := false
	if r.WorkspaceID != "" {
		workspace, _, selection, err := s.loadWorkspaceSelection(ctx, r.WorkspaceID)
		if err != nil {
			return nil, err
		}
		workspaceRoot = workspace.Root
		current, installed := workspaceEntryByRef(selection, contracts.CatalogEntryRef{
			SourceID: detail.SourceID,
			Kind:     detail.Kind,
			EntryID:  detail.EntryID,
		})
		if installed {
			workspaceEntryFound = true
			detail.Revision = current.Entry.Revision
			if current.Entry.Version != "" {
				detail.Version = current.Entry.Version
			}
			workspace := map[string]any{
				"workspaceId":       r.WorkspaceID,
				"installedRevision": detail.Revision,
				"enabled":           current.Enabled,
			}
			if current.InstallBaseline != "" {
				workspace["installBaseline"] = current.InstallBaseline
			}
			if detail.Metadata == nil {
				detail.Metadata = map[string]any{}
			}
			detail.Metadata["workspace"] = workspace
		}
	}
	if _, agentPackage, err := s.agentPackageSource(entry); err != nil {
		return nil, err
	} else if !agentPackage {
		return detail, nil
	}
	if r.WorkspaceID != "" && !workspaceEntryFound {
		return detail, nil
	}
	installed, found, err := s.agentPackageInstallation(ctx, entry.SourceID, entry.EntryID)
	if err != nil {
		return nil, err
	}
	if !found {
		return detail, nil
	}
	if r.WorkspaceID != "" && !sameWorkspace(workspaceRoot, installed.Workspace) {
		return detail, nil
	}
	report, err := extensions.CheckAgentPackageDependencies(ctx, installed.Directory, extensions.AgentPackageDependencyOptions{})
	if err != nil {
		return nil, err
	}
	detail.Dependencies = []map[string]any{{
		"type":              "agent-package",
		"displayName":       detail.DisplayName,
		"entryId":           detail.EntryID,
		"installedRevision": installed.Revision,
		"contentDigest":     installed.ContentDigest,
		"packageState":      report.PackageState,
		"bundledClis":       report.BundledCLIs,
		"externalClis":      report.ExternalCLIs,
		"account":           report.Account,
		"hosts":             installed.Hosts,
	}}
	if r.WorkspaceID != "" {
		workspace, _ := detail.Metadata["workspace"].(map[string]any)
		workspace["hosts"] = installed.Hosts
	}
	return detail, nil
}

func (s *Server) catalogPlanWithAgentPackages(ctx context.Context, r contracts.APIRequest) (any, error) {
	requested, err := catalogPlanParam(r)
	if err != nil {
		return nil, err
	}
	_, nativeRequested, agentSources, err := s.splitCatalogPlan(ctx, requested)
	if err != nil {
		return nil, err
	}
	if len(agentSources) == 0 {
		return s.catalogPlan(ctx, r)
	}
	nativePlan, err := s.planNativeCatalogItems(ctx, r, nativeRequested)
	if err != nil {
		return nil, err
	}
	agentPlan, _, err := s.planAgentPackageItems(ctx, r.WorkspaceID, requested, agentSources)
	if err != nil {
		return nil, err
	}
	return mergeCatalogPlans(requested, nativePlan, agentPlan), nil
}

func (s *Server) catalogApplyWithAgentPackages(ctx context.Context, r contracts.APIRequest) (any, error) {
	requested, err := catalogPlanParam(r)
	if err != nil {
		return nil, err
	}
	_, nativeRequested, agentSources, err := s.splitCatalogPlan(ctx, requested)
	if err != nil {
		return nil, err
	}
	if len(agentSources) == 0 {
		return s.catalogApply(ctx, r)
	}
	nativePlan, publishResult, err := s.applyNativeCatalogItems(ctx, r, nativeRequested)
	if err != nil {
		return nil, err
	}
	agentPlan, err := s.applyAgentPackageItems(ctx, r.WorkspaceID, requested, agentSources)
	if err != nil {
		return nil, err
	}
	result := map[string]any{"plan": mergeCatalogPlans(requested, nativePlan, agentPlan)}
	if publishResult != nil {
		result["publishResult"] = publishResult
	}
	s.refreshCatalog()
	return result, nil
}

func (s *Server) splitCatalogPlan(ctx context.Context, requested contracts.CatalogPlan) (extensions.Catalog, contracts.CatalogPlan, map[string]agentPackageCatalogSource, error) {
	catalog, err := s.catalog(ctx)
	if err != nil {
		return extensions.Catalog{}, contracts.CatalogPlan{}, nil, err
	}
	agentSources := map[string]agentPackageCatalogSource{}
	nativeRequested := requested
	nativeRequested.Items = []contracts.CatalogPlanItem{}
	for _, item := range requested.Items {
		if item.Action == "publish" {
			nativeRequested.Items = append(nativeRequested.Items, item)
			continue
		}
		entry, found := catalogEntryByRef(catalog, item.Entry)
		if !found {
			nativeRequested.Items = append(nativeRequested.Items, item)
			continue
		}
		source, agentPackage, err := s.agentPackageSource(entry)
		if err != nil {
			return extensions.Catalog{}, contracts.CatalogPlan{}, nil, err
		}
		if !agentPackage {
			nativeRequested.Items = append(nativeRequested.Items, item)
			continue
		}
		key := workspaceCatalogEntryKey(item.Entry)
		if _, duplicate := agentSources[key]; duplicate {
			return extensions.Catalog{}, contracts.CatalogPlan{}, nil, errors.New("CATALOG_PLAN_DUPLICATE_ENTRY")
		}
		agentSources[key] = source
	}
	for _, source := range agentSources {
		if _, err = extensions.ParseAgentPackage(source.root); err != nil {
			return extensions.Catalog{}, contracts.CatalogPlan{}, nil, err
		}
	}
	return catalog, nativeRequested, agentSources, nil
}

func (s *Server) planNativeCatalogItems(ctx context.Context, r contracts.APIRequest, requested contracts.CatalogPlan) (contracts.CatalogPlan, error) {
	if len(requested.Items) == 0 {
		plan := contracts.CatalogPlan{
			Items:    []contracts.CatalogPlanItem{},
			Bindings: append([]contracts.ResourceBinding(nil), requested.Bindings...),
		}
		if plan.Bindings == nil {
			plan.Bindings = []contracts.ResourceBinding{}
		}
		return plan, nil
	}
	nativeRequest := r
	nativeRequest.Params = map[string]any{"plan": requested}
	value, err := s.catalogPlan(ctx, nativeRequest)
	if err != nil {
		return contracts.CatalogPlan{}, err
	}
	plan, ok := value.(contracts.CatalogPlan)
	if !ok {
		return contracts.CatalogPlan{}, errors.New("CATALOG_PLAN_RESULT_INVALID")
	}
	return plan, nil
}

func mergeCatalogPlans(requested, nativePlan, agentPlan contracts.CatalogPlan) contracts.CatalogPlan {
	nativeItems := map[string]contracts.CatalogPlanItem{}
	for _, item := range nativePlan.Items {
		nativeItems[workspaceCatalogEntryKey(item.Entry)] = item
	}
	agentItems := map[string]contracts.CatalogPlanItem{}
	for _, item := range agentPlan.Items {
		agentItems[workspaceCatalogEntryKey(item.Entry)] = item
	}
	combined := requested
	combined.Items = make([]contracts.CatalogPlanItem, 0, len(requested.Items))
	combined.Bindings = agentPlan.Bindings
	if nativePlan.Bindings != nil {
		combined.Bindings = nativePlan.Bindings
	}
	combined.PublishPreview = nativePlan.PublishPreview
	for _, requestedItem := range requested.Items {
		key := workspaceCatalogEntryKey(requestedItem.Entry)
		if item, found := agentItems[key]; found {
			combined.Items = append(combined.Items, item)
			continue
		}
		combined.Items = append(combined.Items, nativeItems[key])
	}
	return combined
}

func (s *Server) applyNativeCatalogItems(ctx context.Context, r contracts.APIRequest, requested contracts.CatalogPlan) (contracts.CatalogPlan, *contracts.PublishResult, error) {
	if len(requested.Items) == 0 {
		plan := contracts.CatalogPlan{
			Items:    []contracts.CatalogPlanItem{},
			Bindings: append([]contracts.ResourceBinding(nil), requested.Bindings...),
		}
		if plan.Bindings == nil {
			plan.Bindings = []contracts.ResourceBinding{}
		}
		return plan, nil, nil
	}
	nativeRequest := r
	nativeRequest.Params = map[string]any{"plan": requested}
	value, err := s.catalogApply(ctx, nativeRequest)
	if err != nil {
		return contracts.CatalogPlan{}, nil, err
	}
	result, ok := value.(map[string]any)
	if !ok {
		return contracts.CatalogPlan{}, nil, errors.New("CATALOG_APPLY_RESULT_INVALID")
	}
	plan, ok := result["plan"].(contracts.CatalogPlan)
	if !ok {
		return contracts.CatalogPlan{}, nil, errors.New("CATALOG_APPLY_RESULT_INVALID")
	}
	publishResult, _ := result["publishResult"].(*contracts.PublishResult)
	return plan, publishResult, nil
}

func (s *Server) planAgentPackageItems(
	ctx context.Context,
	workspaceID string,
	requested contracts.CatalogPlan,
	sources map[string]agentPackageCatalogSource,
) (contracts.CatalogPlan, []agentPackageApplyOperation, error) {
	_, _, selection, err := s.loadWorkspaceSelection(ctx, workspaceID)
	if err != nil {
		return contracts.CatalogPlan{}, nil, err
	}
	installed, err := (extensions.AgentPackageManager{Root: s.Store.Root}).List()
	if err != nil {
		return contracts.CatalogPlan{}, nil, err
	}
	operations := []agentPackageApplyOperation{}
	plan := contracts.CatalogPlan{
		Items:    make([]contracts.CatalogPlanItem, 0, len(sources)),
		Bindings: append([]contracts.ResourceBinding(nil), requested.Bindings...),
	}
	if plan.Bindings == nil {
		plan.Bindings = []contracts.ResourceBinding{}
	}
	for _, requestedItem := range requested.Items {
		source, found := sources[workspaceCatalogEntryKey(requestedItem.Entry)]
		if !found {
			continue
		}
		switch requestedItem.Action {
		case "install", "mount", "upgrade", "remove":
		default:
			return contracts.CatalogPlan{}, nil, errors.New("CATALOG_ACTION_INVALID")
		}
		current, currentFound := workspaceEntryByRef(selection, requestedItem.Entry)
		installation, installationFound := agentPackageInstallationByEntry(installed, source.entry.SourceID, source.entry.EntryID)
		item := normalizeAgentPackagePlanItem(requestedItem, source.entry, current, currentFound, installation, installationFound)
		if item.Action == "remove" && !currentFound && requestedItem.FromRevision != "" {
			item.Conflicts = append(item.Conflicts, agentPackagePlanConflict("plan-stale", "计划中的起始修订与工作区当前选择不一致", requestedItem.Entry))
		}
		if item.Action != "remove" {
			layout, err := extensions.ParseAgentPackage(source.root)
			if err != nil {
				return contracts.CatalogPlan{}, nil, err
			}
			if !agentPackageHostSupported(layout.Hosts) {
				item.Conflicts = append(item.Conflicts, agentPackagePlanConflict("agent-host-unavailable", "包声明的宿主均不可安装", requestedItem.Entry))
			}
			report, err := extensions.CheckAgentPackageDependencies(ctx, source.root, extensions.AgentPackageDependencyOptions{})
			if err != nil {
				return contracts.CatalogPlan{}, nil, err
			}
			for _, external := range report.ExternalCLIs {
				if external.State == extensions.AgentCLIPendingInstall {
					item.MissingPermissions = append(item.MissingPermissions, "cli:"+external.Name)
				}
			}
			if report.Account.State == extensions.AgentAccountPending {
				item.MissingPermissions = append(item.MissingPermissions, "account:credentials")
			}
		}
		plan.Items = append(plan.Items, item)
		operations = append(operations, agentPackageApplyOperation{
			source: source,
			item:   item,
		})
	}
	return plan, operations, nil
}

func agentPackageHostSupported(hosts []extensions.AgentPackageHostState) bool {
	for _, host := range hosts {
		switch host.Status {
		case extensions.AgentHostReady, extensions.AgentHostPartial, extensions.AgentHostInferred, "declared":
			return true
		}
	}
	return false
}

func sameWorkspace(left, right string) bool {
	if left == "" || right == "" {
		return false
	}
	leftPath, leftErr := filepath.Abs(left)
	rightPath, rightErr := filepath.Abs(right)
	if leftErr != nil || rightErr != nil {
		return false
	}
	return filepath.Clean(leftPath) == filepath.Clean(rightPath)
}

func (s *Server) applyAgentPackageItems(
	ctx context.Context,
	workspaceID string,
	requested contracts.CatalogPlan,
	sources map[string]agentPackageCatalogSource,
) (contracts.CatalogPlan, error) {
	workspace, revision, selection, err := s.loadWorkspaceSelection(ctx, workspaceID)
	if err != nil {
		return contracts.CatalogPlan{}, err
	}
	plan, operations, err := s.planAgentPackageItems(ctx, workspaceID, requested, sources)
	if err != nil {
		return contracts.CatalogPlan{}, err
	}
	for _, operation := range operations {
		if len(operation.item.Conflicts) != 0 || len(operation.item.MissingPermissions) != 0 {
			return contracts.CatalogPlan{}, errors.New("CATALOG_PLAN_CONFLICT")
		}
	}
	for _, operation := range operations {
		if operation.item.Action == "remove" {
			continue
		}
		_, err = (extensions.AgentPackageManager{Root: s.Store.Root}).Install(ctx, operation.source.root, extensions.AgentPackageInstallOptions{
			SourceID:  operation.source.entry.SourceID,
			EntryID:   operation.source.entry.EntryID,
			Revision:  operation.source.entry.Revision,
			Workspace: workspace.Root,
		})
		if err != nil {
			return contracts.CatalogPlan{}, err
		}
	}
	updated := extensions.WorkspaceSelection{
		WorkspaceID: selection.WorkspaceID,
		Entries:     append([]extensions.WorkspaceEntry(nil), selection.Entries...),
		Bindings:    append([]contracts.ResourceBinding(nil), plan.Bindings...),
	}
	for _, operation := range operations {
		key := workspaceCatalogEntryKey(operation.item.Entry)
		if operation.item.Action == "remove" {
			for index := range updated.Entries {
				if workspaceCatalogEntryKey(updated.Entries[index].Entry) == key {
					updated.Entries[index].Enabled = false
					break
				}
			}
			continue
		}
		entry := extensions.WorkspaceEntry{
			Entry:           operation.item.Entry,
			PluginID:        operation.item.Entry.EntryID,
			Enabled:         true,
			InstallBaseline: operation.item.Entry.Revision,
		}
		for index := 0; index < len(updated.Entries); {
			if updated.Entries[index].Entry.Kind == "plugin" &&
				updated.Entries[index].PluginID == entry.PluginID &&
				workspaceCatalogEntryKey(updated.Entries[index].Entry) != key {
				updated.Entries = append(updated.Entries[:index], updated.Entries[index+1:]...)
				continue
			}
			index++
		}
		replaced := false
		for index := range updated.Entries {
			if workspaceCatalogEntryKey(updated.Entries[index].Entry) == key {
				updated.Entries[index] = entry
				replaced = true
				break
			}
		}
		if !replaced {
			updated.Entries = append(updated.Entries, entry)
		}
	}
	sortAgentPackageSelection(&updated)
	if err = s.saveWorkspaceSelection(ctx, workspace, revision, updated); err != nil {
		return contracts.CatalogPlan{}, err
	}
	return plan, nil
}

func normalizeAgentPackagePlanItem(
	requested contracts.CatalogPlanItem,
	entry extensions.CatalogEntry,
	current extensions.WorkspaceEntry,
	currentFound bool,
	installation extensions.AgentPackageInstallation,
	installationFound bool,
) contracts.CatalogPlanItem {
	item := requested
	item.Entry.Revision = entry.Revision
	item.Entry.Version = entry.Version
	item.ToRevision = entry.Revision
	item.Conflicts = []map[string]any{}
	item.MissingPermissions = []string{}
	if currentFound {
		item.FromRevision = current.InstallBaseline
	}
	if requested.Action == "remove" || requested.Action == "publish" {
		item.Action = requested.Action
		return item
	}
	if currentFound {
		if current.InstallBaseline == entry.Revision || current.Entry.Revision == entry.Revision {
			item.Action = "mount"
		} else {
			item.Action = "upgrade"
		}
		return item
	}
	if installationFound && installation.Revision == entry.Revision {
		item.Action = "mount"
		return item
	}
	item.Action = "install"
	return item
}

func (s *Server) agentPackageSource(entry extensions.CatalogEntry) (agentPackageCatalogSource, bool, error) {
	if entry.Kind != "plugin" || len(entry.Variants) == 0 {
		return agentPackageCatalogSource{}, false, nil
	}
	for _, variant := range entry.Variants {
		if variant.Host != extensions.CatalogHostClaudeCode && variant.Host != extensions.CatalogHostAgents {
			continue
		}
		root := filepath.Join(s.catalogCacheRoot(), entry.SourceID, filepath.FromSlash(variant.Directory))
		if _, err := os.Stat(filepath.Join(root, "plugin.json")); err == nil {
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return agentPackageCatalogSource{}, false, err
		}
		if _, err := os.Stat(filepath.Join(root, ".claude-plugin", "plugin.json")); err == nil {
			return agentPackageCatalogSource{entry: entry, root: root}, true, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return agentPackageCatalogSource{}, false, err
		}
		if _, err := os.Stat(filepath.Join(root, ".codex-plugin", "plugin.json")); err == nil {
			return agentPackageCatalogSource{entry: entry, root: root}, true, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return agentPackageCatalogSource{}, false, err
		}
		return agentPackageCatalogSource{entry: entry, root: root}, true, nil
	}
	return agentPackageCatalogSource{}, false, nil
}

func catalogPlanParam(r contracts.APIRequest) (contracts.CatalogPlan, error) {
	if raw := r.Params["plan"]; raw != nil {
		return decodeParams[contracts.CatalogPlan](raw)
	}
	return decodeParams[contracts.CatalogPlan](r.Params)
}

func catalogEntryByRef(catalog extensions.Catalog, ref contracts.CatalogEntryRef) (extensions.CatalogEntry, bool) {
	for _, entry := range catalog.Entries {
		if entry.SourceID == ref.SourceID && entry.Kind == ref.Kind && entry.EntryID == ref.EntryID {
			return entry, true
		}
	}
	return extensions.CatalogEntry{}, false
}

func agentPackageInstallationByEntry(values []extensions.AgentPackageInstallation, sourceID, entryID string) (extensions.AgentPackageInstallation, bool) {
	for _, installation := range values {
		if installation.SourceID == sourceID && installation.EntryID == entryID {
			return installation, true
		}
	}
	return extensions.AgentPackageInstallation{}, false
}

func (s *Server) agentPackageInstallation(ctx context.Context, sourceID, entryID string) (extensions.AgentPackageInstallation, bool, error) {
	registry := filepath.Join(s.Store.Root, "agent-packages", "installed.json")
	if _, err := os.Stat(registry); errors.Is(err, os.ErrNotExist) {
		return extensions.AgentPackageInstallation{}, false, nil
	} else if err != nil {
		return extensions.AgentPackageInstallation{}, false, err
	}
	values, err := (extensions.AgentPackageManager{Root: s.Store.Root}).List()
	if err != nil {
		return extensions.AgentPackageInstallation{}, false, err
	}
	installation, found := agentPackageInstallationByEntry(values, sourceID, entryID)
	return installation, found, nil
}

func (s *Server) loadWorkspaceSelection(ctx context.Context, workspaceID string) (contracts.Workspace, int64, extensions.WorkspaceSelection, error) {
	var workspace contracts.Workspace
	revision, err := s.Store.GetInWorkspace(ctx, "workspace", workspaceID, workspaceID, &workspace)
	if errors.Is(err, store.ErrNotFound) {
		return contracts.Workspace{}, 0, extensions.WorkspaceSelection{}, errors.New("WORKSPACE_NOT_FOUND")
	}
	if err != nil {
		return contracts.Workspace{}, 0, extensions.WorkspaceSelection{}, err
	}
	manager := extensions.Manager{Root: s.Store.Root, WorkspaceStore: s.Store}
	selection, err := manager.WorkspaceSelection(ctx, workspaceID)
	if err != nil {
		return contracts.Workspace{}, 0, extensions.WorkspaceSelection{}, err
	}
	return workspace, revision, selection, nil
}

func (s *Server) saveWorkspaceSelection(ctx context.Context, workspace contracts.Workspace, revision int64, selection extensions.WorkspaceSelection) error {
	body, err := json.Marshal(selection)
	if err != nil {
		return err
	}
	var value any
	if err = json.Unmarshal(body, &value); err != nil {
		return err
	}
	policy := make(map[string]any, len(workspace.Policy)+1)
	for key, existing := range workspace.Policy {
		policy[key] = existing
	}
	policy[agentPackageSelectionPolicyKey] = value
	workspace.Policy = policy
	err = s.Store.Batch(ctx, []store.Doc{{
		Kind:      "workspace",
		ID:        workspace.WorkspaceID,
		Workspace: workspace.WorkspaceID,
		Value:     workspace,
		Expected:  &revision,
	}}, "workspace.extensions.updated", workspace.WorkspaceID, nil)
	if errors.Is(err, store.ErrConflict) {
		return errors.New("WORKSPACE_SELECTION_CONFLICT")
	}
	return err
}

func workspaceCatalogEntryKey(ref contracts.CatalogEntryRef) string {
	return ref.SourceID + "\x00" + ref.Kind + "\x00" + ref.EntryID
}

func workspaceEntryByRef(selection extensions.WorkspaceSelection, ref contracts.CatalogEntryRef) (extensions.WorkspaceEntry, bool) {
	key := workspaceCatalogEntryKey(ref)
	for _, entry := range selection.Entries {
		if workspaceCatalogEntryKey(entry.Entry) == key {
			return entry, true
		}
	}
	return extensions.WorkspaceEntry{}, false
}

func sortAgentPackageSelection(selection *extensions.WorkspaceSelection) {
	sort.Slice(selection.Entries, func(i, j int) bool {
		return workspaceCatalogEntryKey(selection.Entries[i].Entry) < workspaceCatalogEntryKey(selection.Entries[j].Entry)
	})
	sort.Slice(selection.Bindings, func(i, j int) bool {
		if selection.Bindings[i].Input != selection.Bindings[j].Input {
			return selection.Bindings[i].Input < selection.Bindings[j].Input
		}
		return workspaceCatalogEntryKey(selection.Bindings[i].EntryRef) < workspaceCatalogEntryKey(selection.Bindings[j].EntryRef)
	})
	if selection.Entries == nil {
		selection.Entries = []extensions.WorkspaceEntry{}
	}
	if selection.Bindings == nil {
		selection.Bindings = []contracts.ResourceBinding{}
	}
}

func agentPackagePlanConflict(code, message string, entry contracts.CatalogEntryRef) map[string]any {
	return map[string]any{
		"code":    code,
		"message": message,
		"entries": []contracts.CatalogEntryRef{entry},
	}
}
