package api

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/vilox-io/vilox-device/providers"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/agentloop"
	"github.com/vilox-io/vilox/engine/internal/authority"
	"github.com/vilox-io/vilox/engine/internal/authz"
	"github.com/vilox-io/vilox/engine/internal/extensions"
	"github.com/vilox-io/vilox/engine/internal/orchestrator"
)

func (s *Server) agentOperation(ctx context.Context, p authz.Principal, r contracts.APIRequest) (any, error) {
	if _, check := r.Params["expectedText"]; r.Method == "agent.localInput" && check {
		transport, _ := ctx.Value(transportKey{}).(transportIdentity)
		if !transport.Verified || !transport.Operator {
			return nil, errors.New("AGENT_LOCAL_INPUT_CHECK_OPERATOR_REQUIRED")
		}
	}
	if r.Method == "agent.history" && r.WorkspaceID == "" {
		apps, err := s.allowedWorkspaces(ctx, p)
		if err != nil {
			return nil, err
		}
		return (&agentloop.Service{Store: s.Store}).HistoryForApps(ctx, apps, r.Params)
	}
	// dispatch resolves an omitted workspace from the stored session first.
	if r.WorkspaceID == "" || !s.workspaceViewAllowed(ctx, p, r.WorkspaceID) {
		return nil, errors.New("AGENT_SESSION_NOT_FOUND")
	}
	if r.Method == "agent.evidence" {
		return s.agentEvidence(ctx, r)
	}
	service := s.agentService(p, r.RequestID)
	if boolean(r.Params, "background") && backgroundAgentTurn(r.Method) {
		return s.startAgentTurn(ctx, service, r)
	}
	return dispatchAgent(ctx, service, r)
}

func (s *Server) agentService(p authz.Principal, requestID string) *agentloop.Service {
	return &agentloop.Service{
		ReviewPlugin: s.reviewPluginAction,
		WebCall:      s.agentWeb,
		WebPort: func(ctx context.Context, workspace, deviceID, app string) (int, error) {
			d, err := s.Authority.LiveDevice(ctx, deviceID)
			if err != nil || d.Platform != "harmony" {
				return 0, err
			}
			return s.Orchestrator.AgentWebPort(ctx, workspace, app)
		},
		ReleaseWeb: func(ctx context.Context, workspace, owner, deviceID string) error {
			if s.Orchestrator == nil || s.Orchestrator.WebViews == nil {
				return nil
			}
			return s.Orchestrator.WebViews.CloseDeviceOwner(ctx, workspace, owner, deviceID)
		},
		Activities:          &s.agentActivities,
		ReleaseCapture:      s.Net.StopStudioSession,
		ValidateApplication: s.validateAgentApplication,
		ResolveDataScope:    s.resolveAgentDataScope,
		Store:               s.Store,
		Workspace:           s.storedWorkspace,
		Evidence:            s.Evidence,
		DescribeScreen:      s.Model.DescribeScreen,
		Call: func(callCtx context.Context, ws, method string, params map[string]any) (any, error) {
			info, ok := contracts.Methods[method]
			if !ok {
				return nil, errors.New("UNKNOWN_METHOD")
			}
			// The session carries private readback and model options. Only the
			// selected device and native projection belong to the public RPC.
			input := params
			if method == "device.observe" {
				projection := contracts.ObserveTree
				if boolean(params, "pixels") {
					projection = contracts.ObserveCombined
				}
				input = map[string]any{"deviceId": params["deviceId"], "projection": string(projection)}
			}
			if err := contracts.Validate("method:"+method, input); err != nil {
				return nil, errors.New("INVALID_METHOD_PARAMETERS")
			}
			if err := p.Require(info.Scope, ws, false); err != nil {
				return nil, err
			}
			if s.blocksHandover(method) {
				return nil, orchestrator.ErrHandover
			}
			if method == "capture.start" || method == "capture.stop" {
				if s.Net == nil {
					return nil, errors.New("NETPLANE_UNAVAILABLE")
				}
				return s.changeCapture(callCtx, method, ws, params)
			}
			if method == "device.observe" {
				projection := contracts.ObservationProjection(str(input, "projection"))
				observation, systemForeground, err := s.Orchestrator.ObserveAgentFrame(
					callCtx, ws, str(params, "deviceId"), projection, boolean(params, "readOnly"),
				)
				if err != nil {
					return nil, err
				}
				result := map[string]any{
					"tree": observation.Tree, "treeComplete": observation.TreeComplete != nil && *observation.TreeComplete,
					"appId": observation.AppID, "stale": observation.Stale,
					"source": observation.Source, "capturedAt": observation.CapturedAt,
					"systemForeground": systemForeground, "platform": observation.Platform,
				}
				if projection == contracts.ObserveCombined {
					result["screenshot"] = base64.StdEncoding.EncodeToString(observation.Screenshot)
					if observation.Source == "run-evidence" {
						result["observationId"], result["runId"] = observation.ObservationID, observation.RunID
						result["caseId"], result["casePath"] = observation.CaseID, observation.CasePath
					}
				}
				return result, nil
			}
			if method == "app.launch" {
				callCtx = authority.WithAppLaunchDialogWatch(callCtx, func(watchCtx context.Context, device contracts.Device, provider providers.Provider) func() {
					return s.Orchestrator.WatchLaunchDialogs(watchCtx, ws, device, provider)
				})
			}
			// Agent tools stay inside the session workspace. A normal project
			// session therefore cannot fall back to global Lab selection or
			// creation through lab.install; labOperation enforces that the
			// bound workspace is a managed Lab.
			return s.dispatch(callCtx, p, contracts.APIRequest{Method: method, WorkspaceID: ws, RequestID: requestID, Params: params})
		},
		Generate: s.Model.GenerateActionJSON,
		Decide:   s.Model.DecideActionJSON,
	}
}

