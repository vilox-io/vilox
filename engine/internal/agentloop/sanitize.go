package agentloop

import (
	"encoding/json"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/model"
	"github.com/vilox-io/vilox/engine/internal/redact"
)

const (
	redactedValue = redact.Redacted

	stringBudget  = 4000
	arrayBudget   = 24
	treeBudget    = 16 << 10
	sessionBudget = 96 << 10
)

var (
	agentRedactionLimits = redact.Limits{
		MaxDepth: 8, MaxArrayItems: arrayBudget, MaxStringBytes: stringBudget,
	}
	flowSummaryFields = []string{
		"flowId", "seq", "deviceId", "runCell", "status", "sourceLevel", "at",
		"lifecycle", "incomplete", "truncated", "exchangeRef", "streamChunkCount",
		"durationMs", "method", "ruleId", "ruleSnapshotId", "mock", "patched",
		"sizeBytes", "error", "decodeError", "part", "readAt", "evidenceRefs",
		"fieldCount", "schemaVersion", "sectionCount", "requestComplete",
		"appIdentity", "urlTruncated", "methodTruncated", "ruleIdTruncated",
		"host", "path",
	}
	flowResultMarkers = []string{"sourcelevel", "lifecycle", "readat", "sections"}
)

func normalizeKey(key string) string {
	return redact.NormalizeKey(key)
}

func sensitiveKey(key string) bool {
	return redact.SensitiveKey(key)
}

func sensitiveText(value string) bool {
	return redact.SensitiveText(value)
}

func draftSensitive(value any) bool {
	return redact.SensitiveValue(value, redact.SensitiveKey)
}

// SensitiveLaunchParams reports whether launch parameters contain sensitive
// query keys, URLs, or previously redacted values that cannot be replayed.
func SensitiveLaunchParams(value any) bool {
	return redact.SensitiveValue(value, redact.SensitiveQueryKey)
}

func getField(fields map[string]any, normalized string) (any, bool) {
	for key, value := range fields {
		if normalizeKey(key) == normalized {
			return value, true
		}
	}
	return nil, false
}

func putCount(out map[string]any, key string, value any) {
	switch typed := value.(type) {
	case map[string]any:
		out[key] = len(typed)
	case []any:
		out[key] = len(typed)
	}
}

func isFlowResult(fields map[string]any) bool {
	if _, ok := getField(fields, "flowid"); !ok {
		return false
	}
	for _, name := range flowResultMarkers {
		if _, ok := getField(fields, name); ok {
			return true
		}
	}
	return false
}

// isFailureTriage confirms a run.triage result: the FailureTriage shape has
// a string summary, an integer failedStep and an evidence map whose
// contract requires a cell key. Other summaries never carry that bundle.
func isFailureTriage(fields map[string]any) bool {
	summary, ok := getField(fields, "summary")
	if !ok {
		return false
	}
	if _, isString := summary.(string); !isString {
		return false
	}
	if step, ok := getField(fields, "failedstep"); !ok {
		return false
	} else if _, isInteger := contracts.JSONInteger(step); !isInteger {
		return false
	}
	evidence, ok := getField(fields, "evidence")
	if !ok {
		return false
	}
	evidenceFields, ok := evidence.(map[string]any)
	if !ok {
		return false
	}
	_, ok = getField(evidenceFields, "cell")
	return ok
}

// projectTriage keeps the structured triage fields and omits the narrative
// summary entirely: the producer composes it verbatim from step action and
// error text, which can echo raw user input the sanitizers cannot classify.
func projectTriage(fields map[string]any, depth int) map[string]any {
	out := make(map[string]any)
	for _, name := range []string{"failedStep", "attempt", "facts", "comparison", "evidence"} {
		if value, ok := getField(fields, normalizeKey(name)); ok {
			out[name] = sanitizeValue(value, depth+1)
		}
	}
	return out
}

func isCapturedRequest(fields map[string]any) bool {
	raw, ok := getField(fields, "flow")
	if !ok {
		return false
	}
	flow, ok := raw.(map[string]any)
	if !ok {
		return false
	}
	_, ok = getField(flow, "flowid")
	return ok
}

