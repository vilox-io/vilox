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
type Model func(ctx context.Context, workspace, owner, system, prompt string) ([]byte, error)

type EvidenceSink interface {
	Put(ctx context.Context, workspace, kind string, body []byte) (contracts.EvidenceItem, error)
}

type Service struct {
	OnStarted      func(Session)
	Activities     *Activities
	ReleaseCapture func(context.Context, string, string) error
	DescribeScreen func(ctx context.Context, workspace, owner, evidenceID, question string) (string, error)
	Store          *store.Store
	Evidence       EvidenceSink
	Call           Caller
	Generate       Model
	Decide         Model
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
	if s.OnStarted != nil {
		notify := s.OnStarted
		s.OnStarted = nil
		notify(*session)
	}
	return nil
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

func defaultBudget(value int) int {
	if value <= 0 {
		return 24
	}
	if value > 80 {
		return 80
	}
	return value
}
