package agentloop

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
	"unicode"

	"github.com/vilox-io/vilox/engine/contracts"
)

const redactedValue = "[redacted]"

const (
	stringBudget  = 4000
	arrayBudget   = 24
	treeBudget    = 16 << 10
	sessionBudget = 96 << 10
)

var (
	textCredentialPattern = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[^\s,;，；&]+`)
	textCookiePattern     = regexp.MustCompile(`(?i)(^|[^A-Za-z0-9_])(cookie|set[-_ ]?cookie)(\s*[:=：]\s*)[^\s,;，；]+(?:;\s*[^\s=;,，；]+\s*=\s*[^\s,;，；]+)*`)
	textURLPattern        = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^\s<>"']+`)
	textSecretPattern     = regexp.MustCompile(`(?i)(["']?(?:authorization|proxy-authorization|cookie|set-cookie|x-api-key|password|passwd|passcode|token|access[ _-]?token|refresh[ _-]?token|id[ _-]?token|session[ _-]?token|auth[ _-]?token|api[ _-]?key|apikey|secret|client[ _-]?secret|private[ _-]?key|access[ _-]?key|secret[ _-]?key|subscription[ _-]?key|otp|verification[ _-]?code|credentials?|密码|口令|验证码|密钥|令牌)["']?)(?:\s*[:=：]\s*|\s*(?:是|为)\s*|\s+is\s+)[^\r\n,，;；]+`)
	flowSummaryFields     = []string{
		"flowId", "seq", "deviceId", "runCell", "status", "sourceLevel", "at",
		"lifecycle", "incomplete", "truncated", "exchangeRef", "streamChunkCount",
		"durationMs", "method", "ruleId", "ruleSnapshotId", "mock", "patched",
		"sizeBytes", "error", "decodeError", "part", "readAt", "evidenceRefs",
		"fieldCount", "schemaVersion", "sectionCount", "requestComplete",
		"appIdentity", "urlTruncated", "methodTruncated", "ruleIdTruncated",
		"host", "path",
	}
	flowResultMarkers = []string{"sourcelevel", "lifecycle", "readat", "sections"}
	sensitiveSuffixes = []string{
		"authorization", "cookie", "apikey", "password", "passwd", "passcode",
		"privatekey", "secretkey", "accesskey", "authkey", "subscriptionkey",
		"signingkey", "clientsecret", "verificationcode", "credential", "credentials",
		"token", "secret", "signature", "密码", "口令", "验证码", "密钥", "令牌",
	}
	usageKeys = map[string]bool{
		"inputtoken": true, "outputtoken": true, "totaltoken": true,
		"prompttoken": true, "completiontoken": true, "reasoningtoken": true,
		"cachedtoken": true, "maxtoken": true, "tokencount": true,
		"tokenusage": true, "apikeyenv": true, "apikeyset": true,
	}
	locatorKeys = map[string]bool{
		"selector": true, "selectors": true, "locator": true, "locators": true,
		"rootpath": true, "container": true, "until": true,
	}
	visibleTextKeys = map[string]bool{
		"text": true, "label": true, "hint": true, "placeholder": true,
		"description": true, "title": true, "summary": true, "target": true,
	}
)

func normalizeKey(key string) string {
	return strings.Map(func(value rune) rune {
		if unicode.IsLetter(value) || unicode.IsDigit(value) {
			return unicode.ToLower(value)
		}
		return -1
	}, key)
}

