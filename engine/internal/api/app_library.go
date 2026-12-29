package api

import (
	"context"
	"errors"
	"sort"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/agentloop"
	"github.com/vilox-io/vilox/engine/internal/authz"
	"github.com/vilox-io/vilox/engine/internal/orchestrator"
	"github.com/vilox-io/vilox/engine/internal/rundir"
)

type appLibraryCase struct {
	orchestrator.CaseSummary
	WorkspaceID string `json:"workspaceId"`
	AppName     string `json:"appName"`
}

type appLibraryRun struct {
	rundir.Summary
	WorkspaceID string `json:"workspaceId"`
}

type appLibraryAgent struct {
	agentloop.Session
	AppName string `json:"appName"`
}

func appLibraryMethod(method string) bool {
	switch method {
	case "case.list", "run.list", "agent.list":
		return true
	default:
		return false
	}
}

func (s *Server) appLibraryOperation(ctx context.Context, p authz.Principal, r contracts.APIRequest) (any, error) {
	workspaces, err := s.allowedWorkspaces(ctx, p)
	if err != nil {
		return nil, err
	}
	switch r.Method {
	case "case.list":
		items := []appLibraryCase{}
		for _, workspace := range workspaces {
			cases, err := s.Orchestrator.DiscoverCases(ctx, workspace.WorkspaceID, str(r.Params, "appId"), boolean(r.Params, "collect"))
			if err != nil {
				return nil, err
			}
			for _, item := range cases {
				appName := item.AppName
				if appName == "" {
					appName = workspace.Name
				}
				items = append(items, appLibraryCase{
					CaseSummary: item,
					WorkspaceID: workspace.WorkspaceID,
					AppName:     appName,
				})
			}
		}
		sort.Slice(items, func(i, j int) bool {
			if items[i].Path != items[j].Path {
				return items[i].Path < items[j].Path
			}
			if items[i].AppName != items[j].AppName {
				return items[i].AppName < items[j].AppName
			}
			return items[i].WorkspaceID < items[j].WorkspaceID
		})
		return items, nil
	case "run.list":
		items := []appLibraryRun{}
		for _, workspace := range workspaces {
			runs, err := s.Orchestrator.FileRuns(ctx, workspace.WorkspaceID)
			if err != nil {
				return nil, err
			}
			for _, item := range runs {
				if item.AppName == "" {
					item.AppName = workspace.Name
				}
				items = append(items, appLibraryRun{
					Summary:     item,
					WorkspaceID: workspace.WorkspaceID,
				})
			}
		}
		sort.Slice(items, func(i, j int) bool {
			if items[i].CreatedAt != items[j].CreatedAt {
				return items[i].CreatedAt > items[j].CreatedAt
			}
			if items[i].RunID != items[j].RunID {
				return items[i].RunID > items[j].RunID
			}
			return items[i].WorkspaceID < items[j].WorkspaceID
		})
		return items, nil
	case "agent.list":
		service := &agentloop.Service{Store: s.Store}
		items := []appLibraryAgent{}
		for _, workspace := range workspaces {
			sessions, err := service.ListView(ctx, workspace.WorkspaceID, r.Params)
			if err != nil {
				return nil, err
			}
			for _, item := range sessions {
				items = append(items, appLibraryAgent{
					Session: item,
					AppName: workspace.Name,
				})
			}
		}
		sort.Slice(items, func(i, j int) bool {
			if items[i].UpdatedAt != items[j].UpdatedAt {
				return items[i].UpdatedAt > items[j].UpdatedAt
			}
			if items[i].CreatedAt != items[j].CreatedAt {
				return items[i].CreatedAt > items[j].CreatedAt
			}
			if items[i].WorkspaceID != items[j].WorkspaceID {
				return items[i].WorkspaceID < items[j].WorkspaceID
			}
			return items[i].ID < items[j].ID
		})
		return items, nil
	default:
		return nil, errors.New("UNKNOWN_METHOD")
	}
}

// resolveObjectOwner is used only for requests containing a durable object
// identifier. The caller cannot choose an unrelated directory for that object.
func (s *Server) resolveObjectOwner(ctx context.Context, p authz.Principal, r contracts.APIRequest) (string, error) {
	switch r.Method {
	case "agent.get", "agent.message", "agent.approve", "agent.cancel", "agent.update", "agent.step", "agent.draft", "agent.demonstrate", "agent.localInput":
		owner, err := (&agentloop.Service{Store: s.Store}).SessionOwner(ctx, str(r.Params, "sessionId"))
		if err != nil || owner == "" || !s.workspaceViewAllowed(ctx, p, owner) {
			return "", errors.New("AGENT_SESSION_NOT_FOUND")
		}
		return owner, nil
	case "run.get", "run.cancel", "run.pause", "run.resume", "run.rerun", "run.triage", "run.diagnose", "run.export":
		apps, err := s.allowedWorkspaces(ctx, p)
		if err != nil {
			return "", err
		}
		var owner string
		for _, app := range apps {
			found, err := rundir.Contains(app.Root, str(r.Params, "runId"))
			if err != nil {
				return "", err
			}
			if !found {
				continue
			}
			if owner != "" {
				return "", errors.New("RUN_ID_AMBIGUOUS")
			}
			owner = app.WorkspaceID
		}
		if owner == "" {
			return "", errors.New("RUN_NOT_FOUND")
		}
		return owner, nil
	}
	return "", nil
}
