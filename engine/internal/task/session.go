package task

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/vilox-io/vilox/engine/internal/redact"
	"github.com/vilox-io/vilox/engine/internal/store"
)

const (
	maxSessionObservations        = 8
	maxSessionNodesPerObservation = 24
	maxSessionNodesTotal          = 72
	maxSessionActions             = 20
	maxSessionEvidenceRefs        = 4
	maxSessionUserMessages        = 4
	maxSessionTitleBytes          = 200
	maxSessionUserMessageBytes    = 1000
	maxSessionNodeTextBytes       = 240
	maxSessionNodeIDBytes         = 160
	maxSessionNodeClassBytes      = 160
	maxSessionEvidenceRefBytes    = 128
	maxSessionObservationIDBytes  = 128
	maxSessionActionBytes         = 32
)

type sessionRecord struct {
	ID          string           `json:"id"`
	WorkspaceID string           `json:"workspaceId"`
	Title       string           `json:"title"`
	Messages    []sessionMessage `json:"messages"`
	Calls       []sessionCall    `json:"calls"`
}

type sessionMessage struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

type sessionCall struct {
	ID       string                `json:"id"`
	Method   string                `json:"method"`
	Status   string                `json:"status"`
	Params   json.RawMessage       `json:"params"`
	Observed []sessionObservedNode `json:"observed"`
	Evidence []sessionEvidenceRef  `json:"evidence"`
}

type sessionObservedNode struct {
	Ref          int    `json:"ref"`
	ID           string `json:"id"`
	Text         string `json:"text"`
	Editable     bool   `json:"editable"`
	Checked      *bool  `json:"checked"`
	CaptionClass string `json:"captionClass"`
}

type sessionEvidenceRef struct {
	Kind string `json:"kind"`
	Ref  string `json:"ref"`
}

// sessionEvidence is the bounded, redacted projection of one exploration
// session that can be shown to the planning model and referenced by checks.
type sessionEvidence struct {
	SessionID    string               `json:"sessionId"`
	Title        string               `json:"title,omitempty"`
	Goal         string               `json:"goal,omitempty"`
	UserMessages []string             `json:"userMessages,omitempty"`
	Actions      []sessionAction      `json:"actions,omitempty"`
	Observations []sessionObservation `json:"observations"`
	Truncated    bool                 `json:"truncated,omitempty"`

	index map[string]int
}

type sessionAction struct {
	Method        string `json:"method"`
	Action        string `json:"action,omitempty"`
	ObservationID string `json:"observationId,omitempty"`
	NodeRef       int    `json:"nodeRef,omitempty"`
}

type sessionObservation struct {
	Order         int           `json:"order"`
	ObservationID string        `json:"observationId"`
	Method        string        `json:"method"`
	EvidenceRefs  []string      `json:"evidenceRefs,omitempty"`
	HasScreenshot bool          `json:"hasScreenshot,omitempty"`
	Nodes         []sessionNode `json:"nodes"`
	Truncated     bool          `json:"truncated,omitempty"`
}

type sessionNode struct {
	Ref          int    `json:"ref"`
	ID           string `json:"id"`
	Text         string `json:"text,omitempty"`
	Editable     bool   `json:"editable,omitempty"`
	Checked      *bool  `json:"checked,omitempty"`
	CaptionClass string `json:"captionClass,omitempty"`
}

func (s *Service) readSessionEvidence(ctx context.Context, workspace, sessionID string) (*sessionEvidence, error) {
	raw, err := s.Call(ctx, workspace, "agent.get", map[string]any{"sessionId": sessionID})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("TASK_SESSION_NOT_FOUND: %s: %w", sessionID, err)
		}
		return nil, fmt.Errorf("TASK_SESSION_UNAVAILABLE: %s: %w", sessionID, err)
	}
	var session sessionRecord
	if err := convert(raw, &session); err != nil {
		return nil, errors.New("TASK_SESSION_INVALID")
	}
	if session.ID == "" || session.ID != sessionID {
		return nil, errors.New("TASK_SESSION_INVALID")
	}
	return buildSessionEvidence(session), nil
}

