package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/client"
)

type application struct {
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	Targets map[string]string `json:"targets"`
}

type workspaceSummary struct {
	AppID        string            `json:"appId"`
	WorkspaceID  string            `json:"workspaceId"`
	Name         string            `json:"name"`
	Apps         map[string]string `json:"apps"`
	Applications []application     `json:"applications"`
}

type applicationChoice struct {
	WorkspaceID string
	AppID       string
	Name        string
	Targets     map[string]string
}

type caseListEntry struct {
	WorkspaceID string `json:"workspaceId"`
	AppID       string `json:"appId"`
	AppName     string `json:"appName"`
	Path        string `json:"path"`
}

func listWorkspaces(ctx context.Context, c *client.Client) ([]workspaceSummary, error) {
	body, err := c.Call(ctx, "workspace.list", "", map[string]any{})
	if err != nil {
		return nil, err
	}
	var workspaces []workspaceSummary
	if err := json.Unmarshal(body, &workspaces); err != nil {
		return nil, errors.New("STUDIO_RESPONSE_INVALID: workspace.list did not decode")
	}
	return workspaces, nil
}

func targetPackages(targets map[string]string) []string {
	seen := map[string]bool{}
	packages := make([]string, 0, len(targets))
	for _, value := range targets {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		packages = append(packages, value)
	}
	sort.Strings(packages)
	return packages
}

func workspaceApplications(workspace workspaceSummary) []applicationChoice {
	choices := make([]applicationChoice, 0, 1+len(workspace.Applications))
	appID := strings.TrimSpace(workspace.AppID)
	name := strings.TrimSpace(workspace.Name)
	if appID != "" || name != "" || len(workspace.Apps) > 0 {
		choices = append(choices, applicationChoice{
			WorkspaceID: workspace.WorkspaceID,
			AppID:       appID,
			Name:        name,
			Targets:     workspace.Apps,
		})
	}
	for _, item := range workspace.Applications {
		choice := applicationChoice{
			WorkspaceID: workspace.WorkspaceID,
			AppID:       strings.TrimSpace(item.ID),
			Name:        strings.TrimSpace(item.Name),
			Targets:     item.Targets,
		}
		if choice.AppID == "" && choice.Name == "" && len(choice.Targets) == 0 {
			continue
		}
		choices = append(choices, choice)
	}
	return choices
}

func applicationLabel(application applicationChoice) string {
	if application.Name != "" {
		return application.Name
	}
	if application.AppID != "" {
		return application.AppID
	}
	if packages := targetPackages(application.Targets); len(packages) > 0 {
		return packages[0]
	}
	return "未命名应用"
}

func applicationDetails(application applicationChoice) []string {
	details := make([]string, 0, 1+len(application.Targets))
	if application.AppID != "" {
		details = append(details, application.AppID)
	}
	for _, value := range targetPackages(application.Targets) {
		if value != application.AppID {
			details = append(details, value)
		}
	}
	return details
}

func applicationCandidates(applications []applicationChoice) string {
	if len(applications) == 0 {
		return "无"
	}
	counts := map[string]int{}
	for _, application := range applications {
		counts[applicationLabel(application)]++
	}
	labels := make([]string, 0, len(applications))
	for _, application := range applications {
		label := applicationLabel(application)
		if counts[label] > 1 {
			if details := applicationDetails(application); len(details) > 0 {
				label += " [" + strings.Join(details, ", ") + "]"
			}
		}
		labels = append(labels, label)
	}
	sort.Strings(labels)
	return strings.Join(labels, ", ")
}

