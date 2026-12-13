package agentloop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/vilox-io/vilox/engine/internal/store"
)

func (s *Service) Create(ctx context.Context, workspace string, params map[string]any) (Session, error) {
	if workspace == "" {
		return Session{}, errors.New("WORKSPACE_REQUIRED")
	}
	text, _ := params["text"].(string)
	if strings.TrimSpace(text) == "" {
		return Session{}, errors.New("AGENT_INPUT_REQUIRED")
	}
	target := Target{WorkspaceID: workspace}
	if raw, ok := params["target"].(map[string]any); ok {
		if v, _ := raw["workspaceId"].(string); v != "" && v != workspace {
			return Session{}, errors.New("AGENT_WORKSPACE_SWITCH_DENIED")
		}
		target.DeviceID, _ = raw["deviceId"].(string)
		target.App = raw["app"]
	}
	if v, _ := params["deviceId"].(string); v != "" {
		target.DeviceID = v
	}
	if err := validateCreateTarget(target); err != nil {
		return Session{}, err
	}
	budget := defaultBudget(intParam(params["stepBudget"]))
	now := store.Now()
	session := Session{
		ID: store.ID("agent"), WorkspaceID: workspace, Title: firstLine(text), Status: StatusInput,
		Target: target, StepBudget: budget, Messages: []Message{}, Calls: []ToolCall{}, CreatedAt: now, UpdatedAt: now,
	}
	s.appendMessage(&session, MessageUser, strings.TrimSpace(text), nil)
	session.Status = StatusPlanning
	if err := s.put(ctx, &session, "agent.session.created", map[string]any{"title": session.Title, "target": session.Target}); err != nil {
		return Session{}, err
	}
	return s.Step(ctx, workspace, map[string]any{"sessionId": session.ID})
}

func (s *Service) Get(ctx context.Context, workspace string, params map[string]any) (Session, error) {
	session, _, err := s.get(ctx, workspace, stringValue(params["sessionId"]))
	return session, err
}

func (s *Service) List(ctx context.Context, workspace string) ([]Session, error) {
	rows, err := s.Store.List(ctx, sessionKind, workspace)
	if err != nil {
		return nil, err
	}
	sessions := []Session{}
	for _, raw := range rows {
		var session Session
		if json.Unmarshal(raw, &session) == nil {
			sessions = append(sessions, session)
		}
	}
	return sessions, nil
}

func (s *Service) Message(ctx context.Context, workspace string, params map[string]any) (Session, error) {
	session, revision, err := s.get(ctx, workspace, stringValue(params["sessionId"]))
	if err != nil {
		return Session{}, err
	}
	session.Revision = revision
	if terminal(session.Status) {
		return Session{}, errors.New("AGENT_SESSION_TERMINAL")
	}
	text, _ := params["text"].(string)
	if strings.TrimSpace(text) == "" {
		return Session{}, errors.New("AGENT_INPUT_REQUIRED")
	}
	s.appendMessage(&session, MessageUser, strings.TrimSpace(text), nil)
	// A user message starts a new turn: the step budget counts this turn's
	// autonomous steps, so the counter resets here regardless of how far the
	// previous turn got.
	session.Step = 0
	if session.Status == StatusWaitingUser {
		session.Pending = nil
		session.Status = StatusPlanning
	} else if session.Status == StatusInput || session.Status == StatusObserving || session.Status == StatusToolCall {
		session.Status = StatusPlanning
	}
	if err = s.put(ctx, &session, "agent.session.message", map[string]any{"role": MessageUser}); err != nil {
		return Session{}, err
	}
	return s.Step(ctx, workspace, map[string]any{"sessionId": session.ID})
}

