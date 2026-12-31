package api

import (
	"context"
	"errors"
	"strings"

	"github.com/vilox-io/vilox-device/executiontrace"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/agentloop"
	"github.com/vilox-io/vilox/engine/internal/authz"
)

func (s *Server) dispatch(ctx context.Context, p authz.Principal, r contracts.APIRequest) (any, error) {
	ctx = executiontrace.Request(ctx, r.RequestID)
	defer executiontrace.Stage(ctx, "api."+r.Method)()
	if r.WorkspaceID == "" {
		if appLibraryMethod(r.Method) {
			return s.appLibraryOperation(ctx, p, r)
		}
		owner, err := s.resolveObjectOwner(ctx, p, r)
		if err != nil {
			return nil, err
		}
		r.WorkspaceID = owner
	}
	domain, _, _ := strings.Cut(r.Method, ".")
	switch domain {
	case "plugin":
		if !p.IsOperator() && (r.Method == "plugin.install" || r.Method == "plugin.invoke" && boolean(r.Params, "confirm")) {
			return nil, errors.New("HUMAN_REQUIRED")
		}
		result, err := s.pluginRPC(ctx, r)
		if err == nil && (r.Method == "plugin.select" || r.Method == "plugin.enable" || r.Method == "plugin.install" || r.Method == "plugin.remove") {
			_ = s.Store.Append(context.WithoutCancel(ctx), r.WorkspaceID, "plugin.inventory.changed", str(r.Params, "pluginId"), nil)
		}
		return result, err
	case "catalog":
		return s.catalogOperation(ctx, p, r)
	case "context":
		if r.Method == "context.publish" && !p.IsOperator() {
			return nil, errors.New("HUMAN_REQUIRED")
		}
		return s.contextOperation(ctx, r)
	case "env":
		if strings.HasPrefix(r.Method, "env.vars.") {
			return s.envVarsOperation(ctx, r)
		}
		return s.environmentOperation(ctx, r)
	case "engine":
		if strings.HasPrefix(r.Method, "engine.storage") {
			return s.storageOperation(ctx, r)
		}
		return s.runtimeOperation(ctx, r)
	case "service":
		return s.runtimeOperation(ctx, r)
	case "workspace":
		if r.Method == "workspace.export" || r.Method == "workspace.import" {
			return s.workspaceTransfer(ctx, r)
		}
		return s.workspaceOperation(ctx, p, r)
	case "lab":
		return s.labOperation(ctx, p, r)
	case "device":
		if r.Method == "device.groups" {
			return s.deviceGroups(ctx, r)
		}
		return s.deviceOperation(ctx, p, r)
	case "app":
		return s.appOperation(ctx, p, r)
	case "case", "run", "attempt", "model":
		if r.Method == "run.manage" {
			return s.runManage(ctx, r)
		}
		if r.Method == "case.history" {
			return s.caseHistory(ctx, r.WorkspaceID, str(r.Params, "path"), str(r.Params, "commit"))
		}
		return s.testOperation(ctx, p, r)
	case "capture":
		return s.captureOperation(ctx, r)
	case "mock":
		return s.mockOperation(ctx, r.WorkspaceID, r.Method, r.Params)
	case "task":
		return s.taskOperation(ctx, p, r)
	case "agent":
		result, err := s.agentOperation(ctx, p, r)
		if err != nil {
			return nil, err
		}
		switch value := result.(type) {
		case agentloop.Session:
			return value.WithDraftAvailability(), nil
		case []agentloop.Session:
			if !boolean(r.Params, "summary") {
				for i := range value {
					value[i] = value[i].WithDraftAvailability()
				}
			}
		}
		return result, nil
	default:
		return nil, errors.New("UNKNOWN_METHOD")
	}
}
