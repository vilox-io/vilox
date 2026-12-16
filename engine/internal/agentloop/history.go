package agentloop

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
)

const (
	historyDefaultLimit    = 50
	historyMaxLimit        = 100
	historySnippetRunes    = 180
	historyIdentifierRunes = 80
)

var (
	historyCredentialPattern = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[^\s,;]+`)
	historySecretPattern     = regexp.MustCompile(`(?i)(["']?(?:authorization|proxy-authorization|cookie|set-cookie|x-api-key|password|passwd|passcode|token|access[ _-]?token|refresh[ _-]?token|api[ _-]?key|apikey|secret|client[ _-]?secret|private[ _-]?key|otp|verification[ _-]?code|credentials|credential|密码|口令|验证码)["']?)(?:\s*[:=：]\s*|\s*(?:是|为)\s*|\s+is\s+)[^\r\n,，;；]+`)
)

type historyItem struct {
	SessionID string `json:"sessionId"`
	Title     string `json:"title"`
	UpdatedAt string `json:"updatedAt"`
	Status    string `json:"status"`
	DeviceID  string `json:"deviceId"`
	Snippet   string `json:"snippet"`
	MessageID string `json:"messageId,omitempty"`
}

type historyResponse struct {
	Items []historyItem `json:"items"`
	Total int           `json:"total"`
}

type historyMatch struct {
	item    historyItem
	updated time.Time
}

type historyEntry struct {
	text      string
	messageID string
	at        time.Time
	order     int
	tool      bool
}

// History searches the workspace's persisted conversations without exposing
// credentials, tool arguments or raw tool output.
func (s *Service) History(ctx context.Context, workspace string, params map[string]any) (any, error) {
	if strings.TrimSpace(workspace) == "" {
		return nil, errors.New("WORKSPACE_REQUIRED")
	}
	query := historyNormalize(stringValue(params["query"]))
	needle := strings.ToLower(query)
	sessionID := strings.TrimSpace(stringValue(params["sessionId"]))
	deviceID := strings.TrimSpace(stringValue(params["deviceId"]))
	status := strings.TrimSpace(stringValue(params["status"]))
	from, hasFrom, err := historyParamTime(params["from"], "AGENT_HISTORY_FROM_INVALID")
	if err != nil {
		return nil, err
	}
	to, hasTo, err := historyParamTime(params["to"], "AGENT_HISTORY_TO_INVALID")
	if err != nil {
		return nil, err
	}
	limit := intParam(params["limit"])
	if limit <= 0 {
		limit = historyDefaultLimit
	}
	if limit > historyMaxLimit {
		limit = historyMaxLimit
	}

	rows, err := s.Store.List(ctx, sessionKind, workspace)
	if err != nil {
		return nil, err
	}
	matches := make([]historyMatch, 0, len(rows))
	for _, raw := range rows {
		var session Session
		if json.Unmarshal(raw, &session) != nil {
			continue
		}
		if sessionID != "" && session.ID != sessionID {
			continue
		}
		if deviceID != "" && session.Target.DeviceID != deviceID {
			continue
		}
		if status != "" && session.Status != status {
			continue
		}
		updated := historyTime(session.UpdatedAt)
		if updated.IsZero() {
			updated = historyTime(session.CreatedAt)
		}
		if hasFrom && (updated.IsZero() || updated.Before(from)) {
			continue
		}
		if hasTo && (updated.IsZero() || updated.After(to)) {
			continue
		}
		item, ok := historySessionItem(session, needle)
		if !ok {
			continue
		}
		matches = append(matches, historyMatch{item: item, updated: updated})
	}

	sort.SliceStable(matches, func(left, right int) bool {
		if !matches[left].updated.Equal(matches[right].updated) {
			return matches[left].updated.After(matches[right].updated)
		}
		return matches[left].item.SessionID < matches[right].item.SessionID
	})
	total := len(matches)
	if len(matches) > limit {
		matches = matches[:limit]
	}
	items := make([]historyItem, 0, len(matches))
	for _, match := range matches {
		items = append(items, match.item)
	}
	return historyResponse{Items: items, Total: total}, nil
}

func historySessionItem(session Session, needle string) (historyItem, bool) {
	title := strings.TrimSpace(redactHistoryText(session.Title))
	titleText := historyNormalize(title)
	item := historyItem{
		SessionID: session.ID,
		Title:     title,
		UpdatedAt: session.UpdatedAt,
		Status:    session.Status,
		DeviceID:  session.Target.DeviceID,
	}
	entries := historyEntries(session)

	if needle == "" {
		var latest, latestMessage *historyEntry
		for index := range entries {
			entry := &entries[index]
			if latest == nil || historyEntryNewer(*entry, *latest) {
				latest = entry
			}
			if !entry.tool && (latestMessage == nil || historyEntryNewer(*entry, *latestMessage)) {
				latestMessage = entry
			}
		}
		selected := latestMessage
		if selected == nil {
			selected = latest
		}
		if selected != nil {
			item.Snippet = historyExcerpt(selected.text, "")
			item.MessageID = selected.messageID
		} else if titleText != "" {
			item.Snippet = historyExcerpt(titleText, "")
		}
		return item, true
	}

	var matched *historyEntry
	for index := range entries {
		entry := &entries[index]
		if !historyMatches(entry.text, needle) {
			continue
		}
		if matched == nil || historyEntryNewer(*entry, *matched) {
			matched = entry
		}
	}
	if matched != nil {
		item.Snippet = historyExcerpt(matched.text, needle)
		item.MessageID = matched.messageID
		return item, true
	}
	if !historyMatches(titleText, needle) {
		return historyItem{}, false
	}
	item.Snippet = historyExcerpt(titleText, needle)
	return item, true
}

func historyEntries(session Session) []historyEntry {
	entries := make([]historyEntry, 0, len(session.Messages)+len(session.Calls))
	callIDs := make(map[string]bool, len(session.Calls))
	for _, call := range session.Calls {
		if call.ID != "" {
			callIDs[call.ID] = true
		}
	}
	toolMessages := make(map[string]string)
	for _, message := range session.Messages {
		if message.Role != MessageTool {
			continue
		}
		callID := message.ToolCall
		if callID == "" {
			callID = stringValue(message.Data["toolCallId"])
		}
		if callID != "" {
			toolMessages[callID] = message.ID
		}
	}

	order := 0
	for _, message := range session.Messages {
		if message.Role == MessageTool {
			callID := message.ToolCall
			if callID == "" {
				callID = stringValue(message.Data["toolCallId"])
			}
			if callID != "" && callIDs[callID] {
				continue
			}
			method := historyIdentifier(stringValue(message.Data["method"]))
			if method == "" {
				continue
			}
			entries = append(entries, historyEntry{
				text:      historyCallSummary(method, ""),
				messageID: message.ID,
				at:        historyTime(message.CreatedAt),
				order:     order,
				tool:      true,
			})
			order++
			continue
		}
		if historyMessageProtected(message) {
			continue
		}
		text := historySafeText(message.Text)
		if text == "" {
			continue
		}
		entries = append(entries, historyEntry{
			text:      text,
			messageID: message.ID,
			at:        historyTime(message.CreatedAt),
			order:     order,
		})
		order++
	}
	for _, call := range session.Calls {
		method := historyIdentifier(call.Method)
		if method == "" {
			continue
		}
		at := historyTime(call.EndedAt)
		if at.IsZero() {
			at = historyTime(call.StartedAt)
		}
		entries = append(entries, historyEntry{
			text:      historyCallSummary(method, historyIdentifier(call.Status)),
			messageID: toolMessages[call.ID],
			at:        at,
			order:     order,
			tool:      true,
		})
		order++
	}
	return entries
}

func historyMessageProtected(message Message) bool {
	for _, key := range []string{"protected", "sensitive", "secure", "redacted"} {
		if value, ok := message.Data[key].(bool); ok && value {
			return true
		}
	}
	return strings.EqualFold(stringValue(message.Data["inputProtection"]), "protected")
}

func historyCallSummary(method, status string) string {
	summary := "工具调用 " + method
	if status != "" {
		summary += " · " + status
	}
	return summary
}

func historyIdentifier(value string) string {
	text := historySafeText(value)
	runes := []rune(text)
	if len(runes) > historyIdentifierRunes {
		text = string(runes[:historyIdentifierRunes])
	}
	return text
}

func historyEntryNewer(left, right historyEntry) bool {
	if !left.at.Equal(right.at) {
		return left.at.After(right.at)
	}
	return left.order > right.order
}

func historySafeText(value string) string {
	return historyNormalize(redactHistoryText(value))
}

func historyNormalize(value string) string {
	return strings.Join(strings.Fields(value), " ")
}

func redactHistoryText(value string) string {
	value = historyCredentialPattern.ReplaceAllString(value, "${1} "+redactedValue)
	return historySecretPattern.ReplaceAllString(value, "${1}="+redactedValue)
}

func historyMatches(text, needleLower string) bool {
	if needleLower == "" {
		return true
	}
	return strings.Contains(strings.ToLower(text), needleLower)
}

func historyExcerpt(text, needle string) string {
	if text == "" {
		return ""
	}
	runes := []rune(text)
	if len(runes) <= historySnippetRunes {
		return text
	}
	start := 0
	if needle != "" {
		if index := historyIndexFold(runes, []rune(needle)); index >= 0 {
			start = index - historySnippetRunes/3
			if start < 0 {
				start = 0
			}
			if start+historySnippetRunes > len(runes) {
				start = len(runes) - historySnippetRunes
			}
		}
	}
	end := start + historySnippetRunes
	excerpt := string(runes[start:end])
	if start > 0 {
		excerpt = "…" + excerpt
	}
	if end < len(runes) {
		excerpt += "…"
	}
	return excerpt
}

func historyIndexFold(haystack, needle []rune) int {
	if len(needle) == 0 {
		return 0
	}
	for start := 0; start+len(needle) <= len(haystack); start++ {
		matched := true
		for offset := range needle {
			if unicode.ToLower(haystack[start+offset]) != unicode.ToLower(needle[offset]) {
				matched = false
				break
			}
		}
		if matched {
			return start
		}
	}
	return -1
}

func historyParamTime(value any, code string) (time.Time, bool, error) {
	raw := strings.TrimSpace(stringValue(value))
	if raw == "" {
		return time.Time{}, false, nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, false, errors.New(code)
	}
	return parsed, true, nil
}

func historyTime(value string) time.Time {
	parsed, _ := time.Parse(time.RFC3339Nano, strings.TrimSpace(value))
	return parsed
}