func (s *Service) Approve(ctx context.Context, workspace string, params map[string]any) (Session, error) {
	session, revision, err := s.get(ctx, workspace, stringValue(params["sessionId"]))
	if err != nil {
		return Session{}, err
	}
	session.Revision = revision
	if session.Status != StatusWaitingUser || session.Pending == nil {
		return Session{}, errors.New("AGENT_APPROVAL_NOT_PENDING")
	}
	approved := true
	if value, ok := params["approved"].(bool); ok {
		approved = value
	}
	pending := *session.Pending
	session.Pending = nil
	if !approved {
		// Denying a step-budget continuation is not an error: the user simply
		// does not want the loop to keep burning steps on its own. The session
		// parks in observing state and the next user message steers it. Real
		// operation denials (install, overwrite, ...) still fail the session
		// because the loop cannot meaningfully continue without them.
		if pending.Kind == "step_budget" {
			s.appendMessage(&session, MessageSystem, "好的，这一轮就到这里。告诉我下一步怎么做。", nil)
			session.Status = StatusObserving
			if err = s.put(ctx, &session, "agent.session.wait", map[string]any{"reason": "step_budget_denied"}); err != nil {
				return Session{}, err
			}
			return session, nil
		}
		s.appendMessage(&session, MessageSystem, "用户拒绝了需要确认的操作。", map[string]any{"approval": pending})
		session.Status = StatusFailed
		session.Error = "AGENT_APPROVAL_DENIED"
		if err = s.put(ctx, &session, "agent.session.failed", map[string]any{"error": session.Error}); err != nil {
			return Session{}, err
		}
		return session, nil
	}
	s.appendMessage(&session, MessageSystem, "用户批准了需要确认的操作。", map[string]any{"approval": pending})
	session.Status = StatusPlanning
	if err = s.put(ctx, &session, "agent.session.approved", map[string]any{"approval": pending.ID}); err != nil {
		return Session{}, err
	}
	return s.executeApproved(ctx, session, pending)
}

func (s *Service) Cancel(ctx context.Context, workspace string, params map[string]any) (Session, error) {
	session, revision, err := s.get(ctx, workspace, stringValue(params["sessionId"]))
	if err != nil {
		return Session{}, err
	}
	session.Revision = revision
	if terminal(session.Status) {
		return session, nil
	}
	session.Status = StatusCancelled
	session.Error = "AGENT_CANCELLED"
	s.appendMessage(&session, MessageSystem, "会话已取消。", nil)
	if err = s.put(ctx, &session, "agent.session.cancelled", nil); err != nil {
		return Session{}, err
	}
	return session, nil
}

