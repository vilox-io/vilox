package agentloop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/vilox-io/vilox/engine/internal/store"
)

const (
	feedbackKind         = "agent_feedback"
	feedbackStatusDraft  = "draft"
	feedbackStatusClosed = "closed"
)

type Feedback struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Scenario   string `json:"scenario"`
	Expected   string `json:"expected"`
	Acceptance string `json:"acceptance"`
	SessionID  string `json:"sessionId"`
	Status     string `json:"status"`
	CreatedAt  string `json:"createdAt"`
	UpdatedAt  string `json:"updatedAt"`
	Revision   int64  `json:"revision"`
}

func (s *Service) Feedback(ctx context.Context, workspace, method string, params map[string]any) (any, error) {
	if workspace == "" {
		return nil, errors.New("WORKSPACE_REQUIRED")
	}
	switch method {
	case "agent.feedback.list":
		return s.listFeedback(ctx, workspace, params)
	case "agent.feedback.get":
		id, err := requiredFeedbackID(params)
		if err != nil {
			return nil, err
		}
		return s.getFeedback(ctx, workspace, id)
	case "agent.feedback.save":
		return s.saveFeedback(ctx, workspace, params)
	default:
		return nil, errors.New("UNKNOWN_METHOD")
	}
}

func (s *Service) listFeedback(ctx context.Context, workspace string, params map[string]any) ([]Feedback, error) {
	query, err := feedbackString(params, "query")
	if err != nil {
		return nil, err
	}
	rows, err := s.Store.List(ctx, feedbackKind, workspace)
	if err != nil {
		return nil, err
	}
	needle := strings.ToLower(strings.TrimSpace(query))
	items := make([]Feedback, 0, len(rows))
	for _, raw := range rows {
		var item Feedback
		if err := json.Unmarshal(raw, &item); err != nil {
			return nil, err
		}
		if needle != "" && !feedbackMatches(item, needle) {
			continue
		}
		items = append(items, item)
	}
	return items, nil
}

func (s *Service) getFeedback(ctx context.Context, workspace, id string) (Feedback, error) {
	var item Feedback
	revision, err := s.Store.GetInWorkspace(ctx, feedbackKind, id, workspace, &item)
	if err != nil {
		return Feedback{}, err
	}
	item.Revision = revision
	return item, nil
}

func (s *Service) saveFeedback(ctx context.Context, workspace string, params map[string]any) (Feedback, error) {
	id, err := feedbackID(params)
	if err != nil {
		return Feedback{}, err
	}
	if id != "" {
		return s.updateFeedback(ctx, workspace, id, params)
	}
	return s.createFeedback(ctx, workspace, params)
}

func (s *Service) createFeedback(ctx context.Context, workspace string, params map[string]any) (Feedback, error) {
	title, err := feedbackTitle(params, "")
	if err != nil {
		return Feedback{}, err
	}
	now := store.Now()
	item := Feedback{
		ID:        store.ID("feedback"),
		Title:     title,
		Status:    feedbackStatusDraft,
		CreatedAt: now,
		UpdatedAt: now,
		Revision:  1,
	}
	if err := applyFeedbackFields(params, &item); err != nil {
		return Feedback{}, err
	}
	if err := s.ensureUniqueFeedbackTitle(ctx, workspace, item.Title, item.ID); err != nil {
		return Feedback{}, err
	}
	doc := store.Doc{Kind: feedbackKind, ID: item.ID, Workspace: workspace, Value: item, CreateOnly: true}
	if err := s.Store.Batch(ctx, []store.Doc{doc}, "agent.feedback.saved", item.ID, nil); err != nil {
		return Feedback{}, err
	}
	return item, nil
}

func (s *Service) updateFeedback(ctx context.Context, workspace, id string, params map[string]any) (Feedback, error) {
	revision, err := feedbackRevision(params["revision"])
	if err != nil {
		return Feedback{}, err
	}
	item, err := s.getFeedback(ctx, workspace, id)
	if err != nil {
		return Feedback{}, err
	}
	title, err := feedbackTitle(params, item.Title)
	if err != nil {
		return Feedback{}, err
	}
	item.Title = title
	if err := applyFeedbackFields(params, &item); err != nil {
		return Feedback{}, err
	}
	if err := s.ensureUniqueFeedbackTitle(ctx, workspace, item.Title, item.ID); err != nil {
		return Feedback{}, err
	}
	item.UpdatedAt = store.Now()
	item.Revision = revision + 1
	doc := store.Doc{Kind: feedbackKind, ID: id, Workspace: workspace, Value: item, Expected: &revision}
	if err := s.Store.Batch(ctx, []store.Doc{doc}, "agent.feedback.saved", id, nil); err != nil {
		return Feedback{}, err
	}
	return item, nil
}