func redactURL(raw string) string {
	return redact.RedactURL(raw)
}

func redactSensitiveText(value string) string {
	return redact.RedactText(value)
}

func projectFlow(fields map[string]any, depth int) map[string]any {
	out := make(map[string]any)
	for _, name := range flowSummaryFields {
		value, ok := getField(fields, normalizeKey(name))
		if !ok {
			continue
		}
		if name == "host" || name == "path" {
			if text, ok := value.(string); ok {
				out[name] = redact.BoundString(redactSensitiveText(text), stringBudget)
				continue
			}
		}
		out[name] = sanitizeValue(value, depth+1)
	}
	if _, ok := out["method"]; !ok {
		if value, ok := getField(fields, "methodpreview"); ok {
			out["method"] = sanitizeValue(value, depth+1)
		}
	}
	if _, ok := out["ruleid"]; !ok {
		if value, ok := getField(fields, "ruleidpreview"); ok {
			out["ruleId"] = sanitizeValue(value, depth+1)
		}
	}
	if stringValue(out["host"]) == "" || stringValue(out["path"]) == "" {
		for _, key := range []string{"url", "urlpreview"} {
			raw, ok := getField(fields, key)
			if !ok {
				continue
			}
			text, ok := raw.(string)
			if !ok || strings.TrimSpace(text) == "" {
				continue
			}
			_, host, path := redact.SanitizeURL(text, true)
			if host != "" && stringValue(out["host"]) == "" {
				out["host"] = redact.BoundString(redactSensitiveText(host), stringBudget)
			}
			if path != "" && stringValue(out["path"]) == "" {
				out["path"] = redact.BoundString(redactSensitiveText(path), stringBudget)
			}
			break
		}
	}
	if value, ok := getField(fields, "values"); ok {
		putCount(out, "fieldCount", value)
	}
	if value, ok := getField(fields, "sections"); ok {
		putCount(out, "sectionCount", value)
	}
	return out
}

func projectCapturedRequest(fields map[string]any, depth int) map[string]any {
	out := make(map[string]any)
	if flow, ok := getField(fields, "flow"); ok {
		out["flow"] = sanitizeValue(flow, depth+1)
	}
	if refs, ok := getField(fields, "evidencerefs"); ok {
		out["evidenceRefs"] = sanitizeValue(refs, depth+1)
	}
	if value, ok := getField(fields, "headers"); ok {
		putCount(out, "headerCount", value)
	} else if value, ok := getField(fields, "headercount"); ok {
		out["headerCount"] = sanitizeValue(value, depth+1)
	}
	if value, ok := getField(fields, "query"); ok {
		putCount(out, "queryCount", value)
	} else if value, ok := getField(fields, "querycount"); ok {
		out["queryCount"] = sanitizeValue(value, depth+1)
	}
	if value, ok := getField(fields, "bodybase64"); ok {
		if text, ok := value.(string); ok {
			out["hasBody"] = text != ""
		}
	} else if value, ok := getField(fields, "hasbody"); ok {
		out["hasBody"] = sanitizeValue(value, depth+1)
	}
	return out
}

func sanitizeMap(fields map[string]any, depth int) any {
	if isFailureTriage(fields) {
		return projectTriage(fields, depth)
	}
	if isFlowResult(fields) {
		return projectFlow(fields, depth)
	}
	if isCapturedRequest(fields) {
		return projectCapturedRequest(fields, depth)
	}
	out := make(map[string]any, len(fields))
	for key, item := range fields {
		if normalizeKey(key) == "grounding" {
			if grounding, ok := item.(map[string]any); ok {
				out[key] = sanitizeGrounding(grounding, depth+1)
				continue
			}
		}
		out[key] = sanitizeField(key, item, depth+1)
	}
	return out
}