func (s *Service) Step(ctx context.Context, workspace string, params map[string]any) (Session, error) {
	session, revision, err := s.get(ctx, workspace, stringValue(params["sessionId"]))
	if err != nil {
		return Session{}, err
	}
	session.Revision = revision
	if terminal(session.Status) || session.Status == StatusWaitingUser {
		return session, nil
	}
	if session.Step >= session.StepBudget {
		// The budget caps one turn's autonomous steps, never the session's
		// life: the loop stops and asks, and any user reply — "继续" or a new
		// instruction — resets the counter and resumes. A failed session is
		// terminal, a paused one is a conversation.
		session.Status = StatusWaitingUser
		session.Pending = &Approval{
			ID:        store.ID("approval"),
			Kind:      "step_budget",
			Reason:    fmt.Sprintf("这一轮已连续执行 %d 步还没有结论。回复「继续」让它接着做，或直接给出新的指示。", session.Step),
			CreatedAt: store.Now(),
		}
		s.appendMessage(&session, MessageAssistant, session.Pending.Reason, map[string]any{"approval": session.Pending})
		_ = s.put(ctx, &session, "agent.session.waiting_user", map[string]any{"approval": session.Pending, "reason": "step_budget"})
		return session, nil
	}
	if s.Model == nil {
		session.Status = StatusFailed
		session.Error = "AGENT_MODEL_UNAVAILABLE"
		_ = s.put(ctx, &session, "agent.session.failed", map[string]any{"error": session.Error})
		return session, errors.New(session.Error)
	}
	output, err := s.Model(ctx, workspace, systemPrompt, loopPrompt(session))
	if err != nil {
		session.Status = StatusFailed
		session.Error = "MODEL_UNAVAILABLE"
		s.appendMessage(&session, MessageSystem, "模型调用失败。", map[string]any{"error": err.Error()})
		_ = s.put(ctx, &session, "agent.session.failed", map[string]any{"error": session.Error})
		return session, err
	}
	var reply modelReply
	if err = json.Unmarshal(output, &reply); err != nil {
		session.Status = StatusFailed
		session.Error = "AGENT_MODEL_OUTPUT_INVALID"
		s.appendMessage(&session, MessageSystem, "模型输出不是合法 JSON。", nil)
		_ = s.put(ctx, &session, "agent.session.failed", map[string]any{"error": session.Error})
		return session, errors.New(session.Error)
	}
	session.Step++
	switch reply.Type {
	case ActionTool:
		return s.performTool(ctx, session, reply)
	case ActionAsk:
		s.appendMessage(&session, MessageAssistant, reply.Text, map[string]any{"reason": reply.Reason})
		session.Status = StatusWaitingUser
		session.Pending = &Approval{ID: store.ID("approval"), Kind: "answer", Reason: firstNonEmpty(reply.Reason, reply.Text), CreatedAt: store.Now()}
		err = s.put(ctx, &session, "agent.session.waiting_user", map[string]any{"approval": session.Pending})
		return session, err
	case ActionDone:
		var result map[string]any
		if len(reply.Result) != 0 {
			_ = json.Unmarshal(reply.Result, &result)
			result = sanitizeResult(result).(map[string]any)
		}
		session.Result = result
		session.Status = StatusDone
		s.appendMessage(&session, MessageAssistant, reply.Text, map[string]any{
			"result": result, "evidence": reportEvidence(result, session.Calls),
		})
		err = s.put(ctx, &session, "agent.session.done", map[string]any{"result": result})
		return session, err
	case ActionFail:
		session.Status = StatusFailed
		session.Error = firstNonEmpty(reply.Text, "AGENT_FAILED")
		s.appendMessage(&session, MessageAssistant, reply.Text, nil)
		err = s.put(ctx, &session, "agent.session.failed", map[string]any{"error": session.Error})
		return session, err
	case ActionWait:
		s.appendMessage(&session, MessageAssistant, reply.Text, map[string]any{"reason": reply.Reason})
		session.Status = StatusObserving
		err = s.put(ctx, &session, "agent.session.wait", map[string]any{"reason": reply.Reason})
		return session, err
	default:
		session.Status = StatusFailed
		session.Error = "AGENT_MODEL_ACTION_INVALID"
		s.appendMessage(&session, MessageSystem, "模型返回了未知动作。", map[string]any{"action": reply.Type})
		_ = s.put(ctx, &session, "agent.session.failed", map[string]any{"error": session.Error})
		return session, errors.New(session.Error)
	}
}

func (s *Service) performTool(ctx context.Context, session Session, reply modelReply) (Session, error) {
	method := strings.TrimSpace(reply.Method)
	if !AllowedTool(method) {
		session.Status = StatusFailed
		session.Error = "AGENT_TOOL_NOT_ALLOWED"
		s.appendMessage(&session, MessageSystem, "模型选择了白名单外工具。", map[string]any{"method": method})
		_ = s.put(ctx, &session, "agent.session.failed", map[string]any{"error": session.Error, "method": method})
		return session, errors.New(session.Error)
	}
	params := decode(reply.Params)
	encoded := encode(params)
	if err := ValidateTarget(method, session.Target, encoded); err != nil {
		session.Status = StatusFailed
		session.Error = err.Error()
		s.appendMessage(&session, MessageSystem, "工具参数试图切换固定目标，已拒绝。", map[string]any{"method": method})
		_ = s.put(ctx, &session, "agent.session.failed", map[string]any{"error": session.Error, "method": method})
		return session, err
	}
	if kind, reason := RiskApproval(method, encoded); kind != "" {
		approval := &Approval{ID: store.ID("approval"), Kind: kind, Reason: reason, Method: method, Params: encoded, CreatedAt: store.Now()}
		session.Pending = approval
		session.Status = StatusWaitingUser
		s.appendMessage(&session, MessageAssistant, firstNonEmpty(reply.Text, "需要用户确认后才能继续。"), map[string]any{"approval": approval})
		err := s.put(ctx, &session, "agent.session.approval_required", map[string]any{"approval": approval})
		return session, err
	}
	return s.executeTool(ctx, session, method, params)
}

func (s *Service) executeApproved(ctx context.Context, session Session, pending Approval) (Session, error) {
	if pending.Method == "" {
		return s.Step(ctx, session.WorkspaceID, map[string]any{"sessionId": session.ID})
	}
	params := decode(pending.Params)
	return s.executeTool(ctx, session, pending.Method, params)
}

