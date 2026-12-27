package agentloop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode"

	"github.com/vilox-io/vilox-device/providers"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/model"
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
	target := Target{WorkspaceID: workspace, AppID: stringValue(params["appId"])}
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
	liveOnly, _ := params["liveOnly"].(bool)
	library, _ := params["library"].(bool)
	if library && (liveOnly || target.App != nil || target.AppID != "") {
		return Session{}, errors.New("AGENT_LIBRARY_TARGET_CONFLICT")
	}
	launch, startApp := params["launch"].(map[string]any)
	if startApp && !liveOnly {
		return Session{}, errors.New("AGENT_LIVE_TARGET_REQUIRED")
	}
	if startApp && SensitiveLaunchParams(launch) {
		return Session{}, errors.New("AGENT_LAUNCH_SENSITIVE_INPUT")
	}
	if liveOnly {
		app, _ := target.App.(string)
		if strings.TrimSpace(target.DeviceID) == "" || strings.TrimSpace(app) == "" {
			return Session{}, errors.New("AGENT_LIVE_TARGET_REQUIRED")
		}
	}
	inputFields, err := validateLocalInputFields(params["localInputFields"], text, liveOnly)
	if err != nil {
		return Session{}, err
	}
	if err := s.validateApplication(ctx, workspace, target); err != nil {
		return Session{}, err
	}
	budget := defaultBudget(intParam(params["stepBudget"]))
	now := store.Now()
	session := Session{
		Turn:             1,
		LiveOnly:         liveOnly,
		Library:          library,
		MainConnectionID: stringValue(params["mainConnectionId"]),
		LocalInputFields: inputFields,
		ID:               store.ID("agent"), WorkspaceID: workspace, Title: firstLine(text), Status: StatusInput,
		Target: target, StepBudget: budget, Messages: []Message{}, Calls: []ToolCall{}, CreatedAt: now, UpdatedAt: now,
	}
	ctx, finish, err := s.beginTurn(ctx, workspace, session.ID)
	if err != nil {
		return Session{}, err
	}
	defer finish()
	s.appendMessage(&session, MessageUser, strings.TrimSpace(text), nil)
	session.Status = StatusPlanning
	if err := s.put(ctx, &session, "agent.session.created", map[string]any{"title": session.Title, "target": session.Target}); err != nil {
		return Session{}, err
	}
	if startApp {
		setup := cloneMap(launch)
		setup["deviceId"], setup["appId"] = target.DeviceID, target.App
		return s.executeTool(ctx, session, "app.launch", setup)
	}
	return s.step(ctx, workspace, session.ID)
}

var publicFieldName = regexp.MustCompile(`^\pL[\pL\p{Nd} _-]{0,31}$`)

// The caller can label fields only with names already visible in the redacted task.
func validateLocalInputFields(raw any, task string, liveOnly bool) (map[string]string, error) {
	if raw == nil {
		return nil, nil
	}
	invalid := errors.New("AGENT_LOCAL_INPUT_FIELDS_INVALID")
	object, ok := raw.(map[string]any)
	if !ok || !liveOnly {
		return nil, invalid
	}
	published := redactSensitiveText(task)
	fields := make(map[string]string, len(object))
	seen := make(map[string]bool, len(object))
	for id, value := range object {
		if strings.TrimSpace(id) == "" || strings.IndexFunc(id, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
			return nil, invalid
		}
		name, ok := value.(string)
		if !ok || strings.TrimSpace(name) != name || !publicFieldName.MatchString(name) ||
			sensitiveText(name) || !strings.Contains(published, name) {
			return nil, invalid
		}
		folded := strings.ToLower(name)
		if _, isID := object[name]; isID || seen[folded] {
			return nil, invalid
		}
		fields[id] = name
		seen[folded] = true
	}
	return fields, nil
}

func (s *Service) Get(ctx context.Context, workspace string, params map[string]any) (Session, error) {
	session, _, err := s.get(ctx, workspace, stringValue(params["sessionId"]))
	return projectSession(session), err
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
			sessions = append(sessions, projectSession(session))
		}
	}
	return sessions, nil
}

func (s *Service) Message(ctx context.Context, workspace string, params map[string]any) (Session, error) {
	id := stringValue(params["sessionId"])
	text := strings.TrimSpace(stringValue(params["text"]))
	if text == "" {
		return Session{}, errors.New("AGENT_INPUT_REQUIRED")
	}
	background, _ := params["background"].(bool)
	var queued func()
	if background {
		queued = func() {
			if s.OnStarted == nil {
				return
			}
			if snapshot, _, err := s.get(ctx, workspace, id); err == nil {
				s.confirmStarted(snapshot)
			}
		}
	}
	var turnCtx context.Context
	var finish func()
	for {
		accepted, err := s.Activities.steer(ctx, workspace, id, text, queued)
		if err != nil {
			return Session{}, err
		}
		if accepted {
			return s.Get(context.WithoutCancel(ctx), workspace, params)
		}
		turnCtx, finish, err = s.beginTurn(ctx, workspace, id)
		if errors.Is(err, errSessionActive) {
			continue
		}
		if err != nil {
			return Session{}, err
		}
		break
	}
	defer finish()
	session, _, err := s.get(turnCtx, workspace, id)
	if err != nil {
		return Session{}, err
	}
	if session.OutcomeBlocked {
		return Session{}, errors.New("AGENT_OUTCOME_UNKNOWN_REVIEW_REQUIRED")
	}
	if err := s.validateApplication(turnCtx, workspace, session.Target); err != nil {
		return Session{}, err
	}
	if session.Archived {
		return Session{}, errors.New("AGENT_SESSION_ARCHIVED")
	}
	if terminal(session.Status) {
		session.Turn++
	}
	if webApprovalRetained(session.Pending) {
		// A new instruction abandons the pending Web action. Its approval can
		// never dispatch after this point, so the retained debugger binding
		// loses its purpose and closes with the abandonment.
		if err := s.releaseWebBinding(turnCtx, &session); err != nil {
			_ = s.put(turnCtx, &session, "agent.session.failed", map[string]any{"error": session.Error})
			return Session{}, err
		}
	}
	session.Status = StatusPlanning
	session.Pending = nil
	session.Result = nil
	session.Error = ""
	session.Step = 0
	session.Screen = nil
	s.appendMessage(&session, MessageUser, strings.TrimSpace(text), nil)
	if err = s.put(turnCtx, &session, "agent.session.message", map[string]any{"role": MessageUser}); err != nil {
		return Session{}, err
	}
	return s.step(turnCtx, workspace, session.ID)
}

func (s *Service) Approve(ctx context.Context, workspace string, params map[string]any) (Session, error) {
	id := stringValue(params["sessionId"])
	ctx, finish, err := s.beginTurn(ctx, workspace, id)
	if err != nil {
		return Session{}, err
	}
	defer finish()
	session, revision, err := s.get(ctx, workspace, id)
	if err != nil {
		return Session{}, err
	}
	session.Revision = revision
	if err := s.validateApplication(ctx, workspace, session.Target); err != nil {
		return Session{}, err
	}
	if session.Status != StatusWaitingUser || session.Pending == nil {
		return Session{}, errors.New("AGENT_APPROVAL_NOT_PENDING")
	}
	if stringValue(params["approvalId"]) != session.Pending.ID {
		return Session{}, errors.New("AGENT_APPROVAL_SUPERSEDED")
	}
	approved, ok := params["approved"].(bool)
	if !ok || session.Pending.Kind == "answer" {
		return Session{}, errors.New("AGENT_APPROVAL_DECISION_REQUIRED")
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
		s.appendMessage(&session, MessageSystem, "用户拒绝了需要确认的操作。", map[string]any{"approval": publicApproval(pending)})
		session.Status = StatusFailed
		session.Error = "AGENT_APPROVAL_DENIED"
		if err = s.put(ctx, &session, "agent.session.failed", map[string]any{"error": session.Error}); err != nil {
			return Session{}, err
		}
		return session, nil
	}
	if pending.Kind == "step_budget" {
		session.Step = 0
		session.Turn++
		s.appendMessage(&session, MessageSystem, "已继续当前任务。", nil)
	} else {
		s.appendMessage(&session, MessageSystem, "用户批准了需要确认的操作。", map[string]any{"approval": publicApproval(pending)})
	}
	session.Status = StatusPlanning
	if err = s.put(ctx, &session, "agent.session.approved", map[string]any{"approval": pending.ID}); err != nil {
		return Session{}, err
	}
	return s.executeApproved(model.WithMainConnection(ctx, session.MainConnectionID), session, pending)
}

