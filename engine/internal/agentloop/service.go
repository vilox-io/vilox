package agentloop

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/store"
)

const sessionKind = "agent_session"
const sessionCleanupTimeout = 10 * time.Second

var ErrAgentDisabled = errors.New("AGENT_DISABLED")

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
	Workspace           func(context.Context, string) (contracts.Workspace, error)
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
	workspace, err := s.Store.Owner(ctx, sessionKind, id)
	if err != nil {
		return "", err
	}
	// An implicit RPC owner must still name a registered workspace.
	_, err = s.Store.Owner(ctx, "workspace", workspace)
	return workspace, err
}

func (s *Service) RequireAgentEnabled(ctx context.Context, workspace string) error {
	if err := context.Cause(ctx); err != nil {
		return err
	}
	var project contracts.Workspace
	var err error
	if s.Workspace != nil {
		project, err = s.Workspace(ctx, workspace)
	} else if s.Store != nil {
		// Standalone services can run without a workspace registry.
		_, err = s.Store.Get(ctx, "workspace", workspace, &project)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
	}
	if err != nil {
		return err
	}
	if project.AgentDisabled {
		return ErrAgentDisabled
	}
	return context.Cause(ctx)
}

func (s *Service) beginTurn(ctx context.Context, workspace, id string) (context.Context, func(), error) {
	ctx, finish, err := s.Activities.Begin(ctx, workspace, id)
	if err != nil {
		return nil, nil, err
	}
	// Register before reading the switch so a concurrent disable either
	// cancels this writer or is visible when we read the workspace.
	if err := s.RequireAgentEnabled(ctx, workspace); err != nil {
		defer finish()
		if errors.Is(err, ErrAgentDisabled) {
			if cancelErr := s.cancelDisabled(ctx, workspace, id); cancelErr != nil {
				return nil, nil, cancelErr
			}
		}
		return nil, nil, err
	}
	return ctx, func() {
		s.finalizeCancelled(ctx, workspace, id)
		finish()
	}, nil
}

func (s *Service) cancelDisabled(ctx context.Context, workspace, id string) error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), sessionCleanupTimeout)
	defer cancel()
	_, err := s.cancelStored(cleanup, workspace, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil // Creation was cancelled before its first save.
	}
	return err
}

// StopWorkspace reserves the old sessions under the workspace mutation lock.
// Run the returned cleanup after unlocking so a tool can finish a mutation.
func (s *Service) StopWorkspace(ctx context.Context, workspace string) func() error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), sessionCleanupTimeout)
	rows, err := s.Store.List(cleanup, sessionKind, workspace)
	var saved []string
	for _, raw := range rows {
		var entry struct{ ID, Status string }
		if decodeErr := json.Unmarshal(raw, &entry); decodeErr != nil {
			err = errors.Join(err, decodeErr)
		} else if !terminal(entry.Status) {
			saved = append(saved, entry.ID)
		}
	}
	parked, pending := s.Activities.stopWorkspace(cleanup, workspace, saved, func(id string) error {
		// A live writer may finish after the switch request has timed out.
		return s.cancelDisabled(ctx, workspace, id)
	})
	return func() error {
		defer cancel()
		for _, release := range parked {
			release()
		}
		for _, writer := range pending {
			select {
			case <-writer.done:
				if writer.closeErr != nil {
					err = errors.Join(err, writer.closeErr)
				}
			case <-cleanup.Done():
				return errors.Join(err, cleanup.Err())
			}
		}
		return err
	}
}

// A canceled turn must leave a terminal record and release its resources even
// after the request context that started it has gone away.
func (s *Service) finalizeCancelled(ctx context.Context, workspace, id string) {
	if ctx.Err() == nil || errors.Is(context.Cause(ctx), ErrAgentDisabled) || !s.Activities.started(workspace, id) {
		return
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), sessionCleanupTimeout)
	defer cancel()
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
	if session.WebOwner != "" && !retainWeb && (terminal(session.Status) || session.Status == StatusWaitingUser) {
		if err := s.releaseWebBinding(ctx, session); err != nil {
			event = "agent.session.failed"
		}
		// Persist the release even when cancellation arrived during cleanup.
		// Otherwise the next writer would close the same stored owner twice.
		ctx = context.WithoutCancel(ctx)
	}
	if terminal(session.Status) && event != "agent.session.updated" && s.ReleaseCapture != nil {
		for _, call := range session.Calls {
			if call.Method == "capture.start" {
				ctx = context.WithoutCancel(ctx)
				cleanup, cancel := context.WithTimeout(ctx, sessionCleanupTimeout)
				defer cancel()
				if err := s.ReleaseCapture(cleanup, session.WorkspaceID, session.ID); err != nil {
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
	if event != "agent.session.cancelled" {
		s.confirmStarted(*session)
	}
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

// A failed release fails the session because a half-owned
// binding would let later input target a document nobody re-verified.
func (s *Service) releaseWebBinding(ctx context.Context, session *Session) error {
	owner := session.WebOwner
	session.WebOwner = ""
	session.WebPort = 0
	session.Web = nil
	if owner == "" || s.ReleaseWeb == nil {
		return nil
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), sessionCleanupTimeout)
	defer cancel()
	if err := s.ReleaseWeb(cleanup, session.WorkspaceID, owner, session.Target.DeviceID); err != nil {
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
