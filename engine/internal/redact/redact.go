// Package redact owns the single context-free redaction policy shared by model
// evidence preparation and agent-loop context projection. Projection-specific
// shapes and size budgets remain in the packages that own those surfaces.
package redact

import (
	"net/url"
	"regexp"
	"strings"
	"unicode"
)

const (
	Redacted        = "[redacted]"
	DepthTruncated  = "[truncated:depth]"
	ItemsTruncated  = "[truncated:items]"
	StringTruncated = "[truncated]"
)

// Limits bounds recursive structure sanitization. A zero limit disables that
// bound. Depths are zero-based from the root value.
type Limits struct {
	MaxDepth       int
	MaxArrayItems  int
	MaxStringBytes int
}

var (
	credentialPattern = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[^\s,;，；&]+`)
	cookiePattern     = regexp.MustCompile(`(?i)(^|[^A-Za-z0-9_])(cookie|set[-_ ]?cookie)(\s*[:=：]\s*)[^\s,;，；]+(?:;\s*[^\s=;,，；]+\s*=\s*[^\s,;，；]+)*`)
	urlPattern        = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^\s<>"']+`)
	// Only a complete empty-field instruction qualifies. Never exempt an
	// assignment because its value starts with an empty-looking word.
	emptyInputInstruction = regexp.MustCompile(`^(?:密码|口令|验证码|密钥|令牌)为空(?:时|后)?(?:提交|登录|点击提交|点击登录)(?:一次|两次)?[。！？]?$`)
	secretPattern         = regexp.MustCompile(`(?i)(["']?(?:authorization|proxy-authorization|cookie|set-cookie|x-api-key|password|passwd|passcode|token|access[ _-]?token|refresh[ _-]?token|id[ _-]?token|session[ _-]?token|auth[ _-]?token|api[ _-]?key|apikey|secret|client[ _-]?secret|private[ _-]?key|access[ _-]?key|secret[ _-]?key|subscription[ _-]?key|otp|verification[ _-]?code|credentials?|密码|口令|验证码|密钥|令牌)["']?)(?:\s*[:=：]\s*|\s*(?:是|为)\s*|\s+is\s+)[^\r\n,，;；]+`)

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
)

func NormalizeKey(key string) string {
	return strings.Map(func(value rune) rune {
		if unicode.IsLetter(value) || unicode.IsDigit(value) {
			return unicode.ToLower(value)
		}
		return -1
	}, key)
}

// SensitiveKey reports whether a structural field name identifies a secret.
// Usage counters such as inputTokens are diagnostic metadata and stay visible.
func SensitiveKey(key string) bool {
	name := NormalizeKey(key)
	if usageKeys[name] {
		return false
	}
	switch name {
	case "pwd", "xauth", "otp", "jwt", "auth":
		return true
	}
	for _, suffix := range sensitiveSuffixes {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}

// SensitiveQueryKey is the stricter policy for URL and query-map keys.
func SensitiveQueryKey(key string) bool {
	if SensitiveKey(key) {
		return true
	}
	name := NormalizeKey(key)
	switch name {
	case "key", "sig", "session", "sessionid", "sid":
		return true
	}
	return strings.HasSuffix(name, "accesskeyid")
}

func SensitiveText(value string) bool {
	return strings.Contains(value, Redacted) || RedactText(value) != value
}

// SensitiveValue reports whether a JSON-like value carries sensitive keys,
// protected markers, or text that the redaction policy would change.
func SensitiveValue(value any, keySensitive func(string) bool) bool {
	if keySensitive == nil {
		keySensitive = SensitiveKey
	}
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
			if lower == "inputprotection" {
				if text, ok := item.(string); ok && strings.EqualFold(text, "protected") {
					return true
				}
			}
			if SensitiveValue(item, keySensitive) {
				return true
			}
		}
	case map[string]string:
		for key, item := range typed {
			if keySensitive(key) || SensitiveText(item) {
				return true
			}
		}
	case []any:
		for _, item := range typed {
			if SensitiveValue(item, keySensitive) {
				return true
			}
		}
	case string:
		return SensitiveText(typed)
	}
	return false
}

// isURLKey expects name to be normalized with NormalizeKey.
func isURLKey(name string) bool {
	switch name {
	case "url", "urlpreview", "endpoint", "baseurl", "uri", "origin":
		return true
	}
	return strings.HasSuffix(name, "url") || strings.HasSuffix(name, "uri") || strings.HasSuffix(name, "endpoint")
}

// SanitizeURL strips credentials and fragments, redacts sensitive query keys
// and embedded secrets, and optionally removes the complete query string.
func SanitizeURL(raw string, dropQuery bool) (clean, host, path string) {
	raw = strings.TrimSpace(raw)
	parsed, err := url.Parse(raw)
	if err != nil {
		clean = raw
		if index := strings.IndexAny(clean, "?#"); index >= 0 {
			clean = strings.TrimSpace(clean[:index])
		}
		return redactSecrets(clean), "", ""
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
			rawKey, rawValue, hasValue := strings.Cut(part, "=")
			key := rawKey
			if decoded, decodeErr := url.QueryUnescape(rawKey); decodeErr == nil {
				key = decoded
			}
			if SensitiveQueryKey(key) {
				parts[index] = rawKey + "=" + Redacted
				continue
			}
			if !hasValue {
				parts[index] = redactSecrets(part)
				continue
			}
			decoded, decodeErr := url.QueryUnescape(rawValue)
			if decodeErr != nil {
				parts[index] = rawKey + "=" + redactSecrets(rawValue)
				continue
			}
			redacted := redactSecrets(decoded)
			if redacted != decoded {
				parts[index] = rawKey + "=" + url.QueryEscape(redacted)
			} else {
				parts[index] = rawKey + "=" + rawValue
			}
		}
		parsed.RawQuery = strings.Join(parts, "&")
	}
	if redactedPath := redactSecrets(parsed.Path); redactedPath != parsed.Path {
		parsed.Path = redactedPath
		parsed.RawPath = ""
	}
	return parsed.String(), parsed.Hostname(), parsed.EscapedPath()
}

