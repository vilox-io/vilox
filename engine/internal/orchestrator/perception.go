package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"errors"
)

// Read-only perception shares attempt admission and cancellation. Native
// dispatch and the goal loop remain in their existing execution owners.
func (o *Orchestrator) perceptionOperation(ctx context.Context, workspace contracts.Workspace, attempt contracts.Attempt, operation string, params map[string]any) (any, error) {
	switch operation {
	case "agent.check":
		return o.agentCheck(ctx, workspace.WorkspaceID, workspace, attempt, params)
	case "agent.query":
		return o.agentQuery(ctx, workspace.WorkspaceID, attempt, params)
	case "agent.watch":
		return o.agentWatch(ctx, workspace.WorkspaceID, attempt, params)
	case "agent.readText":
		var request contracts.AttemptAgentReadTextParams
		if err := decodeOperationParams(params, &request); err != nil {
			return nil, err
		}
		return o.readText(ctx, workspace.WorkspaceID, attempt, request)
	case "agent.locate":
		return o.locateVisualTarget(ctx, workspace.WorkspaceID, attempt, params)
	default:
		return nil, errors.New("PERCEPTION_OPERATION_UNSUPPORTED")
	}
}

func (o *Orchestrator) perceptionObservation(ctx context.Context, workspace string, attempt contracts.Attempt, projection contracts.ObservationProjection, reference string) (contracts.Observation, []string, error) {
	var observation contracts.Observation
	if reference == "" {
		var err error
		observation, err = o.agentObservation(ctx, workspace, attempt, projection)
		if err != nil {
			return observation, nil, err
		}
	} else {
		if _, err := o.Store.GetInWorkspace(ctx, "observation", reference, workspace, &observation); err != nil {
			return observation, nil, err
		}
		if observation.DeviceID != attempt.DeviceID {
			return observation, nil, errors.New("PERCEPTION_OBSERVATION_OUT_OF_SCOPE")
		}
		if err := o.Authority.ValidateCaptureRead(ctx, workspace, attempt.HoldID, observation); err != nil {
			return observation, nil, err
		}
		w, err := o.Workspace(ctx, workspace)
		if err != nil {
			return observation, nil, err
		}
		w, err = o.frozenWorkspace(ctx, attempt, w)
		if err != nil {
			return observation, nil, err
		}
		device, err := o.Authority.Device(ctx, attempt.DeviceID)
		if err != nil {
			return observation, nil, err
		}
		if observation.AppContext != w.Apps[device.Platform] && !contains(w.AllowedApps[device.Platform], observation.AppContext) {
			return observation, nil, errors.New("AGENT_APP_CONTEXT_OUT_OF_SCOPE")
		}
	}
	refs := []string{}
	if contracts.ObservationHasTree(projection) {
		if observation.TreeRef == "" {
			return observation, nil, errors.New("PERCEPTION_PROJECTION_UNAVAILABLE")
		}
		refs = append(refs, observation.TreeRef)
	}
	if contracts.ObservationHasPixels(projection) {
		if observation.ScreenshotRef == "" {
			return observation, nil, errors.New("PERCEPTION_PROJECTION_UNAVAILABLE")
		}
		refs = append(refs, observation.ScreenshotRef)
	}
	return observation, refs, nil
}
