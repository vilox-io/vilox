package api

import (
	"context"
	"errors"
	"sort"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/rundir"
)

func sortedPinned(pins map[string]bool) []string {
	out := make([]string, 0, len(pins))
	for id, pinned := range pins {
		if pinned {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

func runManageResult(ctx context.Context, workspaceRoot string, removed []string) (map[string]any, error) {
	pins, rows, err := rundir.RunManagementSnapshot(ctx, workspaceRoot)
	if err != nil {
		return nil, err
	}
	if removed == nil {
		removed = []string{}
	}
	return map[string]any{
		"pinned":  sortedPinned(pins),
		"removed": removed,
		"usage":   rows,
	}, nil
}

func (s *Server) runManage(ctx context.Context, r contracts.APIRequest) (any, error) {
	workspace, err := s.workspace(ctx, r.WorkspaceID)
	if err != nil {
		return nil, err
	}
	action := str(r.Params, "action")
	if action != "list" && action != "pin" && action != "unpin" && action != "delete" {
		return nil, errors.New("RUN_MANAGE_ACTION_INVALID")
	}
	if action == "list" {
		return runManageResult(ctx, workspace.Root, nil)
	}
	s.mutation.Lock()
	defer s.mutation.Unlock()
	switch action {
	case "pin", "unpin":
		if _, err := rundir.PinRuns(workspace.Root, stringsParam(r.Params, "runIds"), action == "pin"); err != nil {
			return nil, err
		}
		return runManageResult(ctx, workspace.Root, nil)
	case "delete":
		removed, err := rundir.DeleteRuns(workspace.Root, stringsParam(r.Params, "runIds"))
		if len(removed) > 0 {
			_ = s.Store.Append(context.WithoutCancel(ctx), workspace.WorkspaceID, "run.archives.removed", "", nil)
		}
		if err != nil {
			return nil, err
		}
		return runManageResult(ctx, workspace.Root, removed)
	}
	return nil, errors.New("RUN_MANAGE_ACTION_INVALID")
}