func resolveApplication(ctx context.Context, c *client.Client, query string) (applicationChoice, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return applicationChoice{}, errors.New("APPLICATION_REQUIRED: application selector must not be empty")
	}
	workspaces, err := listWorkspaces(ctx, c)
	if err != nil {
		return applicationChoice{}, err
	}
	applications := make([]applicationChoice, 0, len(workspaces))
	for _, workspace := range workspaces {
		applications = append(applications, workspaceApplications(workspace)...)
	}
	logicalMatches := make([]applicationChoice, 0, 1)
	nameMatches := make([]applicationChoice, 0, 1)
	packageMatches := make([]applicationChoice, 0, 1)
	for _, application := range applications {
		if application.AppID != "" && strings.EqualFold(application.AppID, query) {
			logicalMatches = append(logicalMatches, application)
		}
		if application.Name != "" && strings.EqualFold(application.Name, query) {
			nameMatches = append(nameMatches, application)
		}
		matchedPackage := false
		for _, value := range application.Targets {
			if strings.EqualFold(strings.TrimSpace(value), query) {
				matchedPackage = true
				break
			}
		}
		if matchedPackage {
			packageMatches = append(packageMatches, application)
		}
	}
	for _, tier := range []struct {
		kind    string
		matches []applicationChoice
	}{
		{kind: "logical application ID", matches: logicalMatches},
		{kind: "application name", matches: nameMatches},
		{kind: "package ID", matches: packageMatches},
	} {
		switch len(tier.matches) {
		case 0:
			continue
		case 1:
			return tier.matches[0], nil
		default:
			return applicationChoice{}, fmt.Errorf("APPLICATION_AMBIGUOUS: %s %q matches multiple applications: %s", tier.kind, query, applicationCandidates(tier.matches))
		}
	}
	if len(applications) == 0 {
		return applicationChoice{}, fmt.Errorf("APPLICATION_NOT_FOUND: no accessible applications match %q", query)
	}
	return applicationChoice{}, fmt.Errorf("APPLICATION_NOT_FOUND: no accessible application matches %q; available applications: %s", query, applicationCandidates(applications))
}

func resolveExplicitSelection(ctx context.Context, c *client.Client, workspace, application string) (string, *applicationChoice, error) {
	workspace = strings.TrimSpace(workspace)
	application = strings.TrimSpace(application)
	if application == "" {
		return workspace, nil, nil
	}
	resolved, err := resolveApplication(ctx, c, application)
	if err != nil {
		return "", nil, err
	}
	if workspace != "" && workspace != resolved.WorkspaceID {
		return "", nil, fmt.Errorf("APPLICATION_WORKSPACE_MISMATCH: %s does not belong to the explicitly selected storage scope", applicationLabel(resolved))
	}
	return resolved.WorkspaceID, &resolved, nil
}

func applyApplicationParam(method string, params map[string]any, selected *applicationChoice) (map[string]any, error) {
	if selected == nil || selected.AppID == "" || (method != "case.list" && method != "catalog.list" && method != "agent.create" && method != "run.start" && method != "run.preflight") {
		return params, nil
	}
	if params == nil {
		params = map[string]any{}
	}
	if existing, exists := params["appId"]; exists {
		if appID, ok := existing.(string); !ok || appID != selected.AppID {
			return nil, fmt.Errorf("INVALID_REQUEST: params.appId must match the selected application %q", selected.AppID)
		}
		return params, nil
	}
	copied := make(map[string]any, len(params)+1)
	for key, value := range params {
		copied[key] = value
	}
	copied["appId"] = selected.AppID
	return copied, nil
}

func normalizeCasePath(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if index := strings.IndexByte(raw, '#'); index >= 0 {
		raw = raw[:index]
	}
	raw = strings.ReplaceAll(raw, "\\", "/")
	raw = strings.TrimPrefix(raw, "./")
	if raw == "" {
		return ""
	}
	cleaned := path.Clean(raw)
	if cleaned == "." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return ""
	}
	return cleaned
}

func declaredCasePaths(params map[string]any) []string {
	seen := map[string]bool{}
	add := func(raw string) {
		if normalized := normalizeCasePath(raw); normalized != "" {
			seen[normalized] = true
		}
	}
	if raw, ok := params["path"].(string); ok {
		add(raw)
	}
	switch cases := params["cases"].(type) {
	case []any:
		for _, value := range cases {
			if raw, ok := value.(string); ok {
				add(raw)
			}
		}
	case []string:
		for _, raw := range cases {
			add(raw)
		}
	}
	paths := make([]string, 0, len(seen))
	for item := range seen {
		paths = append(paths, item)
	}
	sort.Strings(paths)
	return paths
}