// A stored object is visible here only through the session that recorded it.
// Only device and web observations own historical artifacts.
func (s *Server) agentEvidence(ctx context.Context, r contracts.APIRequest) (any, error) {
	session, err := (&agentloop.Service{Store: s.Store}).Get(ctx, r.WorkspaceID, r.Params)
	if err != nil {
		return nil, err
	}
	id := str(r.Params, "evidenceId")
	for _, call := range session.Calls {
		if call.Method != "device.observe" && call.Method != "web.observe" {
			continue
		}
		for _, ref := range call.Evidence {
			if ref.Ref != id {
				continue
			}
			body, item, err := s.Evidence.ReadOwned(ctx, id, r.WorkspaceID)
			if err != nil {
				return nil, err
			}
			mediaType := "application/json"
			switch item.Kind {
			case "screenshot":
				mediaType = http.DetectContentType(body)
			case "tree", "dom_snapshot":
			default:
				return nil, errors.New("EVIDENCE_NOT_FOUND")
			}
			return map[string]any{"kind": item.Kind, "mediaType": mediaType, "bodyBase64": base64.StdEncoding.EncodeToString(body)}, nil
		}
	}
	return nil, errors.New("EVIDENCE_NOT_FOUND")
}

func dispatchAgent(ctx context.Context, service *agentloop.Service, r contracts.APIRequest) (any, error) {
	workspace := r.WorkspaceID
	switch r.Method {
	case "agent.update":
		return service.Update(ctx, workspace, r.Params)
	case "agent.history":
		return service.History(ctx, workspace, r.Params)
	case "agent.create":
		return service.Create(ctx, workspace, r.Params)
	case "agent.draft":
		return service.Draft(ctx, workspace, r.Params)
	case "agent.get":
		return service.Get(ctx, workspace, r.Params)
	case "agent.list":
		return service.ListView(ctx, workspace, r.Params)
	case "agent.demonstrate":
		return service.Demonstrate(ctx, workspace, r.Params)
	case "agent.localInput":
		return service.LocalInput(ctx, workspace, r.Params)
	case "agent.message":
		return service.Message(ctx, workspace, r.Params)
	case "agent.step":
		return service.Step(ctx, workspace, r.Params)
	case "agent.approve":
		return service.Approve(ctx, workspace, r.Params)
	case "agent.cancel":
		return service.Cancel(ctx, workspace, r.Params)
	default:
		return nil, errors.New("UNKNOWN_METHOD")
	}
}

func backgroundAgentTurn(method string) bool {
	switch method {
	case "agent.create", "agent.message", "agent.demonstrate", "agent.localInput", "agent.step", "agent.approve":
		return true
	}
	return false
}

// Background turns own a lifecycle slot beyond the HTTP response. New turns
// return after their first durable write. A steer on an active turn returns
// once the running writer accepts it into its queue, while this worker stays
// alive until persistence or a follow-up turn completes.
func (s *Server) startAgentTurn(ctx context.Context, service *agentloop.Service, r contracts.APIRequest) (any, error) {
	finish := func() {}
	if s.Runtime != nil {
		release, err := s.Runtime.Begin(false)
		if err != nil {
			return nil, err
		}
		finish = release
	}
	type response struct {
		value any
		err   error
	}
	ready := make(chan response, 1)
	service.OnStarted = func(session agentloop.Session) {
		ready <- response{value: backgroundSession(session)}
	}
	go func() {
		defer finish()
		value, err := dispatchAgent(context.WithoutCancel(ctx), service, r)
		if service.OnStarted != nil {
			if session, ok := value.(agentloop.Session); ok && err == nil {
				value = backgroundSession(session)
			}
			ready <- response{value: value, err: err}
		} else if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, agentloop.ErrAgentDisabled) {
			slog.Warn("background agent turn failed", "method", r.Method, "workspace", r.WorkspaceID, "type", "agent")
		}
	}()
	result := <-ready
	return result.value, result.err
}

func backgroundSession(session agentloop.Session) map[string]any {
	return map[string]any{
		"id": session.ID, "workspaceId": session.WorkspaceID,
		"status": session.Status, "turn": session.Turn, "revision": session.Revision,
		"mainConnectionId": session.MainConnectionID,
	}
}

func (s *Server) reviewPluginAction(ctx context.Context, workspace, pluginID, actionID string) (agentloop.PluginReview, error) {
	manager := extensions.Manager{WorkspaceStore: s.Store, Root: s.Store.Root, WorkspaceID: workspace}
	plugins, err := manager.ListForScope(ctx, workspace)
	if err != nil {
		return agentloop.PluginReview{}, err
	}
	for _, plugin := range plugins {
		if plugin.ID != pluginID {
			continue
		}
		if !plugin.Enabled {
			return agentloop.PluginReview{}, errors.New("PLUGIN_DISABLED")
		}
		for _, action := range plugin.Actions {
			if action.ID == actionID {
				summary := fmt.Sprintf("调用 %s %s 的「%s」 (%s · %s)", plugin.Name, plugin.Version, action.Name, action.ID, action.Effect)
				usesDevice := len(action.DeviceEndpoints) > 0 || action.DeclaresDevice()
				return agentloop.PluginReview{
					Version:        plugin.Version,
					Summary:        summary,
					UsesDevice:     usesDevice,
					RequiresDecide: extensions.ActionWriteLevel(action.Effect) || usesDevice,
				}, nil
			}
		}
		return agentloop.PluginReview{}, errors.New("PLUGIN_ACTION_NOT_FOUND")
	}
	return agentloop.PluginReview{}, errors.New("PLUGIN_NOT_FOUND")
}