func RedactURL(raw string) string {
	clean, _, _ := SanitizeURL(raw, false)
	return clean
}

// RedactText redacts URLs, credentials, cookies, and secret assignments while
// preserving surrounding readable diagnostic text.
func RedactText(value string) string {
	if value == "" {
		return value
	}
	var out strings.Builder
	last := 0
	for _, loc := range urlPattern.FindAllStringIndex(value, -1) {
		out.WriteString(redactSecrets(value[last:loc[0]]))
		match := value[loc[0]:loc[1]]
		end := len(match)
		for end > 0 && strings.ContainsRune(".,;:!?)]}", rune(match[end-1])) {
			if match[end-1] == ']' && strings.HasSuffix(match[:end], Redacted) {
				break
			}
			end--
		}
		out.WriteString(RedactURL(match[:end]))
		out.WriteString(match[end:])
		last = loc[1]
	}
	out.WriteString(redactSecrets(value[last:]))
	return out.String()
}

func redactSecrets(value string) string {
	value = credentialPattern.ReplaceAllString(value, "${1} "+Redacted)
	value = cookiePattern.ReplaceAllString(value, "${1}${2}${3}"+Redacted)
	return secretPattern.ReplaceAllStringFunc(value, func(match string) string {
		if emptyInputInstruction.MatchString(match) {
			return match
		}
		return secretPattern.FindStringSubmatch(match)[1] + "=" + Redacted
	})
}

func BoundString(value string, maxBytes int) string {
	if maxBytes <= 0 || len(value) <= maxBytes {
		return value
	}
	return value[:maxBytes] + StringTruncated
}

// SanitizeValue applies the standard context-free policy to a JSON-like value.
func SanitizeValue(value any, limits Limits, depth int) any {
	if limits.MaxDepth > 0 && depth > limits.MaxDepth {
		return DepthTruncated
	}
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			out[key] = sanitizeField(key, item, limits, depth+1)
		}
		return out
	case []any:
		limit := len(typed)
		if limits.MaxArrayItems > 0 && limit > limits.MaxArrayItems {
			limit = limits.MaxArrayItems
		}
		out := make([]any, 0, limit+1)
		for _, item := range typed[:limit] {
			out = append(out, SanitizeValue(item, limits, depth+1))
		}
		if limit < len(typed) {
			out = append(out, ItemsTruncated)
		}
		return out
	case string:
		return BoundString(RedactText(typed), limits.MaxStringBytes)
	default:
		return value
	}
}

// SanitizeFieldValue applies the key-specific redaction rules to one field.
// handled reports whether the returned value is final. When false, callers
// that own domain-specific projections should continue into value with
// SanitizeValue or their own traversal.
func SanitizeFieldValue(key string, value any, limits Limits, depth int) (result any, handled bool) {
	if limits.MaxDepth > 0 && depth > limits.MaxDepth {
		return DepthTruncated, true
	}
	if SensitiveKey(key) {
		if _, isBool := value.(bool); !isBool {
			return Redacted, true
		}
	}
	name := NormalizeKey(key)
	switch name {
	case "arguments", "query", "querycontains":
		return sanitizeQuery(value, limits, depth), true
	}
	if isURLKey(name) {
		if text, ok := value.(string); ok {
			return BoundString(RedactURL(text), limits.MaxStringBytes), true
		}
	}
	return value, false
}

// sanitizeField applies field-level redaction policy to a value at depth.
// Boolean flags under sensitive names remain visible because they carry no
// secret value and are useful diagnostics.
func sanitizeField(key string, value any, limits Limits, depth int) any {
	if result, handled := SanitizeFieldValue(key, value, limits, depth); handled {
		return result
	}
	return SanitizeValue(value, limits, depth)
}

// sanitizeQuery applies query-parameter key detection throughout a query map.
func sanitizeQuery(value any, limits Limits, depth int) any {
	if limits.MaxDepth > 0 && depth > limits.MaxDepth {
		return DepthTruncated
	}
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			if SensitiveQueryKey(key) {
				out[key] = Redacted
				continue
			}
			out[key] = sanitizeQuery(item, limits, depth+1)
		}
		return out
	case []any:
		limit := len(typed)
		if limits.MaxArrayItems > 0 && limit > limits.MaxArrayItems {
			limit = limits.MaxArrayItems
		}
		out := make([]any, 0, limit+1)
		for _, item := range typed[:limit] {
			out = append(out, sanitizeQuery(item, limits, depth+1))
		}
		if limit < len(typed) {
			out = append(out, ItemsTruncated)
		}
		return out
	case string:
		return BoundString(RedactText(typed), limits.MaxStringBytes)
	default:
		return typed
	}
}
