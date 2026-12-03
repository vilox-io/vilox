package api

import (
	"context"
	"encoding/json"
	"errors"

	"dev.vilox/engine/internal/contracts"
)

func (s *Server) mockOperation(ctx context.Context, workspace string, method string, params map[string]any) (any, error) {
	expected, err := mockExpectedHash(params)
	if method != "mock.library.get" && method != "mock.migrate" && method != "mock.fromRecording" && err != nil {
		return nil, err
	}
	switch method {
	case "mock.library.get":
		return s.Net.MockLibrary(ctx, workspace)
	case "mock.fromFlow":
		return s.Net.MockFromFlow(ctx, workspace, expected, str(params, "flowId"), str(params, "ruleId"))
	case "mock.fromFlowField":
		value, err := json.Marshal(params["value"])
		if err != nil {
			return nil, err
		}
		return s.Net.MockFromFlowField(ctx, workspace, expected, str(params, "flowId"), str(params, "fieldPath"), value, str(params, "ruleId"))
	case "mock.rule.save":
		rule, err := decodeParams[contracts.MockRule](params["rule"])
		if err != nil {
			return nil, err
		}
		return s.Net.SaveMockRule(ctx, workspace, expected, rule)
	case "mock.rule.delete":
		return s.Net.DeleteMockRule(ctx, workspace, expected, str(params, "ruleId"))
	case "mock.select":
		var responseID *string
		if raw, present := params["responseId"]; present && raw != nil {
			value, ok := raw.(string)
			if !ok {
				return nil, errors.New("INVALID_METHOD_PARAMETERS")
			}
			responseID = &value
		}
		return s.Net.SelectMockResponse(ctx, workspace, expected, str(params, "ruleId"), responseID)
	case "mock.scene.save":
		scene, err := decodeParams[contracts.MockScene](params["scene"])
		if err != nil {
			return nil, err
		}
		return s.Net.SaveMockScene(ctx, workspace, expected, scene)
	case "mock.scene.delete":
		return s.Net.DeleteMockScene(ctx, workspace, expected, str(params, "sceneId"))
	case "mock.scene.activate":
		return s.Net.ActivateMockScene(ctx, workspace, expected, str(params, "sceneId"))
	case "mock.migrate":
		raw, present := params["input"]
		if !present {
			return nil, errors.New("INVALID_METHOD_PARAMETERS")
		}
		input, err := json.Marshal(raw)
		if err != nil {
			return nil, errors.New("INVALID_METHOD_PARAMETERS")
		}
		return s.Net.MockMigrate(ctx, workspace, str(params, "pluginId"), str(params, "migrationId"), input)
	case "mock.fromRecording":
		return s.Net.MockFromRecording(ctx, workspace, str(params, "runId"), str(params, "attemptId"), str(params, "sceneName"))
	default:
		return nil, errors.New("UNKNOWN_METHOD")
	}
}

func mockExpectedHash(params map[string]any) (string, error) {
	raw, present := params["expectedHash"]
	if !present {
		return "", errors.New("INVALID_METHOD_PARAMETERS")
	}
	return decodeParams[string](raw)
}