func (s *sessionEvidence) observation(id string) (*sessionObservation, bool) {
	if s == nil {
		return nil, false
	}
	index, ok := s.index[id]
	if !ok {
		return nil, false
	}
	return &s.Observations[index], true
}

func (s *sessionEvidence) userTexts() []string {
	if s == nil {
		return nil
	}
	result := []string{}
	seen := map[string]bool{}
	add := func(text string) {
		text = strings.TrimSpace(text)
		if text == "" || seen[text] {
			return
		}
		seen[text] = true
		result = append(result, text)
	}
	add(s.Goal)
	for _, message := range s.UserMessages {
		add(message)
	}
	return result
}

func (o *sessionObservation) node(ref int) (*sessionNode, bool) {
	if o == nil {
		return nil, false
	}
	for index := range o.Nodes {
		if o.Nodes[index].Ref == ref {
			return &o.Nodes[index], true
		}
	}
	return nil, false
}

func buildSessionEvidence(session sessionRecord) *sessionEvidence {
	evidence := &sessionEvidence{
		SessionID:    session.ID,
		Title:        sanitizeSessionTitle(session.Title),
		Observations: []sessionObservation{},
		index:        map[string]int{},
	}

	userMessages := []string{}
	for _, message := range session.Messages {
		if message.Role != "user" {
			continue
		}
		text := sanitizeUserMessage(message.Text)
		if text != "" {
			userMessages = append(userMessages, text)
		}
	}
	if len(userMessages) > maxSessionUserMessages {
		evidence.Truncated = true
		first := userMessages[0]
		tail := userMessages[len(userMessages)-(maxSessionUserMessages-1):]
		userMessages = append([]string{first}, tail...)
	}
	if len(userMessages) > 0 {
		evidence.Goal = userMessages[0]
		if len(userMessages) > 1 {
			evidence.UserMessages = userMessages[1:]
		}
	}

	observations := []sessionObservation{}
	actions := []sessionAction{}
	order := 0
	for _, call := range session.Calls {
		if call.Status != "done" {
			continue
		}
		switch call.Method {
		case "device.observe", "web.observe":
			order++
			if call.ID == "" || len(call.ID) > maxSessionObservationIDBytes || redact.SensitiveText(call.ID) {
				continue
			}
			nodes := []sessionNode{}
			for _, node := range call.Observed {
				if projected, ok := projectSessionNode(node); ok {
					nodes = append(nodes, projected)
				}
			}
			if len(nodes) == 0 {
				continue
			}
			observations = append(observations, sessionObservation{
				Order:         order,
				ObservationID: call.ID,
				Method:        call.Method,
				EvidenceRefs:  projectSessionEvidenceRefs(call.Evidence),
				HasScreenshot: sessionHasScreenshot(call.Evidence),
				Nodes:         nodes,
			})
		case "app.launch", "app.stop", "device.act", "agent.localInput", "web.click", "web.fill", "web.scroll":
			actions = append(actions, projectSessionAction(call))
		}
	}

	if len(observations) > maxSessionObservations {
		evidence.Truncated = true
		observations = observations[len(observations)-maxSessionObservations:]
	}
	totalNodes := 0
	for index := len(observations) - 1; index >= 0; index-- {
		observation := &observations[index]
		if len(observation.Nodes) > maxSessionNodesPerObservation {
			observation.Nodes = observation.Nodes[:maxSessionNodesPerObservation]
			observation.Truncated = true
			evidence.Truncated = true
		}
		remaining := maxSessionNodesTotal - totalNodes
		if remaining < 0 {
			remaining = 0
		}
		if len(observation.Nodes) > remaining {
			observation.Nodes = observation.Nodes[:remaining]
			observation.Truncated = true
			evidence.Truncated = true
		}
		totalNodes += len(observation.Nodes)
	}
	if len(actions) > maxSessionActions {
		evidence.Truncated = true
		actions = actions[len(actions)-maxSessionActions:]
	}

	keptObservations := map[string]bool{}
	for _, item := range observations {
		keptObservations[item.ObservationID] = true
	}
	keptActions := []sessionAction{}
	for _, action := range actions {
		if action.ObservationID != "" && !keptObservations[action.ObservationID] {
			continue
		}
		keptActions = append(keptActions, action)
	}
	evidence.Actions = keptActions
	evidence.Observations = observations
	for index, observation := range evidence.Observations {
		evidence.index[observation.ObservationID] = index
	}
	return evidence
}

