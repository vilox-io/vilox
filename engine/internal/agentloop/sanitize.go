package agentloop

import "encoding/json"

const (
	stringBudget  = 4000
	arrayBudget   = 24
	treeBudget    = 16 << 10
	sessionBudget = 96 << 10
)

func sanitizeResult(value any) any {
	return sanitizeValue(value, 0)
}

func sanitizeValue(value any, depth int) any {
	if depth > 8 {
		return "[truncated:depth]"
	}
	switch typed := value.(type) {
	case map[string]any:
		out := map[string]any{}
		for key, item := range typed {
			if key == "screenshot" {
				if text, ok := item.(string); ok {
					out[key] = map[string]any{"omitted": true, "encodedBytes": len(text)}
					continue
				}
			}
			if key == "tree" {
				raw, err := json.Marshal(item)
				if err == nil && len(raw) > treeBudget {
					out[key] = map[string]any{"omitted": true, "encodedBytes": len(raw)}
					continue
				}
			}
			out[key] = sanitizeValue(item, depth+1)
		}
		return out
	case []any:
		out := make([]any, 0, len(typed))
		for index, item := range typed {
			if index == arrayBudget {
				out = append(out, "[truncated:items]")
				break
			}
			out = append(out, sanitizeValue(item, depth+1))
		}
		return out
	case string:
		if len(typed) > stringBudget {
			return typed[:stringBudget] + "[truncated]"
		}
		return typed
	default:
		return typed
	}
}

func clampSession(session *Session) {
	for {
		raw, err := json.Marshal(session)
		if err != nil || len(raw) <= sessionBudget {
			return
		}
		if len(session.Messages) > 80 {
			session.Messages = append([]Message{}, session.Messages[len(session.Messages)-80:]...)
			continue
		}
		for index := range session.Calls {
			if len(session.Calls[index].Result) > 2048 {
				session.Calls[index].Result = json.RawMessage(`{"truncated":true}`)
			}
		}
		if len(session.Messages) > 24 {
			session.Messages = append([]Message{}, session.Messages[len(session.Messages)-24:]...)
			continue
		}
		return
	}
}