func inferWorkspaceFromCases(ctx context.Context, c *client.Client, paths []string) (string, error) {
	if len(paths) == 0 {
		return "", nil
	}
	body, err := c.Call(ctx, "case.list", "", map[string]any{})
	if err != nil {
		return "", err
	}
	var entries []caseListEntry
	if err := json.Unmarshal(body, &entries); err != nil {
		return "", errors.New("STUDIO_RESPONSE_INVALID: case.list did not decode")
	}
	byPath := map[string][]applicationChoice{}
	for _, entry := range entries {
		workspace := strings.TrimSpace(entry.WorkspaceID)
		itemPath := normalizeCasePath(entry.Path)
		if workspace == "" || itemPath == "" {
			continue
		}
		byPath[itemPath] = append(byPath[itemPath], applicationChoice{
			WorkspaceID: workspace,
			AppID:       strings.TrimSpace(entry.AppID),
			Name:        strings.TrimSpace(entry.AppName),
		})
	}
	matched := map[string]applicationChoice{}
	for _, itemPath := range paths {
		for _, application := range byPath[itemPath] {
			matched[application.WorkspaceID] = application
		}
	}
	if len(matched) == 0 {
		return "", nil
	}
	if len(matched) == 1 {
		for workspace := range matched {
			return workspace, nil
		}
	}
	candidates := make([]applicationChoice, 0, len(matched))
	for workspace := range matched {
		candidates = append(candidates, matched[workspace])
	}
	return "", fmt.Errorf("APPLICATION_AMBIGUOUS: case paths match multiple applications: %s; pass --application or use distinct case paths", applicationCandidates(candidates))
}

func methodRequiresWorkspace(method string) bool {
	info, exists := contracts.Methods[method]
	if !exists {
		return true
	}
	if strings.HasPrefix(method, "plugin.account.") && method != "plugin.account.bind" {
		return false
	}
	if strings.HasPrefix(method, "catalog.") || strings.HasPrefix(method, "plugin.") || strings.HasPrefix(method, "model.") {
		return true
	}
	return info.Workspace == "required"
}

func methodUsesCasePaths(method string) bool {
	switch method {
	case "run.start", "run.preflight", "case.read", "case.history", "case.save", "case.delete", "case.check", "case.qualify", "case.baseline", "case.record.start":
		return true
	}
	return false
}

func resolveCommandSelection(ctx context.Context, c *client.Client, workspace, application, method string, params map[string]any) (string, *applicationChoice, error) {
	workspace = strings.TrimSpace(workspace)
	application = strings.TrimSpace(application)
	if workspace != "" || application != "" {
		return resolveExplicitSelection(ctx, c, workspace, application)
	}
	if !methodRequiresWorkspace(method) {
		return "", nil, nil
	}
	if methodUsesCasePaths(method) {
		if paths := declaredCasePaths(params); len(paths) > 0 {
			resolved, err := inferWorkspaceFromCases(ctx, c, paths)
			if err != nil {
				return "", nil, err
			}
			if resolved != "" {
				return resolved, nil, nil
			}
		}
	}
	workspaces, err := listWorkspaces(ctx, c)
	if err != nil {
		return "", nil, err
	}
	switch len(workspaces) {
	case 0:
		return "", nil, errors.New(`WORKSPACE_REQUIRED: no workspaces yet; run vilox lab install --json '{"platforms":["android"]}' or vilox workspace create --name demo`)
	case 1:
		return workspaces[0].WorkspaceID, nil, nil
	default:
		choices := make([]applicationChoice, 0, len(workspaces))
		for _, workspace := range workspaces {
			choices = append(choices, workspaceApplications(workspace)...)
		}
		return "", nil, fmt.Errorf("APPLICATION_REQUIRED: pass --application or --workspace for this workspace-scoped operation; choose one of: %s", applicationCandidates(choices))
	}
}

func resolveCommandWorkspace(ctx context.Context, c *client.Client, workspace, application, method string, params map[string]any) (string, error) {
	workspace, _, err := resolveCommandSelection(ctx, c, workspace, application, method, params)
	return workspace, err
}