func (s *Service) ensureUniqueFeedbackTitle(ctx context.Context, workspace, title, excludeID string) error {
	rows, err := s.Store.List(ctx, feedbackKind, workspace)
	if err != nil {
		return err
	}
	for _, raw := range rows {
		var item Feedback
		if err := json.Unmarshal(raw, &item); err != nil {
			return err
		}
		if item.ID != excludeID && item.Title == title {
			return fmt.Errorf("AGENT_FEEDBACK_TITLE_DUPLICATE: 已存在同名需求 %s", item.ID)
		}
	}
	return nil
}

func feedbackMatches(item Feedback, needle string) bool {
	for _, value := range []string{
		item.ID,
		item.Title,
		item.Scenario,
		item.Expected,
		item.Acceptance,
		item.SessionID,
		item.Status,
		item.CreatedAt,
		item.UpdatedAt,
	} {
		if strings.Contains(strings.ToLower(value), needle) {
			return true
		}
	}
	return false
}

func feedbackID(params map[string]any) (string, error) {
	raw, exists := params["id"]
	if !exists || raw == nil {
		return "", nil
	}
	value, ok := raw.(string)
	if !ok {
		return "", errors.New("AGENT_FEEDBACK_PARAMS_INVALID: id")
	}
	return strings.TrimSpace(value), nil
}

func requiredFeedbackID(params map[string]any) (string, error) {
	id, err := feedbackID(params)
	if err != nil {
		return "", err
	}
	if id == "" {
		return "", errors.New("AGENT_FEEDBACK_ID_REQUIRED")
	}
	return id, nil
}

func feedbackTitle(params map[string]any, fallback string) (string, error) {
	value, exists := params["title"]
	if !exists || value == nil {
		if fallback != "" {
			return fallback, nil
		}
		return "", errors.New("AGENT_FEEDBACK_TITLE_REQUIRED")
	}
	title, ok := value.(string)
	if !ok {
		return "", errors.New("AGENT_FEEDBACK_PARAMS_INVALID: title")
	}
	title = strings.TrimSpace(title)
	if title == "" {
		return "", errors.New("AGENT_FEEDBACK_TITLE_REQUIRED")
	}
	return title, nil
}

func feedbackString(params map[string]any, key string) (string, error) {
	raw, exists := params[key]
	if !exists || raw == nil {
		return "", nil
	}
	value, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("AGENT_FEEDBACK_PARAMS_INVALID: %s", key)
	}
	return value, nil
}

func applyFeedbackString(params map[string]any, key string, target *string) error {
	if _, exists := params[key]; !exists {
		return nil
	}
	value, err := feedbackString(params, key)
	if err != nil {
		return err
	}
	*target = value
	return nil
}

func applyFeedbackFields(params map[string]any, item *Feedback) error {
	if err := applyFeedbackString(params, "scenario", &item.Scenario); err != nil {
		return err
	}
	if err := applyFeedbackString(params, "expected", &item.Expected); err != nil {
		return err
	}
	if err := applyFeedbackString(params, "acceptance", &item.Acceptance); err != nil {
		return err
	}
	if err := applyFeedbackString(params, "sessionId", &item.SessionID); err != nil {
		return err
	}
	raw, exists := params["status"]
	if !exists || raw == nil {
		return nil
	}
	status, ok := raw.(string)
	if !ok {
		return errors.New("AGENT_FEEDBACK_STATUS_INVALID")
	}
	status = strings.TrimSpace(status)
	if status != feedbackStatusDraft && status != feedbackStatusClosed {
		return errors.New("AGENT_FEEDBACK_STATUS_INVALID")
	}
	item.Status = status
	return nil
}

func feedbackRevision(value any) (int64, error) {
	switch typed := value.(type) {
	case int:
		if typed > 0 {
			return int64(typed), nil
		}
	case int64:
		if typed > 0 {
			return typed, nil
		}
	case float64:
		if typed >= 1 && typed <= 1<<53 && typed == math.Trunc(typed) {
			return int64(typed), nil
		}
	case json.Number:
		revision, err := typed.Int64()
		if err == nil && revision > 0 {
			return revision, nil
		}
	}
	return 0, errors.New("AGENT_FEEDBACK_REVISION_REQUIRED")
}
