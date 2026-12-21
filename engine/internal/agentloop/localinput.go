package agentloop

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
)

// LocalInput accepts protected input only through the caller's local
// same-user channel. The value is used for one device action and never enters
// session state, history or errors.
func (s *Service) LocalInput(ctx context.Context, workspace string, params map[string]any) (Session, error) {
	sessionID := stringValue(params["sessionId"])
	text, ok := params["text"].(string)
	if !ok {
		return Session{}, errors.New("AGENT_LOCAL_INPUT_TEXT_REQUIRED")
	}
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
	// A waiting session may be parked on a high-risk approval. Local input is
	// a reply to an answer or step-budget pause only; clearing any other
	// approval here would silently accept it.
	if session.Status == StatusWaitingUser &&
		(session.Pending == nil || session.Pending.Kind != "answer" && session.Pending.Kind != "step_budget") {
		return Session{}, errors.New("AGENT_LOCAL_INPUT_NOT_PAUSED")
	}
	if session.Status != StatusWaitingUser && session.Status != StatusObserving {
		return Session{}, errors.New("AGENT_LOCAL_INPUT_NOT_PAUSED")
	}
	if session.Target.DeviceID == "" {
		return Session{}, errors.New("AGENT_TARGET_DEVICE_REQUIRED")
	}
	if session.Screen == nil || session.Screen.DeviceID != session.Target.DeviceID {
		return Session{}, errors.New("AGENT_LIVE_OBSERVATION_REQUIRED")
	}
	screen := session.Screen
	if app, ok := session.Target.App.(string); ok && app != "" && app != screen.AppID {
		return Session{}, errors.New("AGENT_APP_CHANGED")
	}
	if screen.AppID == "" {
		return Session{}, errors.New("AGENT_APP_UNAVAILABLE")
	}
	if screen.ObservationID == "" || stringValue(params["observationId"]) != screen.ObservationID {
		return Session{}, errors.New("AGENT_LIVE_OBSERVATION_REQUIRED")
	}
	ref, ok := contracts.JSONInteger(params["nodeRef"])
	if !ok || ref < 1 || ref > int64(len(screen.Nodes)) {
		return Session{}, errors.New("AGENT_NODE_NOT_OBSERVED")
	}
	// A pause that named a protected field pins the reply to that exact
	// observation and node. A refreshed screen or a different ref means the
	// value would land in another field, so the user must be asked again.
	if session.Pending != nil {
		if localInput, ok := session.Pending.Data["localInput"].(map[string]any); ok {
			pinnedRef, validRef := contracts.JSONInteger(localInput["nodeRef"])
			if stringValue(localInput["observationId"]) != screen.ObservationID || !validRef || pinnedRef != ref {
				return Session{}, errors.New("AGENT_LOCAL_INPUT_TARGET_CHANGED")
			}
		}
	}
	selector, targetIdentity, err := screen.localInputSelector(int(ref))
	if err != nil {
		return Session{}, err
	}

	label := session.LocalInputFields[stringValue(selector["id"])]
	if params["finalForField"] == true && label == "" {
		return Session{}, errors.New("AGENT_LOCAL_INPUT_LABEL_REQUIRED")
	}
	if session.localInputComplete(label) {
		return Session{}, errors.New("AGENT_LOCAL_INPUT_COMPLETE")
	}
	var verify *localTextCheck
	if raw, requested := params["expectedText"]; requested {
		expected, valid := raw.(string)
		if !valid {
			return Session{}, errors.New("AGENT_LOCAL_INPUT_TEXT_REQUIRED")
		}
		node := screen.Nodes[int(ref)-1]
		if node.LocalInputLabel == "" || node.InputProtection != "unknown" || sensitiveText(expected) {
			return Session{}, errors.New("AGENT_LOCAL_INPUT_CHECK_INELIGIBLE")
		}
		verify = &localTextCheck{
			Expected: expected,
			Device:   session.Target.DeviceID,
			App:      screen.AppID,
			ID:       targetIdentity.ID,
			Class:    targetIdentity.Class,
		}
	}

	replace, _ := params["replace"].(bool)
	actParams := map[string]any{
		"deviceId":       session.Target.DeviceID,
		"action":         "type",
		"selector":       selector,
		"text":           text,
		"replace":        replace,
		"sensitive":      true,
		"expectedApp":    screen.AppID,
		"observationId":  screen.ObservationID,
		"nodeRef":        int(ref),
		"source":         "localInput",
		"targetIdentity": targetIdentity,
	}
	if slot := strings.TrimSpace(stringValue(params["slot"])); slot != "" {
		actParams["slot"] = slot
	}
	if params["finalForField"] == true {
		actParams["finalForField"] = true
	}

	session.Pending = nil
	session.Step = 0
	session.Error = ""
	return s.executeToolWithReadback(ctx, session, "device.act", actParams, nil, verify)
}

// Kept only on the stack until the input's own live readback. Never sent to the device.
type localTextCheck struct {
	Expected    string
	Device      string
	App         string
	ID          string
	Class       string
	InputID     string
	TargetFacts *localInputTargetFacts
}

