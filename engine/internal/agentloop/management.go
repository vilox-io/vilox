package agentloop

import (
	"context"
	"errors"
	"strings"

	"github.com/vilox-io/vilox/engine/internal/store"
)

func (s *Service) Update(ctx context.Context, workspace string, params map[string]any) (Session, error) {
	id := stringValue(params["sessionId"])
	ctx, finish, err := s.Activities.Begin(ctx, workspace, id)
	if err != nil {
		return Session{}, err
	}
	defer finish()
	session, _, err := s.get(ctx, workspace, id)
	if err != nil {
		return Session{}, err
	}
	title, rename := params["title"].(string)
	archived, archive := params["archived"].(bool)
	if !rename && !archive {
		return Session{}, errors.New("AGENT_UPDATE_REQUIRED")
	}
	if rename {
		title = strings.TrimSpace(title)
		if title == "" {
			return Session{}, errors.New("AGENT_TITLE_REQUIRED")
		}
		session.Title = redactSensitiveText(title)
	}
	if archive {
		if archived && !terminal(session.Status) {
			return Session{}, errors.New("AGENT_SESSION_ACTIVE")
		}
		session.Archived = archived
	}
	return projectSession(session), s.put(ctx, &session, "agent.session.updated", nil)
}

func (s *Service) ListView(ctx context.Context, workspace string, params map[string]any) ([]Session, error) {
	all, err := s.List(ctx, workspace)
	if err != nil {
		return nil, err
	}
	summary, _ := params["summary"].(bool)
	archived, _ := params["archived"].(bool)
	items := make([]Session, 0, len(all))
	for _, item := range all {
		if archived != item.Archived {
			continue
		}
		if summary {
			item.Calls = nil
			item.Messages = nil
			item.ModelCalls = nil
			item.Screen = nil
			item.Web = nil
			item.Result = nil
			if item.Pending != nil {
				item.Pending = &Approval{ID: item.Pending.ID, Kind: item.Pending.Kind}
			}
		}
		items = append(items, item)
	}
	return items, nil
}

func (session *Session) interruptCalls(reason string) {
	for i := range session.Calls {
		call := &session.Calls[i]
		if call.Status == "running" {
			call.Status = "failed"
			call.Error = reason
			call.EndedAt = store.Now()
		}
	}
}

// On a cold start no previous activity, device lease or approval is live.
// Keep the conversation and report the interruption without replaying work.
func InterruptAbandoned(ctx context.Context, db *store.Store) error {
	service := Service{Store: db}
	sessions, err := service.List(ctx, "")
	if err != nil {
		return err
	}
	for _, entry := range sessions {
		if terminal(entry.Status) {
			continue
		}
		session, _, err := service.get(ctx, entry.WorkspaceID, entry.ID)
		if err != nil {
			return err
		}
		// A mutating in-app action still marked running at cold start has no
		// settlement fact: the input may or may not have reached the device.
		// Block the session from ever continuing instead of guessing either
		// way. Read-only interruption keeps the ordinary interrupted state.
		for _, call := range session.Calls {
			if call.Status == "running" && mutatingInterruptedCall(call) {
				session.OutcomeBlocked = true
				break
			}
		}
		session.Status = StatusFailed
		session.Error = "AGENT_ENGINE_INTERRUPTED"
		session.Pending = nil
		session.Screen = nil
		// A cold engine restart cannot still own the live debugger binding that
		// the previous process recorded. Clearing it here is the ownership fact:
		// the next message starts from native state instead of trusting a stale DOM.
		session.Web = nil
		session.WebOwner = ""
		session.WebPort = 0
		session.interruptCalls(session.Error)
		service.appendMessage(&session, MessageSystem, "引擎重启中断了本轮任务。继续前请核对最后一次操作的结果。", nil)
		if err := service.put(ctx, &session, "agent.session.failed", nil); err != nil {
			return err
		}
	}
	return nil
}
