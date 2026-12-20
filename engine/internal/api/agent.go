package api

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/agentloop"
	"github.com/vilox-io/vilox/engine/internal/authority"
	"github.com/vilox-io/vilox/engine/internal/authz"
	"github.com/vilox-io/vilox/engine/internal/extensions"
	"github.com/vilox-io/vilox/engine/internal/orchestrator"
	"github.com/vilox-io/vilox/engine/internal/providers"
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
	if r.Method == "agent.evidence" {
		return s.agentEvidence(ctx, r)
	}
	actionSchema := agentloop.ActionSchema()
	service := &agentloop.Service{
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
			if s.Orchestrator.WebViews == nil {
				return nil
			}
			return s.Orchestrator.WebViews.CloseDeviceOwner(ctx, workspace, owner, deviceID)
		},
		Activities:          &s.agentActivities,
		ReleaseCapture:      s.Net.StopStudioSession,
		ValidateApplication: s.validateAgentApplication,
		ResolveDataScope:    s.resolveAgentDataScope,
		Store:               s.Store,
		Evidence:            s.Evidence,
		DescribeScreen:      s.Model.DescribeScreen,
		Call: func(callCtx context.Context, ws, method string, params map[string]any) (any, error) {
			info, ok := contracts.Methods[method]
			if !ok {
				return nil, errors.New("UNKNOWN_METHOD")
			}
			if err := contracts.Validate("method:"+method, params); err != nil {
				return nil, errors.New("INVALID_METHOD_PARAMETERS")
			}
			if err := p.Require(info.Scope, ws, false); err != nil {
				return nil, err
			}
			if s.AdmissionFrozen() && blocksHandover(method) {
				return nil, errors.New("ENGINE_UPDATE_HANDOVER")
			}
			if method == "capture.start" || method == "capture.stop" {
				if s.Net == nil {
					return nil, errors.New("NETPLANE_UNAVAILABLE")
				}
				id := str(params, "deviceId")
				owner := str(params, "studioSessionId")
				if method == "capture.stop" {
					err := s.Net.StopStudioDevice(callCtx, id, ws, owner)
					return map[string]any{"ok": err == nil}, err
				}
				device, err := s.Authority.LiveDevice(callCtx, id)
				if err != nil {
					return nil, err
				}
				proxy, err := s.Net.EnsureStudioDevice(callCtx, device, ws, owner)
				return map[string]any{"proxy": proxy}, err
			}
			if method == "device.observe" && !boolean(params, "pixels") {
				observation, err := s.Authority.ObserveProjection(callCtx, str(params, "deviceId"), contracts.ObserveTree)
				if err != nil {
					return nil, err
				}
				// Agent sessions settle declared system dialogs at the same
				// point capture runs do: on the frame the read just paid for,
				// through the platform's own answering channel, under the
				// workspace systemDialogs policy both lanes share. The frame
				// itself is returned as read — the caller's convergence loop
				// discards it for what it is and the next read observes the
				// settled screen, exactly as a step's re-read does. The
				// foreground-ownership fact is exposed for the caller's
				// terminal error classification; it never reaches the model
				// projection.
				// Only a live frame may be answered: a run-evidence replay of
				// an executing run belongs to that run's own dialog policy,
				// and tapping beside it would double-drive the device.
				// Business frames skip even the device lookup — the
				// cross-platform package gate is a string comparison.
				systemForeground := false
				// Diagnostic readback after an uncertain write must never answer a dialog.
				if observation.Source == "live" && !boolean(params, "readOnly") && orchestrator.SystemDialogOwnerCandidate(observation.AppID) {
					// The candidate gate already proves a system package owns
					// the foreground; the exact device lookup refines it and
					// performs the answer. A failed lookup still owes the
					// caller the ownership fact for classification.
					systemForeground = true
					if device, deviceErr := s.Authority.LiveDevice(callCtx, str(params, "deviceId")); deviceErr == nil {
						settle, settleErr := s.Orchestrator.AnswerAgentDialogs(callCtx, ws, device, observation.AppID, observation.Tree)
						systemForeground = settle.SystemForeground
						if settleErr != nil {
							slog.WarnContext(callCtx, "agent system dialog settle failed", "error", settleErr)
						}
					}
				}
				return map[string]any{
					"tree": observation.Tree, "treeComplete": observation.TreeComplete,
					"appId": observation.AppID, "stale": observation.Stale,
					"source": observation.Source, "capturedAt": observation.CapturedAt,
					"systemForeground": systemForeground,
				}, nil
			}
			if method == "app.launch" {
				callCtx = authority.WithAppLaunchDialogWatch(callCtx, func(watchCtx context.Context, device contracts.Device, provider providers.Provider) {
					s.Orchestrator.WatchLaunchDialogs(watchCtx, ws, device, provider)
				})
			}
			// Agent tools stay inside the session workspace. A normal project
			// session therefore cannot fall back to global Lab selection or
			// creation through lab.install; labOperation enforces that the
			// bound workspace is a managed Lab.
			return s.dispatch(callCtx, p, contracts.APIRequest{Method: method, WorkspaceID: ws, RequestID: r.RequestID, Params: params})
		},
		Generate: func(callCtx context.Context, ws, owner, system, prompt string) ([]byte, error) {
			return s.Model.GenerateActionJSON(callCtx, ws, owner, system, prompt, actionSchema)
		},
		Decide: func(callCtx context.Context, ws, owner, system, prompt string) ([]byte, error) {
			return s.Model.DecideActionJSON(callCtx, ws, owner, system, prompt, actionSchema)
		},
	}
	if boolean(r.Params, "background") && blocksHandover(r.Method) {
		return s.startAgentTurn(ctx, service, r)
	}
	return dispatchAgent(ctx, service, r)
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
		} else if err != nil && !errors.Is(err, context.Canceled) {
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
				return agentloop.PluginReview{
					Version: plugin.Version,
					Summary: summary,
					RequiresDecide: extensions.ActionWriteLevel(action.Effect) ||
						len(action.DeviceEndpoints) > 0 ||
						orchestrator.ActionDeclaresDevice(action.Input),
				}, nil
			}
		}
		return agentloop.PluginReview{}, errors.New("PLUGIN_ACTION_NOT_FOUND")
	}
	return agentloop.PluginReview{}, errors.New("PLUGIN_NOT_FOUND")
}
