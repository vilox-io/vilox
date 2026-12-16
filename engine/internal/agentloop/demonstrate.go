package agentloop

import (
	"context"
	"errors"
	"fmt"
)

// Demonstrate applies one human-supplied action to the current live
// observation of a session that is waiting for an answer or a step-budget
// continuation. Native execution, readback and the next model turn continue
// through the existing executeTool path.
func (s *Service) Demonstrate(ctx context.Context, workspace string, params map[string]any) (Session, error) {
	sessionID := stringValue(params["sessionId"])
	ctx, finish, err := s.beginTurn(ctx, workspace, sessionID)
	if err != nil {
		return Session{}, err
	}
	defer finish()

	session, revision, err := s.get(ctx, workspace, sessionID)
	if err != nil {
		return Session{}, err
	}
	session.Revision = revision
	if err := s.validateApplication(ctx, workspace, session.Target); err != nil {
		return Session{}, err
	}

	if session.Status != StatusWaitingUser || session.Pending == nil ||
		(session.Pending.Kind != "answer" && session.Pending.Kind != "step_budget") {
		return Session{}, errors.New("AGENT_DEMONSTRATION_NOT_WAITING")
	}
	if session.Target.DeviceID == "" {
		return Session{}, errors.New("AGENT_TARGET_DEVICE_REQUIRED")
	}

	action, _ := params["action"].(string)
	if action != "tap" && action != "longPress" {
		return Session{}, errors.New("AGENT_DEMONSTRATION_ACTION_INVALID")
	}
	nodeRef := intParam(params["nodeRef"])
	observationID := stringValue(params["observationId"])
	actParams := map[string]any{
		"deviceId":      session.Target.DeviceID,
		"observationId": observationID,
		"nodeRef":       float64(nodeRef),
		"action":        action,
		"source":        "demonstration",
	}
	if err := session.resolveAction(actParams); err != nil {
		return Session{}, err
	}

	session.Pending = nil
	session.Status = StatusPlanning
	// A human demonstration replies to the pending turn, like agent.message.
	// Reset the per-turn budget so step_budget pauses can continue the session.
	session.Step = 0
	s.appendMessage(&session, MessageUser, fmt.Sprintf("人工示范 %s 节点 %d。", action, nodeRef), map[string]any{
		"source":        "demonstration",
		"action":        action,
		"observationId": observationID,
		"nodeRef":       nodeRef,
	})
	if err := s.put(ctx, &session, "agent.session.demonstrated", map[string]any{
		"source":        "demonstration",
		"action":        action,
		"observationId": observationID,
		"nodeRef":       nodeRef,
	}); err != nil {
		return Session{}, err
	}
	return s.executeTool(ctx, session, "device.act", actParams)
}