func projectSessionNode(node sessionObservedNode) (sessionNode, bool) {
	if node.Ref <= 0 {
		return sessionNode{}, false
	}
	id := strings.TrimSpace(node.ID)
	if id == "" || redact.SensitiveText(id) {
		return sessionNode{}, false
	}
	projected := sessionNode{
		Ref:      node.Ref,
		ID:       boundUTF8(id, maxSessionNodeIDBytes),
		Editable: node.Editable,
		Checked:  node.Checked,
	}
	class := strings.TrimSpace(node.CaptionClass)
	if class != "" && !redact.SensitiveText(class) {
		projected.CaptionClass = boundUTF8(class, maxSessionNodeClassBytes)
	}
	if node.Editable {
		return projected, true
	}
	text := strings.TrimSpace(node.Text)
	if text != "" {
		if redact.SensitiveText(text) {
			return sessionNode{}, false
		}
		projected.Text = boundUTF8(text, maxSessionNodeTextBytes)
	}
	return projected, true
}

func projectSessionEvidenceRefs(refs []sessionEvidenceRef) []string {
	result := []string{}
	seen := map[string]bool{}
	for _, ref := range refs {
		text := strings.TrimSpace(ref.Ref)
		if text == "" || len(text) > maxSessionEvidenceRefBytes || redact.SensitiveText(text) || seen[text] {
			continue
		}
		seen[text] = true
		result = append(result, text)
		if len(result) >= maxSessionEvidenceRefs {
			break
		}
	}
	return result
}

// sessionHasScreenshot reports whether the observation carried a
// durable screenshot capture. Visual candidates may only bind such an
// observation: without captured pixels there is nothing a visual
// expectation can be reviewed against, and protected or failed captures
// never reach the evidence store.
func sessionHasScreenshot(refs []sessionEvidenceRef) bool {
	for _, ref := range refs {
		if ref.Kind == "screenshot" && strings.TrimSpace(ref.Ref) != "" {
			return true
		}
	}
	return false
}

func projectSessionAction(call sessionCall) sessionAction {
	action := sessionAction{Method: call.Method}
	if len(call.Params) == 0 {
		return action
	}
	var params map[string]any
	if json.Unmarshal(call.Params, &params) != nil {
		return action
	}
	if call.Method == "device.act" {
		if text, ok := params["action"].(string); ok && !redact.SensitiveText(text) {
			action.Action = boundUTF8(strings.TrimSpace(text), maxSessionActionBytes)
		}
	}
	if text, ok := params["observationId"].(string); ok {
		text = strings.TrimSpace(text)
		if len(text) <= maxSessionObservationIDBytes && !redact.SensitiveText(text) {
			action.ObservationID = text
		}
	}
	if number, ok := params["nodeRef"].(float64); ok && number > 0 && number == float64(int(number)) {
		action.NodeRef = int(number)
	}
	return action
}

func sanitizeSessionTitle(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	return boundUTF8(redact.RedactText(text), maxSessionTitleBytes)
}

func sanitizeUserMessage(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	return boundUTF8(redact.RedactText(text), maxSessionUserMessageBytes)
}

func boundUTF8(text string, maxBytes int) string {
	if maxBytes <= 0 || len(text) <= maxBytes {
		return text
	}
	limit := maxBytes - len("…")
	if limit < 0 {
		limit = 0
	}
	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit] + "…"
}