func (s *Service) executeTool(ctx context.Context, session Session, method string, params map[string]any) (Session, error) {
	if s.Call == nil {
		return Session{}, errors.New("AGENT_DISPATCH_UNAVAILABLE")
	}
	call := ToolCall{ID: store.ID("call"), Method: method, Params: encode(sanitizeResult(params)), Status: "running", StartedAt: store.Now()}
	session.Calls = append(session.Calls, call)
	session.Status = StatusToolCall
	s.appendMessage(&session, MessageTool, fmt.Sprintf("调用 `%s`。", method), map[string]any{"toolCallId": call.ID, "method": method})
	if err := s.put(ctx, &session, "agent.tool.started", map[string]any{"toolCallId": call.ID, "method": method}); err != nil {
		return session, err
	}
	result, err := s.Call(ctx, session.WorkspaceID, method, params)
	call.EndedAt = store.Now()
	if err == nil {
		result, err = jsonValue(result)
	}
	if err != nil {
		call.Status = "failed"
		call.Error = err.Error()
		s.updateCall(&session, call)
		if occupancyConflict(err) {
			approval := &Approval{ID: store.ID("approval"), Kind: ApprovalOccupancyConflict, Reason: "设备正被其他执行或手动操作占用；需要你确认是否继续等待/改用当前设备。", CreatedAt: store.Now()}
			session.Pending = approval
			session.Status = StatusWaitingUser
			s.appendMessage(&session, MessageTool, "设备占用冲突，等待用户决策。", map[string]any{"toolCallId": call.ID, "method": method, "error": err.Error(), "approval": approval})
			_ = s.put(ctx, &session, "agent.session.approval_required", map[string]any{"approval": approval, "toolCallId": call.ID, "error": err.Error()})
			return session, nil
		}
		session.Status = StatusFailed
		session.Error = err.Error()
		s.appendMessage(&session, MessageTool, "工具调用失败。", map[string]any{"toolCallId": call.ID, "method": method, "error": err.Error()})
		_ = s.put(ctx, &session, "agent.session.failed", map[string]any{"error": session.Error, "toolCallId": call.ID})
		return session, err
	}
	call.Status = "done"
	preserved, preservedRefs := s.preserveObservation(ctx, session.WorkspaceID, method, result)
	call.Result = encode(sanitizeResult(preserved))
	call.Evidence = mergeEvidenceRefs(preservedRefs, evidenceRefs(preserved))
	session.Status = StatusObserving
	s.updateCall(&session, call)
	s.appendMessage(&session, MessageTool, "工具调用完成。", map[string]any{"toolCallId": call.ID, "method": method, "evidence": call.Evidence})
	if err = s.put(ctx, &session, "agent.tool.finished", map[string]any{"toolCallId": call.ID, "method": method, "evidence": call.Evidence}); err != nil {
		return session, err
	}
	return s.Step(ctx, session.WorkspaceID, map[string]any{"sessionId": session.ID})
}

func (s *Service) updateCall(session *Session, call ToolCall) {
	for index := range session.Calls {
		if session.Calls[index].ID == call.ID {
			session.Calls[index] = call
			session.UpdatedAt = store.Now()
			return
		}
	}
}

func terminal(status string) bool {
	return status == StatusDone || status == StatusFailed || status == StatusCancelled
}

func firstLine(text string) string {
	text = strings.TrimSpace(text)
	if index := strings.IndexByte(text, '\n'); index >= 0 {
		text = text[:index]
	}
	if len([]rune(text)) > 80 {
		return string([]rune(text)[:80])
	}
	return text
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func occupancyConflict(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToUpper(err.Error())
	return strings.Contains(text, "DEVICE_BUSY") || strings.Contains(text, "OCCUP") || strings.Contains(text, "占用")
}

func stringValue(value any) string {
	text, _ := value.(string)
	return text
}

func intParam(value any) int {
	switch typed := value.(type) {
	case int:
		return typed
	case int64:
		return int(typed)
	case float64:
		return int(typed)
	case json.Number:
		parsed, _ := typed.Int64()
		return int(parsed)
	default:
		return 0
	}
}