func (s *Service) Cancel(ctx context.Context, workspace string, params map[string]any) (Session, error) {
	id := stringValue(params["sessionId"])
	ctx, finish, err := s.Activities.Cancel(ctx, workspace, id)
	if err != nil {
		return Session{}, err
	}
	defer finish()
	session, revision, err := s.get(ctx, workspace, id)
	if err != nil {
		return Session{}, err
	}
	session.Revision = revision
	if terminal(session.Status) {
		return session, nil
	}
	session.Status = StatusCancelled
	session.Pending = nil
	session.interruptCalls("AGENT_CANCELLED")
	session.Error = "AGENT_CANCELLED"
	s.appendMessage(&session, MessageSystem, "会话已取消。", nil)
	if err = s.put(ctx, &session, "agent.session.cancelled", nil); err != nil {
		return Session{}, err
	}
	return session, nil
}

func (s *Service) Step(ctx context.Context, workspace string, params map[string]any) (Session, error) {
	id := stringValue(params["sessionId"])
	ctx, finish, err := s.beginTurn(ctx, workspace, id)
	if err != nil {
		return Session{}, err
	}
	defer finish()
	session, _, err := s.get(ctx, workspace, id)
	if err != nil {
		return Session{}, err
	}
	if session.OutcomeBlocked {
		return Session{}, errors.New("AGENT_OUTCOME_UNKNOWN_REVIEW_REQUIRED")
	}
	if err := s.validateApplication(ctx, workspace, session.Target); err != nil {
		return Session{}, err
	}
	if terminal(session.Status) || session.Status == StatusWaitingUser {
		return projectSession(session), nil
	}
	session.Status = StatusPlanning
	if err := s.put(ctx, &session, "agent.session.step", map[string]any{"step": session.Step}); err != nil {
		return Session{}, err
	}
	return s.step(ctx, workspace, id)
}

func (s Session) liveDecision() bool {
	return s.modelCapability() == model.DecideCapability
}

