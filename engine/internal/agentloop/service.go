package agentloop

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/store"
)

const sessionKind = "agent_session"

type Caller func(ctx context.Context, workspace, method string, params map[string]any) (any, error)
type Model func(ctx context.Context, workspace, owner, system, prompt string, schema map[string]any) ([]byte, error)

type toolSessionKey struct{}

type toolSession struct {
	id            string
	fixedDeviceID string
	fixedAppID    string
}

func withToolSession(ctx context.Context, session *Session) context.Context {
	return context.WithValue(ctx, toolSessionKey{}, toolSession{
		id: session.ID, fixedDeviceID: session.Target.DeviceID, fixedAppID: session.Target.AppID,
	})
}

// ToolSessionID returns the agent session currently dispatching a tool call.
// Workspace mutation checks use it to exclude the caller itself while still
// refusing concurrent sessions, captures and runs.
func ToolSessionID(ctx context.Context) string {
	session, _ := ctx.Value(toolSessionKey{}).(toolSession)
	return session.id
}

// ToolSessionDeviceID returns the fixed session target, independent of tool parameters.
func ToolSessionDeviceID(ctx context.Context) string {
	session, _ := ctx.Value(toolSessionKey{}).(toolSession)
	return session.fixedDeviceID
}

func ToolSessionAppID(ctx context.Context) string {
	session, _ := ctx.Value(toolSessionKey{}).(toolSession)
	return session.fixedAppID
}

// EvidenceSink is the persistence boundary for observations a session records
// references to. PutDurable stores the de-valued bytes owned by the session
// workspace until the workspace is removed. ReadOwned reads a transient or
// durable item inside the same workspace, and Delete releases the transient
// original once a read or input recheck has consumed it. Only compliant
// content may enter this sink: protected screens never reach it, editable
// input values are cleared before preservation, and raw DOM captures are
// projected before they are stored rather than copied.
type EvidenceSink interface {
	PutDurable(ctx context.Context, workspace, kind string, body []byte) (contracts.EvidenceItem, error)
	ReadOwned(ctx context.Context, id, workspace string) ([]byte, contracts.EvidenceItem, error)
	Delete(id string)
}

type PluginReview struct {
	Version        string
	Summary        string
	RequiresDecide bool
	UsesDevice     bool
}

type Service struct {
	ReviewPlugin        func(ctx context.Context, workspace, pluginID, actionID string) (PluginReview, error)
	WebCall             func(ctx context.Context, workspace, owner, deviceID, app, method string, params map[string]any) (any, error)
	WebPort             func(ctx context.Context, workspace, deviceID, app string) (int, error)
	ReleaseWeb          func(ctx context.Context, workspace, owner, deviceID string) error
	ResolveDataScope    DataScopeResolver
	OnStarted           func(Session)
	Activities          *Activities
	ReleaseCapture      func(context.Context, string, string) error
	ValidateApplication func(ctx context.Context, workspace string, target Target) error
	DescribeScreen      func(ctx context.Context, workspace, owner, evidenceID, question string) (string, error)
	Store               *store.Store
	Evidence            EvidenceSink
	Call                Caller
	Generate            Model
	Decide              Model
}