func sanitizeField(key string, item any, depth int) any {
	name := normalizeKey(key)
	if name == "screenshot" {
		if text, ok := item.(string); ok {
			return map[string]any{"omitted": true, "encodedBytes": len(text)}
		}
	}
	if name == "tree" {
		if raw, err := json.Marshal(item); err == nil && len(raw) > treeBudget {
			return map[string]any{"omitted": true, "encodedBytes": len(raw)}
		}
	}
	if result, handled := redact.SanitizeFieldValue(key, item, agentRedactionLimits, depth); handled {
		return result
	}
	return sanitizeValue(item, depth)
}

func sanitizeGrounding(fields map[string]any, depth int) map[string]any {
	out := make(map[string]any, len(fields))
	for key, item := range fields {
		if normalizeKey(key) == "regions" {
			if regions, ok := item.([]any); ok {
				out[key] = sanitizeList(regions, depth+1, model.MaxScreenGroundingRegions)
				continue
			}
		}
		out[key] = sanitizeField(key, item, depth+1)
	}
	return out
}

func sanitizeList(items []any, depth, budget int) []any {
	limit := len(items)
	if budget > 0 && limit > budget {
		limit = budget
	}
	out := make([]any, 0, limit+1)
	for _, item := range items[:limit] {
		out = append(out, sanitizeValue(item, depth+1))
	}
	if limit < len(items) {
		out = append(out, redact.ItemsTruncated)
	}
	return out
}

func sanitizeValue(value any, depth int) any {
	if depth > agentRedactionLimits.MaxDepth {
		return redact.DepthTruncated
	}
	switch typed := value.(type) {
	case map[string]any:
		return sanitizeMap(typed, depth)
	case []any:
		return sanitizeList(typed, depth, arrayBudget)
	case string:
		return redact.BoundString(redactSensitiveText(typed), stringBudget)
	default:
		return typed
	}
}

// In-process dispatch can return Go structs at any level of a tool result.
// Project them to the same JSON fields seen over RPC before walking the result.
func jsonValue(value any) (any, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var out any
	err = contracts.DecodeJSON(raw, &out)
	return out, err
}

func sanitizeResult(value any) any {
	if projected, err := jsonValue(value); err == nil {
		value = projected
	}
	return sanitizeValue(value, 0)
}

func sanitizeRawMessage(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}
	var value any
	if contracts.DecodeJSON(raw, &value) != nil {
		encoded, err := json.Marshal(redactSensitiveText(string(raw)))
		if err != nil {
			return json.RawMessage(`null`)
		}
		return encoded
	}
	encoded, err := json.Marshal(sanitizeValue(value, 0))
	if err != nil {
		return json.RawMessage(`null`)
	}
	return encoded
}

func (call ToolCall) MarshalJSON() ([]byte, error) {
	type toolCallJSON ToolCall
	value := toolCallJSON(call)
	value.Error = redactSensitiveText(value.Error)
	value.Params = sanitizeRawMessage(call.Params)
	value.Result = sanitizeRawMessage(call.Result)
	if call.Observed != nil {
		value.Observed = make([]observedText, len(call.Observed))
		for index, observed := range call.Observed {
			observed.Text = redactSensitiveText(observed.Text)
			value.Observed[index] = observed
		}
	}
	return json.Marshal(value)
}

func (message Message) MarshalJSON() ([]byte, error) {
	type messageJSON Message
	value := messageJSON(message)
	value.Text = redactSensitiveText(value.Text)
	if message.Data != nil {
		if data, ok := sanitizeResult(message.Data).(map[string]any); ok {
			value.Data = data
		}
	}
	return json.Marshal(value)
}

// Bound bulky receipts without deleting earlier user instructions or
// assistant conclusions. Only the prompt projection limits chat history.
func clampSession(session *Session) {
	raw, err := json.Marshal(session)
	if err != nil || len(raw) <= sessionBudget {
		return
	}
	for index := range session.Calls {
		if len(session.Calls[index].Result) > 2048 && index < len(session.Calls)-1 {
			session.Calls[index].Result = json.RawMessage(`{"truncated":true}`)
		}
	}
}
