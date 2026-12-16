package agentloop

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"reflect"
	"time"
)

func (s *Service) preserveObservation(ctx context.Context, workspace, method string, result any) (any, []EvidenceRef) {
	if s.Evidence == nil || method != "device.observe" {
		return result, nil
	}
	object, ok := result.(map[string]any)
	if !ok {
		return result, nil
	}
	refs := []EvidenceRef{}
	if encoded, ok := object["screenshot"].(string); ok && encoded != "" {
		if body, err := base64.StdEncoding.DecodeString(encoded); err == nil && len(body) != 0 {
			if item, err := s.Evidence.Put(ctx, workspace, "screenshot", body); err == nil {
				refs = append(refs, EvidenceRef{Kind: "screenshot", Ref: item.EvidenceID})
				object["screenshot"] = map[string]any{"evidenceId": item.EvidenceID, "bytes": len(body)}
			}
		}
	}
	if tree, present := object["tree"]; present && tree != nil {
		if body, err := json.Marshal(tree); err == nil && len(body) != 0 {
			if item, err := s.Evidence.Put(ctx, workspace, "tree", body); err == nil {
				refs = append(refs, EvidenceRef{Kind: "tree", Ref: item.EvidenceID})
				object["tree"] = map[string]any{"evidenceId": item.EvidenceID, "bytes": len(body)}
			}
		}
	}
	return object, refs
}

func (s *Service) describeObservation(ctx context.Context, session Session, result any, refs []EvidenceRef, question string) error {
	if session.Screen == nil {
		return errors.New("AGENT_LIVE_OBSERVATION_REQUIRED")
	}
	for _, node := range session.Screen.Nodes {
		if node.Protected {
			return errors.New("AGENT_PROTECTED_SCREEN")
		}
	}
	for _, ref := range refs {
		if ref.Kind != "screenshot" {
			continue
		}
		description, err := s.DescribeScreen(ctx, session.WorkspaceID, session.ID, ref.Ref, question)
		if err != nil {
			return err
		}
		result.(map[string]any)["description"] = description
		return nil
	}
	return errors.New("SCREENSHOT_UNAVAILABLE")
}

// Wait on a change in the projected screen. Animation pixels and capture
// timestamps cannot advance a decision. No input is issued by this wait.
func (s *Service) waitForScreenChange(ctx context.Context, session Session) (Session, error) {
	return s.executeTool(ctx, session, "device.observe", map[string]any{
		"tree": true, "deviceId": session.Screen.DeviceID, "waitForChange": true,
	})
}

func (s *Service) callTool(ctx context.Context, session Session, method string, params map[string]any) (any, error) {
	wait := method == "device.observe" && params["waitForChange"] == true && session.Screen != nil
	if wait {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
	}
	for {
		result, err := s.Call(ctx, session.WorkspaceID, method, params)
		if err != nil {
			return nil, err
		}
		value, err := jsonValue(result)
		if err != nil || method != "device.observe" {
			return value, err
		}
		view, _ := value.(map[string]any)
		if session.LiveOnly {
			if view["source"] != "live" || view["stale"] == true {
				return nil, errors.New("AGENT_LIVE_OBSERVATION_REQUIRED")
			}
			if view["appId"] != session.Target.App {
				return nil, errors.New("AGENT_APP_CHANGED")
			}
		}
		if !wait {
			return value, nil
		}
		next := compactScreen(ToolCall{Params: encode(params)}, view)
		if next == nil || next.AppID != session.Screen.AppID || !reflect.DeepEqual(next.Nodes, session.Screen.Nodes) {
			return value, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
}