func (s *Service) step(ctx context.Context, workspace, id string) (Session, error) {
	if err := ctx.Err(); err != nil {
		return Session{}, err
	}
	session, revision, err := s.get(ctx, workspace, id)
	if err != nil {
		return Session{}, err
	}
	session.Revision = revision
	if terminal(session.Status) || session.Status == StatusWaitingUser {
		return session, nil
	}
	if _, err := s.acceptInputs(ctx, &session); err != nil {
		return Session{}, err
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
	ctx = model.WithMainConnection(ctx, session.MainConnectionID)
	capability := session.modelCapability()
	respond := s.Generate
	if capability == model.DecideCapability {
		respond = s.Decide
	}
	if respond == nil {
		session.Status = StatusFailed
		session.Error = "AGENT_MODEL_UNAVAILABLE"
		_ = s.put(ctx, &session, "agent.session.failed", map[string]any{"error": session.Error})
		return session, errors.New(session.Error)
	}
	live := session.liveDecision()
	instructions := systemPrompt
	if live {
		instructions = livePrompt
	}
	var modelInfo *promptModelInfo
	if !live {
		modelInfo = s.promptModelInfo(ctx, workspace, session)
	}
	if session.webToolsAllowed() {
		instructions += "\n" + webToolPrompt
	}
	instructions += "\n" + capabilityPrompt(capability, len(session.LocalInputFields) > 0)
	output, err := respond(s.recordCalls(ctx, &session, session.Step+1, ""), workspace, session.ID, instructions, loopPrompt(session, capability, modelInfo), session.actionSchema())
	if ctx.Err() != nil {
		return Session{}, ctx.Err()
	}
	// A new instruction invalidates a pending model decision. No input
	// from that decision has been sent to the device yet.
	changed, saveErr := s.acceptInputs(ctx, &session)
	if saveErr != nil {
		return Session{}, saveErr
	}
	if changed {
		return s.step(ctx, workspace, id)
	}
	if err != nil {
		if model.RejectedAction(err) {
			// The provider returned output that failed the strict wire decode
			// before dispatch. The decision was never executed, so this is a
			// transport-format failure, not a test result. Bounded repair
			// re-asks restate the encoding contract and name the rejected
			// schema properties; a third consecutive rejection parks the
			// session for manual continuation. Repair attempts cost a few
			// seconds and no device actions, while losing the cell costs the
			// entire exploration, so two repairs precede the park.
			if live && consecutiveOutputInvalid(session.ModelCalls) <= 2 {
				return s.repairDecisionWire(ctx, session, err)
			}
			return s.invalidReply(ctx, session, nil, err)
		}
		session.Status = StatusFailed
		session.Error = model.FailureCode(err)
		s.appendMessage(&session, MessageSystem, "模型调用失败。", map[string]any{"error": session.Error})
		_ = s.put(ctx, &session, "agent.session.failed", map[string]any{"error": session.Error})
		return session, err
	}
	var reply Action
	var fields map[string]json.RawMessage
	trimmedOutput := bytes.TrimSpace(output)
	if len(trimmedOutput) == 0 || trimmedOutput[0] != '{' {
		var envelope any
		if err := json.Unmarshal(trimmedOutput, &envelope); err != nil {
			return s.invalidReply(ctx, session, output, err)
		}
		return s.invalidReply(ctx, session, output, errors.New("AGENT_MODEL_RESULT_INVALID"))
	}
	if err = json.Unmarshal(trimmedOutput, &fields); err != nil {
		return s.invalidReply(ctx, session, output, err)
	}
	if err = json.Unmarshal(trimmedOutput, &reply); err != nil {
		if invalidActionEnvelope(fields) {
			return s.invalidReply(ctx, session, output, invalidActionStage("action_envelope"))
		}
		return s.invalidReply(ctx, session, output, err)
	}
	session.Step++
	if reply.Type != ActionTool && invalidNonToolFields(fields) {
		return s.rejectDecisionParams(ctx, session, output, invalidActionStage("non_tool_fields"))
	}
	switch reply.Type {
	case ActionTool:
		return s.performTool(ctx, session, capability, reply)
	case ActionAsk:
		var result map[string]json.RawMessage
		if len(reply.Result) > 0 && json.Unmarshal(reply.Result, &result) != nil {
			return s.invalidReply(ctx, session, reply.Result, invalidActionStage("ask_result"))
		}
		var data map[string]any
		rawRef, byRef := result["localInputNodeRef"]
		rawLabel, byLabel := result["localInputLabel"]
		if byRef || byLabel {
			if capability != model.DecideCapability || len(result) != 1 || byLabel != (len(session.LocalInputFields) > 0) {
				return s.invalidReply(ctx, session, reply.Result, invalidActionStage("local_input_binding"))
			}
			var ref int
			if byLabel {
				var label string
				if json.Unmarshal(rawLabel, &label) != nil {
					return s.invalidReply(ctx, session, reply.Result, invalidActionStage("local_input_label"))
				}
				if session.localInputComplete(label) {
					return s.rejectDecisionParams(ctx, session, reply.Result, invalidActionStage("local_input_complete"))
				}
				ref = session.Screen.localInputLabelRef(label)
			} else {
				number, valid := contracts.JSONInteger(rawRef)
				if !valid {
					return s.invalidReply(ctx, session, reply.Result, invalidActionStage("local_input_ref"))
				}
				ref = int(number)
			}
			data = session.Screen.localInputPendingData(ref)
			if data == nil {
				return s.rejectDecisionParams(ctx, session, reply.Result, invalidActionStage("local_input_target"))
			}
		}
		s.appendMessage(&session, MessageAssistant, reply.Text, map[string]any{"reason": reply.Reason})
		session.Status = StatusWaitingUser
		session.Pending = &Approval{ID: store.ID("approval"), Kind: "answer", Reason: firstNonEmpty(reply.Reason, reply.Text), Data: data, CreatedAt: store.Now()}
		err = s.put(ctx, &session, "agent.session.waiting_user", map[string]any{"approval": session.Pending})
		return session, err
	case ActionDone:
		var result map[string]any
		if len(reply.Result) != 0 {
			if err := json.Unmarshal(reply.Result, &result); err != nil || result == nil {
				return s.invalidReply(ctx, session, reply.Result, err)
			}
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
		if err = s.put(ctx, &session, "agent.session.wait", map[string]any{"reason": reply.Reason}); err != nil {
			return Session{}, err
		}
		if session.Web != nil {
			return s.executeTool(ctx, session, "web.observe", map[string]any{"deviceId": session.Target.DeviceID, "rootPath": session.Web.Binding.RootPath})
		}
		if session.Screen == nil {
			session.Status = StatusWaitingUser
			session.Pending = &Approval{ID: store.ID("approval"), Kind: "answer", Reason: "AGENT_WAIT_NEEDS_TARGET", CreatedAt: store.Now()}
			s.appendMessage(&session, MessageAssistant, "当前没有可观察的页面，请选择设备或补充目标。", nil)
			return session, s.put(ctx, &session, "agent.session.waiting_user", nil)
		}
		return s.waitForScreenChange(ctx, session)
	default:
		return s.invalidReply(ctx, session, output, invalidActionStage("action_type"))
	}
}

// Only fixed stage names may enter telemetry. Never record the model payload.
type invalidActionStage string

func (invalidActionStage) Error() string { return "AGENT_MODEL_ACTION_INVALID" }

func (s *Service) invalidReply(ctx context.Context, session Session, raw []byte, cause error) (Session, error) {
	details := map[string]any{"bytes": len(raw)}
	var stage invalidActionStage
	var syntax *json.SyntaxError
	var mismatch *json.UnmarshalTypeError
	field := model.InvalidActionField(cause)
	message := "模型返回的参数或结果必须是 JSON 对象。"
	session.Error = "AGENT_MODEL_RESULT_INVALID"
	switch {
	case field != "":
		session.Error = model.FailureCode(cause)
		details = map[string]any{"field": field}
		message = "模型返回的 " + field + " 字段无法解析为 JSON 对象。已保留之前的操作记录，可补充指令继续。"
	case model.RejectedAction(cause):
		session.Error = model.FailureCode(cause)
		details = map[string]any{}
		message = "模型返回的动作格式无效，这一步尚未执行。之前的操作记录已保留，可补充指令继续。"
	case errors.As(cause, &stage):
		session.Error = "AGENT_MODEL_ACTION_INVALID"
		details["cause"] = string(stage)
		message = "模型返回的动作类型、工具名或参数结构不符合协议定义。"
	case errors.As(cause, &syntax):
		session.Error = "AGENT_MODEL_JSON_INVALID"
		details["offset"] = syntax.Offset
		// A syntax error at the last byte can mean either a truncated
		// object or extra data after it. Diagnose only, never execute a prefix.
		decoder := json.NewDecoder(bytes.NewReader(raw))
		var first json.RawMessage
		switch err := decoder.Decode(&first); {
		case err == nil:
			details["cause"] = "trailing_data"
			tail := bytes.TrimSpace(raw[decoder.InputOffset():])
			details["trailingBytes"] = len(tail)
			if len(tail) == 1 && (tail[0] == '}' || tail[0] == ']') {
				details["cause"] = "extra_closing_delimiter"
			}
			message = "模型在完整 JSON 值之后又返回了额外内容。"
		case errors.Is(err, io.ErrUnexpectedEOF):
			details["cause"] = "incomplete"
			message = "模型响应在 JSON 结构结束前中断。"
		default:
			details["cause"] = "syntax"
			message = fmt.Sprintf("模型响应在第 %d 字节出现 JSON 语法错误。", syntax.Offset)
		}
	case errors.As(cause, &mismatch):
		session.Error = "AGENT_MODEL_FIELD_INVALID"
		details["field"] = mismatch.Field
		details["offset"] = mismatch.Offset
		details["expectedType"] = mismatch.Type.String()
		message = "模型响应的字段类型与动作定义不符。"
	}
	// Invalid model output is a decision error, not a test result. Nothing
	// was executed, so the session remains resumable; the next user input
	// starts a fresh decision with the same live facts. Raw provider text is
	// never stored or echoed.
	session.Status = StatusWaitingUser
	session.Pending = &Approval{ID: store.ID("approval"), Kind: "answer", Reason: session.Error, CreatedAt: store.Now()}
	if len(session.ModelCalls) > 0 {
		call := session.ModelCalls[len(session.ModelCalls)-1]
		call["errorCode"] = session.Error
		if stage != "" {
			call["outputInvalidStage"] = string(stage)
		}
	}
	details["error"] = session.Error
	s.appendMessage(&session, MessageSystem, message, details)
	if err := s.put(ctx, &session, "agent.session.waiting_user", details); err != nil {
		return session, err
	}
	return session, nil
}

// consecutiveOutputInvalid counts the trailing run of model calls rejected
// by the strict wire decode. A successful decision resets the run because
// its record carries no error code.
func consecutiveOutputInvalid(calls []map[string]any) int {
	count := 0
	for index := len(calls) - 1; index >= 0; index-- {
		if calls[index]["errorCode"] != "MODEL_OUTPUT_INVALID" {
			break
		}
		count++
	}
	return count
}

// repairDecisionWire gives the model exactly one bounded chance to correct a
// wire-encoding rejection. The feedback restates the format contract without
// echoing any rejected output, mirroring how rejectDecisionParams feeds a
// semantic rejection back into the loop instead of parking the session.
func (s *Service) repairDecisionWire(ctx context.Context, session Session, cause error) (Session, error) {
	details := map[string]any{"error": "MODEL_OUTPUT_INVALID", "cause": "wire_format"}
	message := "上一步输出不符合规定的传输格式，未执行。必须完整包含全部规定字段，params 与 result 严格遵守协议规定的编码。"
	if properties := model.RejectedActionProperties(cause); len(properties) > 0 {
		details["properties"] = properties
		message += "问题字段：" + strings.Join(properties, "、") + "。"
	}
	session.Status = StatusPlanning
	session.Pending = nil
	s.appendMessage(&session, MessageSystem, message, details)
	if err := s.put(ctx, &session, "agent.session.message", details); err != nil {
		return session, err
	}
	return s.step(ctx, session.WorkspaceID, session.ID)
}

func (s *Service) rejectDecisionParams(ctx context.Context, session Session, raw []byte, cause invalidActionStage) (Session, error) {
	if !session.liveDecision() || (session.Screen == nil && session.Web == nil) {
		return s.invalidReply(ctx, session, raw, cause)
	}

	details := map[string]any{"error": cause.Error(), "cause": string(cause)}
	session.Status = StatusPlanning
	session.Pending = nil
	s.appendMessage(&session, MessageSystem, "模型返回的动作类型、工具名或参数结构不符合协议定义。", details)
	if len(session.ModelCalls) > 0 {
		call := session.ModelCalls[len(session.ModelCalls)-1]
		call["errorCode"] = cause.Error()
		call["outputInvalidStage"] = string(cause)
	}
	if err := s.put(ctx, &session, "agent.session.message", details); err != nil {
		return session, err
	}
	return s.step(ctx, session.WorkspaceID, session.ID)
}

func rawMethodValue(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if bytes.Equal(trimmed, []byte("null")) {
		return "", false
	}
	var method string
	if json.Unmarshal(trimmed, &method) != nil {
		return "", false
	}
	return method, true
}

func invalidNonToolFields(fields map[string]json.RawMessage) bool {
	if rawMethod, ok := fields["method"]; ok {
		method, valid := rawMethodValue(rawMethod)
		if !valid || method != "" {
			return true
		}
	}
	if rawParams, ok := fields["params"]; ok {
		trimmed := bytes.TrimSpace(rawParams)
		if len(trimmed) == 0 || trimmed[0] != '{' {
			return true
		}
		var params map[string]any
		if json.Unmarshal(trimmed, &params) != nil || len(params) != 0 {
			return true
		}
	}
	return false
}

// invalidActionEnvelope classifies a decode failure as a malformed action
// instead of a generic field error when the raw envelope already shows an
// invalid tool method or invalid tool fields on a non-tool action.
func invalidActionEnvelope(fields map[string]json.RawMessage) bool {
	rawType, ok := fields["type"]
	if !ok {
		return false
	}
	var actionType string
	if json.Unmarshal(rawType, &actionType) != nil {
		return false
	}
	if actionType == ActionTool {
		rawMethod, ok := fields["method"]
		if !ok {
			return true
		}
		method, valid := rawMethodValue(rawMethod)
		if !valid || method == "" {
			return true
		}
		_, known := toolWhitelist[method]
		return !known
	}
	switch actionType {
	case ActionAsk, ActionDone, ActionFail, ActionWait:
		return invalidNonToolFields(fields)
	}
	return false
}

func (s *Service) performTool(ctx context.Context, session Session, capability string, reply Action) (Session, error) {
	method := reply.Method
	if _, known := toolWhitelist[method]; !known {
		return s.invalidReply(ctx, session, []byte(method), invalidActionStage("tool_method"))
	}
	params := map[string]any{}
	if len(reply.Params) > 0 {
		if err := json.Unmarshal(reply.Params, &params); err != nil || params == nil {
			return s.invalidReply(ctx, session, reply.Params, invalidActionStage("tool_params"))
		}
	}
	if method == "device.observe" {
		for key, value := range params {
			valid := false
			switch key {
			case "deviceId":
				_, valid = value.(string)
			case "tree":
				_, valid = value.(bool)
			case "visualQuestion":
				question, ok := value.(string)
				valid = ok && strings.TrimSpace(question) != ""
			}
			if !valid {
				return s.rejectDecisionParams(ctx, session, reply.Params, invalidActionStage("tool_params"))
			}
		}
	}
	if !session.allowedTool(capability, method) {
		if method == "app.launch" && session.targetAlreadyLaunched() {
			return s.rejectDecisionParams(ctx, session, reply.Params, invalidActionStage("already_launched"))
		}
		return s.rejectTool(ctx, session, capability, method)
	}
	if method == "app.launch" && SensitiveLaunchParams(params) {
		session.Status = StatusFailed
		session.Error = "AGENT_LAUNCH_SENSITIVE_INPUT"
		s.appendMessage(&session, MessageSystem, "启动参数包含敏感信息，已拒绝执行。", map[string]any{"method": method})
		_ = s.put(ctx, &session, "agent.session.failed", map[string]any{"error": session.Error, "method": method})
		return session, errors.New(session.Error)
	}
	if strings.HasPrefix(method, "web.") {
		webParams, err := session.webParams(method, params)
		if err != nil {
			// An invalid DOM ref was rejected before dispatch. The model can
			// inspect the current scope again without repeating an input.
			if session.Web != nil && session.liveDecision() && errors.Is(err, errNodeNotObserved) {
				return s.rejectDecisionParams(ctx, session, reply.Params, invalidActionStage("web_node_ref"))
			}
			session.Status = StatusWaitingUser
			session.Pending = &Approval{ID: store.ID("approval"), Kind: "answer", Reason: err.Error(), CreatedAt: store.Now()}
			s.appendMessage(&session, MessageAssistant, "当前网页无法确认操作目标，请核对页面和控件。", map[string]any{"reason": err.Error()})
			return session, s.put(ctx, &session, "agent.session.waiting_user", map[string]any{"reason": err.Error()})
		}
		params = webParams
		// Scrolling is a distinct action. A fresh observation must establish
		// visibility before the next click or fill decision.
		if method == "web.click" || method == "web.fill" {
			node := session.Web.Nodes[intParam(params["nodeRef"])-1]
			if !node.Visible {
				method = "web.scroll"
				delete(params, "text")
			}
		}
	}
	if method == "device.act" {
		delete(params, "source")
	}
	if method == "app.launch" && session.LiveOnly {
		// Test setup is supplied by the caller before the first model turn.
		delete(params, "arguments")
		delete(params, "abilityName")
	}
	if session.liveDecision() {
		// Bind to the exact session snapshot that produced this decision.
		// Explicit conflicting targets still go through the normal checks.
		deviceID := session.Target.DeviceID
		if deviceID == "" && session.Screen != nil {
			deviceID = session.Screen.DeviceID
		}
		if _, supplied := params["deviceId"]; !supplied && deviceID != "" {
			params["deviceId"] = deviceID
		}
		if _, supplied := params["appId"]; !supplied && (method == "app.launch" || method == "app.stop") {
			app := stringValue(session.Target.App)
			if app == "" && session.Screen != nil {
				app = session.Screen.AppID
			}
			if app != "" {
				params["appId"] = app
			}
		}
		if _, supplied := params["observationId"]; !supplied && method == "device.act" && session.Screen != nil && session.Screen.ObservationID != "" {
			params["observationId"] = session.Screen.ObservationID
		}
	}
	if method == "capture.start" || method == "capture.stop" {
		params["studioSessionId"] = session.ID
	}
	if (method == "app.launch" || method == "app.stop") && session.Target.App != nil {
		if app, ok := session.Target.App.(string); ok && app != "" && app != stringValue(params["appId"]) {
			session.Status = StatusFailed
			session.Error = "AGENT_APP_SWITCH_DENIED"
			if err := s.put(ctx, &session, "agent.session.failed", map[string]any{"error": session.Error}); err != nil {
				return session, err
			}
			return session, errors.New(session.Error)
		}
	}
	if method == "device.observe" {
		params["tree"] = true
		params["pixels"] = stringValue(params["visualQuestion"]) != ""
	}
	if method == "device.act" {
		if err := session.resolveAction(params); err != nil {
			var invalid invalidActionStage
			if errors.As(err, &invalid) {
				return s.rejectDecisionParams(ctx, session, reply.Params, invalid)
			}
			// The decision lacks a valid reference in the supplied frame.
			// No device call was made. Keep the decision error and its step cost.
			if session.liveDecision() && errors.Is(err, errNodeNotObserved) {
				return s.rejectDecisionParams(ctx, session, reply.Params, invalidActionStage("native_node_ref"))
			}
			if recoverableActionSelectionError(err) {
				return s.rejectActionAndObserve(ctx, session, method, params, err)
			}
			data := map[string]any{"reason": err.Error()}
			message := "当前页面无法唯一确认操作目标，请重新观察或示范。"
			if err.Error() == "AGENT_PROTECTED_INPUT" {
				// A rejected type action cannot stand in for a named input request.
				if nodeRef, ok := contracts.JSONInteger(params["nodeRef"]); ok && len(session.LocalInputFields) == 0 {
					for key, value := range session.Screen.localInputPendingData(int(nodeRef)) {
						data[key] = value
					}
				}
				if data["localInput"] == nil {
					message = "该输入字段受保护或无法确认保护状态，不能由模型代填。请在当前页面本机输入。"
				} else {
					message = "该输入字段受保护或无法确认保护状态，不能由模型代填。请在本机输入该字段。"
				}
			}
			session.Status = StatusWaitingUser
			session.Pending = &Approval{ID: store.ID("approval"), Kind: "answer", Reason: err.Error(), Data: data, CreatedAt: store.Now()}
			s.appendMessage(&session, MessageAssistant, message, data)
			return session, s.put(ctx, &session, "agent.session.waiting_user", data)
		}
	}
	if session.Target.AppID != "" {
		switch method {
		case "case.list", "catalog.list", "case.record.start", "run.start", "run.preflight":
			if stringValue(params["appId"]) == "" {
				params["appId"] = session.Target.AppID
			}
		}
	}
	if err := ValidateToolParams(method, params); err != nil {
		session.Status = StatusFailed
		session.Error = err.Error()
		s.appendMessage(&session, MessageSystem, "当前会话无法执行这项变更。", map[string]any{"error": session.Error})
		return session, s.put(ctx, &session, "agent.session.failed", map[string]any{"error": session.Error})
	}
	encoded := encode(params)
	if err := ValidateTarget(method, session.Target, encoded); err != nil {
		session.Status = StatusFailed
		session.Error = err.Error()
		s.appendMessage(&session, MessageSystem, "工具参数试图切换固定目标，已拒绝。", map[string]any{"method": method})
		_ = s.put(ctx, &session, "agent.session.failed", map[string]any{"error": session.Error, "method": method})
		return session, err
	}
	var pluginReview PluginReview
	if method == "plugin.invoke" {
		review, err := s.ReviewPlugin(ctx, session.WorkspaceID, stringValue(params["pluginId"]), stringValue(params["action"]))
		if err != nil {
			session.Status = StatusFailed
			session.Error = err.Error()
			return session, s.put(ctx, &session, "agent.session.failed", map[string]any{"error": session.Error})
		}
		if review.RequiresDecide && capability != model.DecideCapability {
			return s.rejectTool(ctx, session, capability, method)
		}
		pluginReview = review
	}
	primitive, scopeGated := appActionPrimitive(method, params)
	var resolution ScopeResolution
	if scopeGated {
		scopeReq := scopeRequestFor(session, method, params, primitive)
		resolution = s.resolveScope(ctx, scopeReq)
		if resolution.Scope != ScopeResettableTest {
			// Unclassified in-app input stops before dispatch. The internal
			// pending record keeps exact params and scope facts for the single
			// approved execution; messages, events and returned sessions only
			// carry the structured preview.
			preview := buildApprovalPreview(session, method, params, primitive, resolution)
			approval := &Approval{
				ID:        store.ID("approval"),
				Kind:      ApprovalAppAction,
				Risk:      "high",
				Reason:    stringValue(preview["impact"]),
				Method:    method,
				Params:    encoded,
				Internal:  scopeInternal(scopeReq, resolution),
				Data:      map[string]any{"preview": preview},
				CreatedAt: store.Now(),
			}
			session.Pending = approval
			session.Status = StatusWaitingUser
			public := publicApproval(*approval)
			s.appendMessage(&session, MessageAssistant, firstNonEmpty(reply.Text, "该操作涉及未确认归属的应用数据，需要你批准后才能执行。"), map[string]any{"approval": public})
			err := s.put(ctx, &session, "agent.session.approval_required", map[string]any{"approval": public})
			session.Pending = public
			return session, err
		}
	}
	if kind, reason := RiskApproval(method, encoded); kind != "" {
		if method == "plugin.invoke" {
			delete(params, "confirm")
			params["expectedVersion"] = pluginReview.Version
			encoded = encode(params)
			reason = pluginReview.Summary
		}
		approval := &Approval{ID: store.ID("approval"), Kind: kind, Risk: approvalRisk(method, params), Reason: reason, Method: method, Params: encoded, CreatedAt: store.Now()}
		session.Pending = approval
		session.Status = StatusWaitingUser
		s.appendMessage(&session, MessageAssistant, firstNonEmpty(reply.Text, "需要用户确认后才能继续。"), map[string]any{"approval": approval})
		err := s.put(ctx, &session, "agent.session.approval_required", map[string]any{"approval": approval})
		return session, err
	}
	settlement := dispatchSettlement{}
	if scopeGated {
		settlement.scope = resolution.Scope
	}
	return s.executeTool(ctx, session, method, params, settlement)
}

func (s *Service) rejectTool(ctx context.Context, session Session, capability, method string) (Session, error) {
	session.Status = StatusFailed
	session.Error = "AGENT_TOOL_NOT_ALLOWED"
	s.appendMessage(&session, MessageSystem, "模型选择了当前角色不可用的工具。", map[string]any{"method": method, "capability": capability})
	_ = s.put(ctx, &session, "agent.session.failed", map[string]any{"error": session.Error, "method": method, "capability": capability})
	return session, errors.New(session.Error)
}

// A rejected parameter or selector decision never reached the device. Record
// the failed action fact, take a fresh observation, and let the model decide
// again from the new screen without replaying the rejected input.
func (s *Service) rejectActionAndObserve(ctx context.Context, session Session, method string, params map[string]any, actionErr error) (Session, error) {
	now := store.Now()
	call := ToolCall{
		Turn: session.Turn, ID: store.ID("call"), Method: method,
		Params: encode(sanitizeResult(rejectedActionTarget(params))),
		Status: "failed", Outcome: OutcomeRejectedBeforeEffect, Error: actionErr.Error(), StartedAt: now, EndedAt: now,
	}
	session.Calls = append(session.Calls, call)
	s.appendMessage(&session, MessageTool, fmt.Sprintf("调用 `%s`。", method), map[string]any{"toolCallId": call.ID, "method": method})
	s.appendMessage(&session, MessageTool, "工具调用失败。", map[string]any{"toolCallId": call.ID, "method": method, "error": call.Error})

	deviceID := session.Target.DeviceID
	if deviceID == "" && session.Screen != nil {
		deviceID = session.Screen.DeviceID
	}
	if deviceID == "" {
		session.Status = StatusFailed
		session.Error = "AGENT_LIVE_OBSERVATION_REQUIRED"
		_ = s.put(ctx, &session, "agent.session.failed", map[string]any{"error": session.Error})
		return session, errors.New(session.Error)
	}
	session.Status = StatusToolCall
	if err := s.put(ctx, &session, "agent.tool.failed", map[string]any{"toolCallId": call.ID, "method": method, "error": call.Error}); err != nil {
		return session, err
	}
	readback := map[string]any{"deviceId": deviceID, "tree": true}
	// A replacement observation owns the next action's refs. If the rejected
	// decision used a visual frame, bind fresh pixels to those new refs too.
	if prior := decidingObservation(session); prior != nil && !session.Screen.Protected &&
		!session.Screen.ValuesRedacted && observationScreenshotRef(decode(prior.Result), prior.Evidence) != "" {
		readback["pixels"] = true
	}
	return s.executeTool(ctx, session, "device.observe", readback)
}

func rejectedActionTarget(params map[string]any) map[string]any {
	target := map[string]any{}
	action := stringValue(params["action"])
	if action != "" {
		target["action"] = action
	}
	if ref, ok := contracts.JSONInteger(params["nodeRef"]); ok && ref > 0 {
		target["nodeRef"] = ref
	}
	if action == "tap" || action == "longPress" {
		if text, ok := params["targetText"].(string); ok && text != "" {
			target["targetText"] = screenText(text)
		}
	}
	if action == "scroll" {
		if direction, ok := params["direction"].(string); ok && direction != "" {
			target["direction"] = direction
		}
	}
	return target
}

func (s *Service) executeApproved(ctx context.Context, session Session, pending Approval) (Session, error) {
	if pending.Method == "" {
		return s.step(ctx, session.WorkspaceID, session.ID)
	}
	if pending.Kind == ApprovalAppAction {
		// The approval card showed one exact verdict. Re-resolve the frozen
		// facts before dispatch: a revoked declaration, a changed package
		// mapping, backend origin or network environment voids the approval
		// and nothing is sent. Native screen and Web document re-checks then
		// run as before inside the execution path.
		if err := s.revalidateScope(ctx, pending); err != nil {
			session.Status = StatusFailed
			session.Error = err.Error()
			s.appendMessage(&session, MessageSystem, "批准后数据范围或目标绑定已变化，本次批准已失效，未执行任何操作。", map[string]any{"error": session.Error, "approval": publicApproval(pending)})
			_ = s.put(ctx, &session, "agent.session.failed", map[string]any{"error": session.Error, "approval": pending.ID})
			return session, err
		}
	}
	params := decode(pending.Params)
	if pending.Method == "plugin.invoke" {
		params["confirm"] = true
	}
	settlement := dispatchSettlement{}
	if pending.Kind == ApprovalAppAction {
		settlement = dispatchSettlement{approvalID: pending.ID, scope: stringValue(pending.Internal[approvalInternalScope])}
	}
	return s.executeTool(ctx, session, pending.Method, params, settlement)
}

func (s *Service) recordCalls(ctx context.Context, session *Session, step int, toolCallID string) context.Context {
	return model.WithCallRecorder(ctx, func(record map[string]any) {
		record["turn"] = session.Turn
		record["step"] = step
		if toolCallID != "" {
			record["toolCallId"] = toolCallID
		}
		session.ModelCalls = append(session.ModelCalls, record)
		// A cancelled turn reloads the stored session when releasing the
		// activity. Other turns persist their usage with the next state.
		if ctx.Err() != nil {
			_ = s.put(context.WithoutCancel(ctx), session, "agent.session.updated", nil)
		}
	})
}

func (s *Service) executeTool(ctx context.Context, session Session, method string, params map[string]any, settlement ...dispatchSettlement) (Session, error) {
	return s.executeToolWithReadback(ctx, session, method, params, nil, nil, settlement...)
}

func (s *Service) executeToolWithReadback(ctx context.Context, session Session, method string, params map[string]any, stopReadback func(), check *localTextCheck, settlements ...dispatchSettlement) (Session, error) {
	live := session.liveDecision() || liveObservationRequired(ctx)
	finishReadback := func() {
		if stopReadback != nil {
			stopReadback()
			stopReadback = nil
		}
	}
	defer finishReadback()
	if s.Call == nil {
		return Session{}, errors.New("AGENT_DISPATCH_UNAVAILABLE")
	}
	started := store.Now()
	var result any
	var change map[string]any
	var err error
	discardedInput := ""
	localInput := method == "device.act" && stringValue(params["source"]) == "localInput"
	localInputText := stringValue(params["text"])
	// Only native inputs carry a pre-dispatch revalidation, and only of their
	// own target domain. Web reads are their own freshest evidence — a native
	// preview projection cannot judge a DOM decision, so web.observe enters
	// the inspector directly and its inputs are revalidated at dispatch
	// against the DOM binding generation.
	if method == "device.act" {
		result, change, err = s.checkActionScreen(ctx, session, params)
		if result != nil {
			switch source := stringValue(params["source"]); source {
			case "demonstration", "localInput":
				discardedInput = source
				check = nil
			}
			method = "device.observe"
			params = map[string]any{"deviceId": params["deviceId"], "tree": true, "beforeInput": true}
			if change != nil {
				params["change"] = change
				s.appendMessage(&session, MessageSystem, screenChangedMessage(change), map[string]any{"change": change})
			}
		}
	}
	changed, saveErr := s.acceptInputs(ctx, &session)
	if saveErr != nil {
		return Session{}, saveErr
	}
	if changed {
		if localInput {
			// The steering message is already part of the conversation. Record
			// the interrupted input fact without its value so a foreground
			// caller does not mistake the stored session for a completed one.
			interrupted := errors.New("AGENT_LOCAL_INPUT_INTERRUPTED")
			now := store.Now()
			call := ToolCall{
				Turn: session.Turn, ID: store.ID("call"), Method: "agent.localInput",
				Params: encode(sanitizeResult(localInputToolParams(params))),
				Status: "failed", Error: interrupted.Error(), StartedAt: now, EndedAt: now,
			}
			session.Calls = append(session.Calls, call)
			session.Error = interrupted.Error()
			s.appendMessage(&session, MessageTool, "本机敏感输入未执行，内容不记录。", map[string]any{"toolCallId": call.ID, "method": call.Method, "error": call.Error})
			_ = s.put(ctx, &session, "agent.session.message", map[string]any{"interruptedLocalInput": call.ID})
			// The accepted steering message left the session in planning.
			// Without a step here nobody resumes it, and the caller would watch
			// a permanent busy state. Process the instruction in this turn;
			// the caller still receives the interrupted error contract.
			_, _ = s.step(ctx, session.WorkspaceID, session.ID)
			return session, interrupted
		}
		finishReadback()
		return s.step(ctx, session.WorkspaceID, session.ID)
	}
	web := strings.HasPrefix(method, "web.")
	if web && err == nil {
		err = s.beginWeb(ctx, &session)
	}
	callMethod := method
	callParams := params
	if localInput && method == "device.act" {
		callMethod = "agent.localInput"
		callParams = localInputToolParams(params)
	}
	call := ToolCall{Turn: session.Turn, ID: store.ID("call"), Method: callMethod, Params: encode(sanitizeResult(callParams)), Status: "running", StartedAt: started}
	_, settlementGated := appActionPrimitive(method, params)
	if settlementGated && len(settlements) > 0 {
		meta := settlements[0]
		call.Approval = meta.approvalID
		call.Scope = meta.scope
	}
	session.Calls = append(session.Calls, call)
	session.Status = StatusToolCall
	s.appendMessage(&session, MessageTool, fmt.Sprintf("调用 `%s`。", call.Method), map[string]any{"toolCallId": call.ID, "method": call.Method})
	if err := s.put(ctx, &session, "agent.tool.started", map[string]any{"toolCallId": call.ID, "method": call.Method}); err != nil {
		return session, err
	}
	if err := ctx.Err(); err != nil {
		return Session{}, err
	}
	dispatchParams := params
	if method == "device.act" {
		dispatchParams = cloneMap(params)
		delete(dispatchParams, "targetText")
		if localInput {
			delete(dispatchParams, "source")
			delete(dispatchParams, "slot")
			delete(dispatchParams, "finalForField")
			delete(dispatchParams, "observationId")
			delete(dispatchParams, "nodeRef")
		}
	}
	var launchWatch context.CancelFunc
	if web && err == nil {
		result, err = s.webOperation(ctx, &session, method, params, call.ID)
	} else if err == nil && result == nil {
		callCtx := ctx
		if method == "app.launch" {
			callCtx, launchWatch = context.WithCancel(ctx)
			defer launchWatch()
		}
		if method == "lab.install" || method == "run.rerun" {
			callCtx = withToolSession(callCtx, &session)
		}
		result, err = s.callTool(s.recordCalls(callCtx, &session, session.Step, call.ID), session, method, dispatchParams)
		finishReadback()
		if err == nil {
			var verified map[string]any
			verified, err = s.verifySetting(ctx, session.WorkspaceID, method, params)
			if verified != nil {
				result = verified
			}
		}
		if err == nil && method == "lab.install" {
			err = s.verifyLabInstall(ctx, session.WorkspaceID, result, params)
		}
	}
	call.EndedAt = store.Now()
	if settlementGated {
		call.Outcome = actionOutcome(result)
		if err == nil && call.Outcome == OutcomeUnknown {
			err = errors.New("ACTION_OUTCOME_UNKNOWN")
		}
	}
	if err != nil {
		if method == "device.observe" && result != nil {
			// Apply the normal protection policy without promoting a different
			// app's screen to the session's next decision or draft.
			snapshot := session
			snapshot.projectNativeObservation(&ToolCall{Params: call.Params}, result)
			_, refs, saveErr := s.preserveObservation(ctx, session.WorkspaceID, method, result)
			call.Evidence = refs
			if saveErr != nil {
				err = fmt.Errorf("%w: AGENT_EVIDENCE_SAVE_FAILED", err)
			}
		}
		facts := errorOutcomeData(err)
		if settlementGated {
			if call.Outcome == "" {
				call.Outcome = actionOutcome(facts)
			}
			if call.Outcome == OutcomeUnknown {
				session.OutcomeBlocked = true
			}
		}
		if localInput {
			err = safeLocalInputError(err, localInputText)
		}
		call.Status = "failed"
		call.Error = err.Error()
		if method == "device.observe" && check != nil {
			call.Result = encode(map[string]any{"localTextCheck": "unavailable", "localInputCallId": check.InputID})
		}
		s.updateCall(&session, call)
		if !localInput && occupancyConflict(err) {
			approval := &Approval{ID: store.ID("approval"), Kind: ApprovalOccupancyConflict, Risk: "high", Reason: "设备正被其他执行或手动操作占用；需要你确认是否继续等待/改用当前设备。", CreatedAt: store.Now()}
			session.Pending = approval
			session.Status = StatusWaitingUser
			s.appendMessage(&session, MessageTool, "设备占用冲突，等待用户决策。", map[string]any{"toolCallId": call.ID, "method": call.Method, "error": err.Error(), "approval": approval})
			_ = s.put(ctx, &session, "agent.session.approval_required", map[string]any{"approval": approval, "toolCallId": call.ID, "error": err.Error()})
			return session, nil
		}
		if !localInput && errors.Is(err, providers.ErrRunnerRecoveredInputSkipped) {
			return s.observeAfterRunnerRecovery(ctx, session, method, params, call)
		}
		if call.Outcome == OutcomeUnknown && method == "device.act" && params["action"] == "type" &&
			!localInput && params["replace"] != true && params["sensitive"] != true && !sensitiveText(stringValue(params["text"])) &&
			facts["code"] == "TEXT_MUTATION_UNCONFIRMED" && facts["outcome"] == OutcomeUnknown &&
			facts["written"] == true && facts["partial"] == true && facts["status"] == "completed" {
			s.readbackAfterUnconfirmedTextMutation(ctx, &session, params)
		}
		session.Status = StatusFailed
		session.Error = err.Error()
		s.appendMessage(&session, MessageTool, "工具调用失败。", map[string]any{"toolCallId": call.ID, "method": call.Method, "error": err.Error()})
		_ = s.put(ctx, &session, "agent.session.failed", map[string]any{"error": session.Error, "toolCallId": call.ID})
		return session, err
	}
	call.Status = "done"
	var checkResult string
	if method == "web.observe" {
		if session.Web != nil {
			session.Screen = nil
			call.Observed = session.Web.observedText()
			setWebAddress(params, session.Web.Binding.URL)
			params["rootPath"] = session.Web.Binding.RootPath
			params["title"] = session.Web.Title
			call.Params = encode(sanitizeResult(params))
		}
	} else if method == "device.observe" {
		if check != nil {
			object, _ := result.(map[string]any)
			checkResult = verifyLocalText(check, session, object)
			if object != nil {
				if checkResult == "matched" && check.TargetFacts != nil {
					object["localInputTarget"] = map[string]any{
						"enabled":  check.TargetFacts.Enabled,
						"visible":  check.TargetFacts.Visible,
						"editable": check.TargetFacts.Editable,
					}
				}
				object["localTextCheck"] = checkResult
				object["localInputCallId"] = check.InputID
			}
		}
		session.projectNativeObservation(&call, result)
	} else if method == "device.act" || method == "app.launch" || method == "app.stop" || isWebInput(method) {
		session.Screen = nil
		session.Web = nil
	}
	preserved, preservedRefs, captureErr := s.preserveObservation(ctx, session.WorkspaceID, method, result)
	problem := "保存观察证据失败。"
	if captureErr != nil {
		err = errors.New("AGENT_EVIDENCE_SAVE_FAILED")
	} else if question := stringValue(params["visualQuestion"]); method == "device.observe" && question != "" {
		problem = "视觉观察失败。"
		err = s.describeObservation(s.recordCalls(ctx, &session, session.Step, call.ID), session, preserved, preservedRefs, question)
	}
	if captureErr == nil && (checkResult == "mismatched" || checkResult == "unavailable") {
		call.Result = encode(sanitizeResult(preserved))
		if checkResult == "mismatched" {
			problem = "本机读回的文本与预期不一致。"
			err = errors.New("AGENT_LOCAL_INPUT_TEXT_MISMATCH")
		} else {
			problem = "无法在当前画面核实输入内容。"
			err = errors.New("AGENT_LOCAL_INPUT_TEXT_UNVERIFIED")
		}
	}
	if err != nil {
		call.EndedAt = store.Now()
		call.Status = "failed"
		call.Error = err.Error()
		call.Evidence = preservedRefs
		s.updateCall(&session, call)
		session.Status = StatusFailed
		session.Error = call.Error
		s.appendMessage(&session, MessageTool, problem, map[string]any{"error": call.Error})
		if saveErr := s.put(ctx, &session, "agent.session.failed", map[string]any{"error": call.Error}); saveErr != nil {
			return session, saveErr
		}
		return session, err
	}
	if method == "device.observe" || method == "web.observe" {
		call.EndedAt = store.Now()
	}
	call.Result = encode(sanitizeResult(preserved))
	call.Evidence = mergeEvidenceRefs(preservedRefs, evidenceRefs(preserved))
	// The finished tool either leads into a live readback chain or hands the
	// turn back to the model. Persist the deciding wait as planning: a long
	// model call is not an idle observing session, and observers must be able
	// to tell the two apart. The readback window keeps the existing observing
	// status and is immediately superseded by the next tool start.
	webInput := isWebInput(method)
	nativeReadback := method == "device.act" || method == "app.launch" ||
		(method == "web.observe" && session.Web == nil)
	session.Status = StatusPlanning
	if webInput || nativeReadback {
		session.Status = StatusObserving
	}
	s.updateCall(&session, call)
	if discardedInput != "" {
		session.Status = StatusWaitingUser
		reason := "AGENT_SCREEN_CHANGED"
		message := "页面已变化，请在最新画面上重新选择示范目标。"
		if discardedInput == "localInput" {
			reason = "AGENT_LOCAL_INPUT_SCREEN_CHANGED"
			message = "页面已变化，已在最新画面上重新观察，请重新选择输入字段。"
		}
		session.Pending = &Approval{ID: store.ID("approval"), Kind: "answer", Reason: reason, CreatedAt: store.Now()}
		s.appendMessage(&session, MessageAssistant, message, map[string]any{"approval": session.Pending})
		return session, s.put(ctx, &session, "agent.session.waiting_user", map[string]any{"reason": reason})
	}
	s.appendMessage(&session, MessageTool, "工具调用完成。", map[string]any{"toolCallId": call.ID, "method": call.Method, "evidence": call.Evidence})
	if localInput && method == "device.act" {
		s.appendMessage(&session, MessageSystem, "本机敏感输入已完成，内容不记录。", map[string]any{"toolCallId": call.ID})
	}
	if err = s.put(ctx, &session, "agent.tool.finished", map[string]any{"toolCallId": call.ID, "method": call.Method, "evidence": call.Evidence}); err != nil {
		return session, err
	}
	// Read back the live state before asking the model to decide again.
	// Recording the action first keeps a failed observation from replaying it.
	readbackCtx := ctx
	if live {
		readbackCtx = requireLiveObservation(ctx)
	}
	if method == "web.click" && params["readback"] == "native" {
		return s.executeTool(readbackCtx, session, "device.observe", map[string]any{"deviceId": session.Target.DeviceID, "tree": true})
	}
	if webInput {
		return s.executeTool(readbackCtx, session, "web.observe", map[string]any{"deviceId": session.Target.DeviceID, "rootPath": params["rootPath"]})
	}
	if nativeReadback {
		readback := map[string]any{"deviceId": params["deviceId"], "tree": true}
		if check != nil {
			check.InputID = call.ID
		}
		return s.executeToolWithReadback(readbackCtx, session, "device.observe", readback, launchWatch, check)
	}
	return s.step(ctx, session.WorkspaceID, session.ID)
}

func (session *Session) projectNativeObservation(call *ToolCall, result any) {
	session.Web = nil
	object, _ := result.(map[string]any)
	session.Screen = session.observedScreen(*call, object)
	if session.Screen != nil && session.Screen.WebViewBoundary {
		// Frame proof is transient: a loading or mid-navigation frame can
		// miss the WebView node. The boundary fact is session memory; only
		// the frame evidence itself is per-frame.
		session.WebBoundarySeen = true
	}
	if session.Screen != nil {
		// Historical calls must distinguish withheld evidence from lost evidence.
		object["protected"] = session.Screen.Protected
		object["valuesRedacted"] = session.Screen.ValuesRedacted
		object["truncated"] = session.Screen.Truncated
		object["keyboardVisible"] = session.Screen.KeyboardVisible
	}
	if session.Screen == nil || session.Screen.Protected {
		delete(object, "screenshot")
		delete(object, "tree")
	}
	call.Observed = session.Screen.observedText()
	if visible := projectedLayerIDs(session.Screen); visible != nil {
		// Textless nodes can carry the only evidence of a transient layer.
		// Preserve their presence separately from assertable text.
		object["visibleLayers"] = visible
	}
}

// Capture one frame for review. Never re-enter the decision loop or change
// the original write's settlement if the device cannot supply a fresh frame.
func (s *Service) readbackAfterUnconfirmedTextMutation(ctx context.Context, session *Session, params map[string]any) {
	session.Screen, session.Web = nil, nil
	request := map[string]any{"deviceId": params["deviceId"], "tree": true, "readOnly": true}
	call := ToolCall{ID: store.ID("call"), Turn: session.Turn, Method: "device.observe",
		Params: encode(request), StartedAt: store.Now(), Status: "failed"}
	defer func() {
		call.EndedAt = store.Now()
		session.Calls = append(session.Calls, call)
	}()
	value, err := s.Call(ctx, session.WorkspaceID, call.Method, request)
	if err != nil {
		call.Error = err.Error()
		return
	}
	result, err := jsonValue(value)
	object, _ := result.(map[string]any)
	if err != nil || object["source"] != "live" || object["stale"] != false || object["tree"] == nil {
		call.Error = "AGENT_LIVE_OBSERVATION_REQUIRED"
		return
	}
	if app := stringValue(params["expectedApp"]); app == "" || stringValue(object["appId"]) != app {
		call.Error = "AGENT_APP_CHANGED"
		return
	}
	delete(object, "screenshot")
	session.projectNativeObservation(&call, object)
	if session.Screen == nil {
		call.Error = "AGENT_LIVE_OBSERVATION_REQUIRED"
		return
	}
	preserved, refs, err := s.preserveObservation(ctx, session.WorkspaceID, call.Method, object)
	if err != nil {
		call.Error = "AGENT_EVIDENCE_SAVE_FAILED"
		return
	}
	call.Status = "done"
	call.Result = encode(sanitizeResult(preserved))
	call.Evidence = mergeEvidenceRefs(refs, evidenceRefs(preserved))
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

// observeAfterRunnerRecovery continues a session whose input died with the
// old runner. The dispatcher has already rebuilt the execution session once
// and reported the input as provably not executed, so the honest continuation
// is a fresh observation: the model sees the current screen and decides
// whether to repeat its intent, and nothing replays the lost input. The
// rebuilt session identity never reaches this layer — the next dispatch
// resolves the device anew. If the observation itself fails, the session
// keeps that failure as its terminal error; there is no recovery loop.
func (s *Service) observeAfterRunnerRecovery(ctx context.Context, session Session, method string, params map[string]any, call ToolCall) (Session, error) {
	deviceID := stringValue(params["deviceId"])
	if deviceID == "" {
		deviceID = session.Target.DeviceID
	}
	if deviceID == "" && session.Screen != nil {
		deviceID = session.Screen.DeviceID
	}
	s.appendMessage(&session, MessageTool, "工具调用失败。", map[string]any{"toolCallId": call.ID, "method": call.Method, "error": call.Error})
	s.appendMessage(&session, MessageSystem, "设备执行环境已重建，本次操作未执行。正在重新观察当前画面。", nil)
	if deviceID == "" {
		session.Status = StatusFailed
		session.Error = "AGENT_LIVE_OBSERVATION_REQUIRED"
		_ = s.put(ctx, &session, "agent.session.failed", map[string]any{"error": session.Error})
		return session, errors.New(session.Error)
	}
	session.Status = StatusToolCall
	if err := s.put(ctx, &session, "agent.runner.recovered", map[string]any{"toolCallId": call.ID, "method": method, "error": call.Error}); err != nil {
		return session, err
	}
	return s.executeTool(ctx, session, "device.observe", map[string]any{"deviceId": deviceID, "tree": true})
}

func terminal(status string) bool {
	return status == StatusDone || status == StatusFailed || status == StatusCancelled
}

func firstLine(text string) string {
	text = strings.TrimSpace(text)
	if index := strings.IndexByte(text, '\n'); index >= 0 {
		text = text[:index]
	}
	text = redactSensitiveText(text)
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