func encode(value any) json.RawMessage {
	if value == nil {
		return nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	return raw
}

func decode(raw json.RawMessage) map[string]any {
	if len(raw) == 0 {
		return map[string]any{}
	}
	var value map[string]any
	if json.Unmarshal(raw, &value) != nil {
		return map[string]any{}
	}
	return value
}

func cloneMap(value map[string]any) map[string]any {
	out := map[string]any{}
	for key, item := range value {
		out[key] = item
	}
	return out
}

func (s *Service) SessionOwner(ctx context.Context, id string) (string, error) {
	return s.Store.Owner(ctx, sessionKind, id)
}

func (s *Service) beginTurn(ctx context.Context, workspace, id string) (context.Context, func(), error) {
	ctx, finish, err := s.Activities.Begin(ctx, workspace, id)
	if err != nil {
		return nil, nil, err
	}
	return ctx, func() {
		s.finalizeCancelled(ctx, workspace, id)
		finish()
	}, nil
}

// A canceled turn must leave a terminal record and release its resources even
// after the request context that started it has gone away.
func (s *Service) finalizeCancelled(ctx context.Context, workspace, id string) {
	if ctx.Err() == nil {
		return
	}
	if s.Activities == nil || !s.Activities.started(workspace, id) {
		return
	}
	cleanup := context.WithoutCancel(ctx)
	session, _, err := s.get(cleanup, workspace, id)
	if err != nil || terminal(session.Status) || session.Status == StatusWaitingUser {
		return
	}
	_ = s.cancelSession(cleanup, &session)
}

func (s *Service) cancelSession(ctx context.Context, session *Session) error {
	session.Status = StatusCancelled
	session.Pending = nil
	session.interruptCalls("AGENT_CANCELLED")
	session.Error = "AGENT_CANCELLED"
	s.appendMessage(session, MessageSystem, "会话已取消。", nil)
	return s.put(ctx, session, "agent.session.cancelled", nil)
}

func (s *Service) get(ctx context.Context, workspace, id string) (Session, int64, error) {
	var session Session
	revision, err := s.Store.GetInWorkspace(ctx, sessionKind, id, workspace, &session)
	if err != nil {
		return Session{}, 0, err
	}
	session.Revision = revision
	return session, revision, nil
}

func (s *Service) put(ctx context.Context, session *Session, event string, data map[string]any) error {
	retainWeb := session.Status == StatusWaitingUser && webApprovalRetained(session.Pending)
	if session.WebOwner != "" && !retainWeb && (terminal(session.Status) || session.Status == StatusWaitingUser) && s.ReleaseWeb != nil {
		if err := s.ReleaseWeb(context.WithoutCancel(ctx), session.WorkspaceID, session.WebOwner, session.Target.DeviceID); err != nil {
			session.Status = StatusFailed
			session.Error = "AGENT_WEB_RELEASE_FAILED"
			session.Pending = nil
			s.appendMessage(session, MessageSystem, "网页调试连接释放失败。", map[string]any{"error": err.Error()})
			event = "agent.session.failed"
		}
		session.WebOwner = ""
		session.WebPort = 0
		session.Web = nil
	}
	if terminal(session.Status) && event != "agent.session.updated" && s.ReleaseCapture != nil {
		for _, call := range session.Calls {
			if call.Method == "capture.start" {
				if err := s.ReleaseCapture(context.WithoutCancel(ctx), session.WorkspaceID, session.ID); err != nil {
					session.Status = StatusFailed
					session.Error = "AGENT_CAPTURE_RELEASE_FAILED: " + err.Error()
					s.appendMessage(session, MessageSystem, "抓包未能正常释放，请检查设备代理。", map[string]any{"error": session.Error})
					event = "agent.session.failed"
				}
				break
			}
		}
	}
	// Only a parked observation waits for another instruction. A message,
	// step, local input or cancellation leaves it on the next status write.
	if session.Status != StatusObserving {
		session.WaitingForInput = false
	}
	clampSession(session)
	copyValue := *session
	revision := session.Revision
	copyValue.Revision = 0
	doc := store.Doc{Kind: sessionKind, ID: session.ID, Workspace: session.WorkspaceID, Value: copyValue}
	if revision != 0 {
		doc.Expected = &revision
	} else {
		doc.CreateOnly = true
	}
	if data == nil {
		data = map[string]any{}
	}
	data["sessionId"] = session.ID
	data["status"] = session.Status
	if err := s.Store.Batch(ctx, []store.Doc{doc}, event, session.ID, data); err != nil {
		return err
	}
	session.Revision = revision + 1
	if s.Activities != nil {
		s.Activities.markStarted(session.WorkspaceID, session.ID)
	}
	s.confirmStarted(*session)
	return nil
}

// webApprovalRetained reports whether the pending approval is a Web in-app
// action. Its approved dispatch re-verifies the exact document and node, so
// the debugger binding stays alive until the approval resolves. Every other
// wait keeps the existing release-on-pause behaviour.
func webApprovalRetained(pending *Approval) bool {
	return pending != nil && pending.Kind == ApprovalAppAction &&
		(pending.Method == "web.click" || pending.Method == "web.fill")
}

// releaseWebBinding drops the live debugger binding of a session outside the
// persistence path. A failed release fails the session because a half-owned
// binding would let later input target a document nobody re-verified.
func (s *Service) releaseWebBinding(ctx context.Context, session *Session) error {
	if session.WebOwner == "" || s.ReleaseWeb == nil {
		session.WebOwner = ""
		session.WebPort = 0
		session.Web = nil
		return nil
	}
	owner := session.WebOwner
	session.WebOwner = ""
	session.WebPort = 0
	session.Web = nil
	if err := s.ReleaseWeb(context.WithoutCancel(ctx), session.WorkspaceID, owner, session.Target.DeviceID); err != nil {
		session.Status = StatusFailed
		session.Error = "AGENT_WEB_RELEASE_FAILED"
		session.Pending = nil
		s.appendMessage(session, MessageSystem, "网页调试连接释放失败。", map[string]any{"error": err.Error()})
		return err
	}
	return nil
}

func (s *Service) confirmStarted(session Session) {
	if s.OnStarted != nil {
		notify := s.OnStarted
		s.OnStarted = nil
		notify(session)
	}
}

func (s *Service) appendMessage(session *Session, role, text string, data map[string]any) Message {
	if len(text) > 16<<10 {
		text = text[:16<<10] + "[truncated]"
	}
	if data != nil {
		if sanitized, ok := sanitizeResult(data).(map[string]any); ok {
			data = sanitized
		}
	}
	message := Message{Turn: session.Turn, ID: store.ID("msg"), Role: role, Text: text, Data: data, CreatedAt: store.Now()}
	session.Messages = append(session.Messages, message)
	session.UpdatedAt = store.Now()
	return message
}

func validateCreateTarget(target Target) error {
	if strings.TrimSpace(target.WorkspaceID) == "" {
		return errors.New("AGENT_TARGET_WORKSPACE_REQUIRED")
	}
	return nil
}

func (s *Service) validateApplication(ctx context.Context, workspace string, target Target) error {
	if s.ValidateApplication == nil {
		return nil
	}
	return s.ValidateApplication(ctx, workspace, target)
}

func defaultBudget(value int) int {
	if value <= 0 {
		return 24
	}
	if value > 80 {
		return 80
	}
	return value
}