type localInputTargetFacts struct {
	Enabled  bool
	Visible  bool
	Editable bool
}

// callTool has normalized the tree to JSON values. Compare before compactScreen
// removes protected text, without serializing the unredacted tree again.
func verifyLocalText(check *localTextCheck, session Session, object map[string]any) string {
	if object["treeComplete"] != true || object["source"] != "live" || object["stale"] != false ||
		check.Device == "" || session.Target.DeviceID != check.Device ||
		check.App == "" || object["appId"] != check.App || stringValue(session.Target.App) != check.App {
		return "unavailable"
	}
	var target map[string]any
	matches := 0
	var visit func(any)
	visit = func(tree any) {
		nodes, _ := tree.([]any)
		for _, item := range nodes {
			node, _ := item.(map[string]any)
			if node["id"] == check.ID {
				target = node
				matches++
			}
			visit(node["children"])
		}
	}
	visit(object["tree"])
	if matches != 1 || target["class"] != check.Class || target["editable"] != true ||
		target["inputProtection"] != "unknown" || target["visible"] == false {
		return "unavailable"
	}
	text, present := target["text"].(string)
	if !present || slices.Contains(stringSlice(target["unavailableFields"]), "text") {
		return "unavailable"
	}
	if text != check.Expected {
		return "mismatched"
	}
	check.TargetFacts = targetFactsForLocalInput(target)
	return "matched"
}

func targetFactsForLocalInput(target map[string]any) *localInputTargetFacts {
	unavailable := stringSlice(target["unavailableFields"])
	for _, field := range []string{"id", "class", "enabled", "visible", "editable"} {
		if slices.Contains(unavailable, field) {
			return nil
		}
	}
	enabled, enabledKnown := target["enabled"].(bool)
	visible, visibleKnown := target["visible"].(bool)
	editable, editableKnown := target["editable"].(bool)
	if !enabledKnown || !visibleKnown || !editableKnown {
		return nil
	}
	return &localInputTargetFacts{
		Enabled:  enabled,
		Visible:  visible,
		Editable: editable,
	}
}

// Only the local operator knows when a sequence of entries is exhausted.
// Derive that fact from completed calls, scoped to the current user turn.
func (session Session) localInputComplete(label string) bool {
	if label == "" {
		return false
	}
	for i := len(session.Calls) - 1; i >= 0; i-- {
		call := session.Calls[i]
		if call.Turn != session.Turn {
			break
		}
		if call.Method != "agent.localInput" || call.Status != "done" {
			continue
		}
		params := decode(call.Params)
		selector, _ := params["selector"].(map[string]any)
		if params["finalForField"] == true && session.LocalInputFields[stringValue(selector["id"])] == label {
			return true
		}
	}
	return false
}

func localInputToolParams(params map[string]any) map[string]any {
	out := map[string]any{
		"action":       firstNonEmpty(stringValue(params["action"]), "type"),
		"replace":      params["replace"] == true,
		"protected":    true,
		"valueOmitted": true,
	}
	if selector, ok := params["selector"]; ok {
		out["selector"] = selector
	}
	if params["finalForField"] == true {
		out["finalForField"] = true
	}
	if observationID := stringValue(params["observationId"]); observationID != "" {
		out["observationId"] = observationID
	}
	if nodeRef, ok := contracts.JSONInteger(params["nodeRef"]); ok {
		out["nodeRef"] = nodeRef
	}
	if slot := strings.TrimSpace(stringValue(params["slot"])); slot != "" {
		out["slot"] = slot
	}
	return out
}

func safeLocalInputError(err error, text string) error {
	if err == nil {
		return nil
	}
	original := err.Error()
	// The leading UPPER_SNAKE token is the public error contract. Scrub only
	// the diagnostic detail so a short secret can never mangle the code.
	codeEnd := strings.IndexAny(original, ": \n\r\t")
	if codeEnd < 0 {
		codeEnd = len(original)
	}
	head, detail := original[:codeEnd], original[codeEnd:]
	isCode := len(head) >= 2 && head[0] >= 'A' && head[0] <= 'Z'
	if isCode {
		for _, c := range head[1:] {
			if (c < 'A' || c > 'Z') && c != '_' && (c < '0' || c > '9') {
				isCode = false
				break
			}
		}
	}
	if !isCode {
		head, detail = "", original
	}
	message := detail
	if text != "" {
		quoted := strconv.Quote(text)
		for _, secret := range []string{
			text,
			strings.TrimSuffix(strings.TrimPrefix(quoted, `"`), `"`),
			url.QueryEscape(text),
			url.PathEscape(text),
		} {
			if secret != "" {
				message = strings.ReplaceAll(message, secret, redactedValue)
			}
		}
	}
	message = redactSensitiveText(message)
	if text != "" {
		message = strings.ReplaceAll(message, text, redactedValue)
	}
	if head+message == original {
		return err
	}
	return errors.New(head + message)
}