func sensitiveKey(key string) bool {
	name := normalizeKey(key)
	if usageKeys[name] {
		return false
	}
	switch name {
	case "pwd", "xauth", "otp", "jwt":
		return true
	}
	for _, suffix := range sensitiveSuffixes {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}

func sensitiveQueryKey(key string) bool {
	name := normalizeKey(key)
	if sensitiveKey(key) {
		return true
	}
	switch name {
	case "key", "auth", "sig", "session", "sessionid", "sid":
		return true
	}
	return strings.HasSuffix(name, "accesskeyid")
}

func sensitiveText(value string) bool {
	return strings.Contains(value, redactedValue) || redactSensitiveText(value) != value
}

func sensitiveValue(value any, keySensitive func(string) bool) bool {
	switch typed := value.(type) {
	case map[string]any:
		for key, item := range typed {
			if keySensitive(key) {
				return true
			}
			lower := strings.ToLower(key)
			if (lower == "protected" || lower == "sensitive" || lower == "secure") && item == true {
				return true
			}
			if lower == "inputprotection" && strings.EqualFold(stringValue(item), "protected") {
				return true
			}
			if sensitiveValue(item, keySensitive) {
				return true
			}
		}
	case map[string]string:
		for key, item := range typed {
			if keySensitive(key) || sensitiveText(item) {
				return true
			}
		}
	case []any:
		for _, item := range typed {
			if sensitiveValue(item, keySensitive) {
				return true
			}
		}
	case string:
		return sensitiveText(typed)
	}
	return false
}

func draftSensitive(value any) bool {
	return sensitiveValue(value, sensitiveKey)
}

// SensitiveLaunchParams reports whether launch parameters contain sensitive
// query keys, URLs, or previously redacted values that cannot be replayed.
func SensitiveLaunchParams(value any) bool {
	return sensitiveValue(value, sensitiveQueryKey)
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

func isDocumentContainer(fields map[string]any) bool {
	if _, body := getField(fields, "body"); !body {
		return false
	}
	_, ref := getField(fields, "ref")
	_, source := getField(fields, "source")
	_, revision := getField(fields, "revision")
	_, path := getField(fields, "path")
	return ref || (source && revision && path)
}

func sanitizeURL(raw string, dropQuery bool) (clean, host, path string) {
	raw = strings.TrimSpace(raw)
	parsed, err := url.Parse(raw)
	if err != nil {
		clean = raw
		if index := strings.IndexAny(clean, "?#"); index >= 0 {
			clean = strings.TrimSpace(clean[:index])
		}
		return clean, "", ""
	}
	parsed.User = nil
	parsed.Fragment = ""
	parsed.RawFragment = ""
	if dropQuery {
		parsed.RawQuery = ""
		parsed.ForceQuery = false
	} else if parsed.RawQuery == "" {
		parsed.ForceQuery = false
	} else {
		parts := strings.Split(parsed.RawQuery, "&")
		for index, part := range parts {
			rawKey, _, ok := strings.Cut(part, "=")
			if !ok {
				continue
			}
			key := rawKey
			if decoded, err := url.QueryUnescape(rawKey); err == nil {
				key = decoded
			}
			if sensitiveQueryKey(key) {
				parts[index] = rawKey + "=" + redactedValue
			}
		}
		parsed.RawQuery = strings.Join(parts, "&")
	}
	return parsed.String(), parsed.Hostname(), parsed.EscapedPath()
}

func redactURL(raw string) string {
	clean, _, _ := sanitizeURL(raw, false)
	return clean
}

func redactSensitiveText(value string) string {
	if value == "" {
		return value
	}
	var out strings.Builder
	last := 0
	for _, loc := range textURLPattern.FindAllStringIndex(value, -1) {
		out.WriteString(redactSecrets(value[last:loc[0]]))
		match := value[loc[0]:loc[1]]
		end := len(match)
		for end > 0 && strings.ContainsRune(".,;:!?)]}", rune(match[end-1])) {
			if match[end-1] == ']' && strings.HasSuffix(match[:end], redactedValue) {
				break
			}
			end--
		}
		out.WriteString(redactURL(match[:end]))
		out.WriteString(match[end:])
		last = loc[1]
	}
	out.WriteString(redactSecrets(value[last:]))
	return out.String()
}

func redactSecrets(value string) string {
	value = textCredentialPattern.ReplaceAllString(value, "${1} "+redactedValue)
	value = textCookiePattern.ReplaceAllString(value, "${1}${2}${3}"+redactedValue)
	return textSecretPattern.ReplaceAllString(value, "${1}="+redactedValue)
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
				out[name] = boundString(text)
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
			_, host, path := sanitizeURL(text, true)
			if host != "" && stringValue(out["host"]) == "" {
				out["host"] = boundString(host)
			}
			if path != "" && stringValue(out["path"]) == "" {
				out["path"] = boundString(path)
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

func sanitizeEntries(value any, depth int, sensitive func(string) bool) any {
	entries, ok := value.(map[string]any)
	if !ok {
		return sanitizeValue(value, depth)
	}
	out := make(map[string]any, len(entries))
	for name, item := range entries {
		if sensitive(name) {
			out[name] = redactedValue
		} else {
			out[name] = sanitizeValue(item, depth+1)
		}
	}
	return out
}

func sanitizeMap(fields map[string]any, depth int) any {
	if isFlowResult(fields) {
		return projectFlow(fields, depth)
	}
	if isCapturedRequest(fields) {
		return projectCapturedRequest(fields, depth)
	}
	document := isDocumentContainer(fields)
	out := make(map[string]any, len(fields))
	for key, item := range fields {
		name := normalizeKey(key)
		if name == "screenshot" {
			if text, ok := item.(string); ok {
				out[key] = map[string]any{"omitted": true, "encodedBytes": len(text)}
				continue
			}
		}
		if name == "tree" {
			if raw, err := json.Marshal(item); err == nil && len(raw) > treeBudget {
				out[key] = map[string]any{"omitted": true, "encodedBytes": len(raw)}
				continue
			}
		}
		if locatorKeys[name] || strings.HasSuffix(name, "selector") {
			out[key] = item
			continue
		}
		if name == "source" || document && name == "body" {
			if text, ok := item.(string); ok {
				out[key] = text
				continue
			}
		}
		if sensitiveKey(key) {
			if _, ok := item.(bool); !ok {
				out[key] = redactedValue
				continue
			}
		}
		if name == "arguments" || name == "query" || name == "querycontains" {
			out[key] = sanitizeEntries(item, depth+1, sensitiveQueryKey)
			continue
		}
		if isURLKey(name) {
			if text, ok := item.(string); ok {
				out[key] = boundString(redactURL(text))
				continue
			}
		}
		if visibleTextKeys[name] {
			if text, ok := item.(string); ok {
				out[key] = boundString(text)
				continue
			}
		}
		out[key] = sanitizeValue(item, depth+1)
	}
	return out
}

func isURLKey(name string) bool {
	switch name {
	case "url", "urlpreview", "endpoint", "baseurl", "uri", "origin":
		return true
	}
	return strings.HasSuffix(name, "url") || strings.HasSuffix(name, "uri") || strings.HasSuffix(name, "endpoint")
}

func sanitizeValue(value any, depth int) any {
	if depth > 8 {
		return "[truncated:depth]"
	}
	switch typed := value.(type) {
	case map[string]any:
		return sanitizeMap(typed, depth)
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
		return boundString(redactSensitiveText(typed))
	default:
		return typed
	}
}

func boundString(value string) string {
	if len(value) > stringBudget {
		return value[:stringBudget] + "[truncated]"
	}
	return value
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
	if len(raw) == 0 || string(raw) == "null" {
		return raw
	}
	var value any
	if contracts.DecodeJSON(raw, &value) != nil {
		return raw
	}
	encoded, err := json.Marshal(sanitizeValue(value, 0))
	if err != nil {
		return raw
	}
	return encoded
}

func (call ToolCall) MarshalJSON() ([]byte, error) {
	type toolCallJSON ToolCall
	value := toolCallJSON(call)
	value.Error = redactSensitiveText(value.Error)
	value.Params = sanitizeRawMessage(call.Params)
	value.Result = sanitizeRawMessage(call.Result)
	return json.Marshal(value)
}

func (message Message) MarshalJSON() ([]byte, error) {
	type messageJSON Message
	value := messageJSON(message)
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
