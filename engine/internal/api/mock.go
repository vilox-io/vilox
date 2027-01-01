package api

import (
	"context"
	"errors"

	"github.com/vilox-io/vilox/engine/contracts"
)

func (s *Server) mockOperation(ctx context.Context, workspace string, method string, params map[string]any) (any, error) {
	switch method {
	case "mock.list":
		return s.Net.MockList(ctx, workspace)
	case "mock.fromFlow":
		var patch *contracts.MockFlowPatch
		if raw, present := params["patch"]; present && raw != nil {
			value, err := decodeParams[contracts.MockFlowPatch](raw)
			if err != nil {
				return nil, err
			}
			patch = &value
		}
		flow, err := s.captureFlowSource(ctx, workspace, params)
		if err != nil {
			return nil, err
		}
		return s.Net.MockFromFlow(ctx, workspace, flow, patch)
	case "mock.save":
		rule, err := decodeParams[contracts.MockRule](params["rule"])
		if err != nil {
			return nil, err
		}
		return s.Net.SaveMockRule(ctx, workspace, mockOptionalString(params, "expectedHash"), rule)
	case "mock.delete":
		return s.Net.DeleteMockRule(ctx, workspace, str(params, "ruleId"), mockOptionalString(params, "expectedHash"))
	case "mock.select":
		var responseID *string
		if raw, present := params["responseId"]; present && raw != nil {
			value, ok := raw.(string)
			if !ok {
				return nil, errors.New("INVALID_METHOD_PARAMETERS")
			}
			responseID = &value
		}
		reviewed, _ := ctx.Value(mockSelectionKey{}).(string)
		return s.Net.SelectMockResponse(ctx, workspace, str(params, "ruleId"), responseID, reviewed)
	case "mock.scene":
		name := str(params, "name")
		action := str(params, "action")
		switch action {
		case "save":
			return s.Net.SaveMockScene(ctx, workspace, name)
		case "activate":
			return s.Net.ActivateMockScene(ctx, workspace, name)
		case "pause", "resume":
			return s.Net.SetMockScenePaused(ctx, workspace, name, str(params, "sceneId"), action == "pause")
		case "delete":
			return s.Net.DeleteMockScene(ctx, workspace, name)
		default:
			return nil, errors.New("INVALID_METHOD_PARAMETERS")
		}
	default:
		return nil, errors.New("UNKNOWN_METHOD")
	}
}

func mockOptionalString(params map[string]any, name string) string {
	raw, present := params[name]
	if !present || raw == nil {
		return ""
	}
	value, _ := raw.(string)
	return value
}
