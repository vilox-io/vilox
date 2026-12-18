package redact

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestSensitiveKeyAndQueryKey(t *testing.T) {
	sensitive := []string{"authorization", "access_token", "password", "x-auth", "clientSecret", "auth", "密码", "验证码"}
	for _, key := range sensitive {
		if !SensitiveKey(key) {
			t.Errorf("SensitiveKey(%q) = false, want true", key)
		}
	}
	for _, key := range []string{"inputTokens", "output_tokens", "apiKeySet", "apiKeyEnv", "visible", "orderStatus"} {
		if SensitiveKey(key) {
			t.Errorf("SensitiveKey(%q) = true, want false", key)
		}
	}
	for _, key := range []string{"key", "auth", "sig", "session", "sessionId", "sid", "accessKeyId", "token"} {
		if !SensitiveQueryKey(key) {
			t.Errorf("SensitiveQueryKey(%q) = false, want true", key)
		}
	}
	for _, key := range []string{"page", "view", "inputTokens"} {
		if SensitiveQueryKey(key) {
			t.Errorf("SensitiveQueryKey(%q) = true, want false", key)
		}
	}
}

func TestRedactTextAndURLPreserveDiagnostics(t *testing.T) {
	input := "Authorization: Bearer secret-a, cookie: sid=secret-b; theme=dark, " +
		"call https://alice:" + "url-pass" + "@api.example.com/v1/orders?token=qval&page=2"
	got := RedactText(input)
	for _, secret := range []string{"secret-a", "secret-b", "alice", "url-pass", "qval"} {
		if strings.Contains(got, secret) {
			t.Errorf("redacted text still contains %q: %s", secret, got)
		}
	}
	if !strings.Contains(got, "https://api.example.com/v1/orders?token=[redacted]&page=2") {
		t.Fatalf("safe URL diagnostics were not preserved: %s", got)
	}
	if again := RedactText(got); again != got {
		t.Fatalf("redaction is not idempotent:\nfirst:  %s\nsecond: %s", got, again)
	}
}

func TestSanitizeURL(t *testing.T) {
	raw := "https://alice:" + "url-pass" + "@api.example.com/v1/items?%74oken=query-value&filter=Bearer%20inline-value&page=2#frag-value"
	clean, host, path := SanitizeURL(raw, false)
	if host != "api.example.com" || path != "/v1/items" {
		t.Fatalf("diagnostic URL parts changed: host=%q path=%q", host, path)
	}
	for _, secret := range []string{"alice", "url-pass", "query-value", "inline-value", "frag-value"} {
		if strings.Contains(clean, secret) {
			t.Errorf("sanitized URL still contains %q: %s", secret, clean)
		}
	}
	if !strings.Contains(clean, "%74oken="+Redacted) || !strings.Contains(clean, "page=2") {
		t.Fatalf("safe query diagnostics were lost: %s", clean)
	}
	withoutQuery, _, _ := SanitizeURL(raw, true)
	if strings.Contains(withoutQuery, "?") || strings.Contains(withoutQuery, "#") {
		t.Fatalf("dropQuery kept query or fragment: %s", withoutQuery)
	}
	benign := "https://example.com/a%2Fb?page=2&view=full"
	if clean, host, path := SanitizeURL(benign, false); clean != benign ||
		host != "example.com" || path != "/a%2Fb" {
		t.Fatalf("benign encoded URL changed: clean=%q host=%q path=%q", clean, host, path)
	}
	invalid, host, path := SanitizeURL("https://[bad/path?token=invalid-value#fragment", false)
	if host != "" || path != "" || strings.Contains(invalid, "invalid-value") || strings.Contains(invalid, "#") {
		t.Fatalf("invalid URL was not safely stripped: %q host=%q path=%q", invalid, host, path)
	}
}

func TestSanitizeValueRedactsStructuresAndBounds(t *testing.T) {
	input := map[string]any{
		"headers": map[string]any{
			"Authorization": "Bearer secret-header",
			"Content-Type":  "application/json",
		},
		"query": map[string]any{
			"token":  "secret-query",
			"page":   "2",
			"nested": map[string]any{"key": "secret-nested-key", "visible": "ready"},
		},
		"url":           "https://api.example.com/result?token=secret-url&kind=ok",
		"inputTokens":   123,
		"apiKeySet":     true,
		"passwordIsSet": true,
		"password":      "secret-password",
		"note":          "Bearer secret-text",
		"items":         []any{"one", "two", "three"},
	}
	limits := Limits{MaxDepth: 8, MaxArrayItems: 2}
	sanitized := SanitizeValue(input, limits, 0)
	root, ok := sanitized.(map[string]any)
	if !ok {
		t.Fatalf("sanitized root type %T", sanitized)
	}
	headers := root["headers"].(map[string]any)
	if headers["Authorization"] != Redacted || headers["Content-Type"] != "application/json" {
		t.Fatalf("header redaction changed: %#v", headers)
	}
	query := root["query"].(map[string]any)
	if query["token"] != Redacted || query["page"] != "2" {
		t.Fatalf("query redaction changed: %#v", query)
	}
	nested := query["nested"].(map[string]any)
	if nested["key"] != Redacted || nested["visible"] != "ready" {
		t.Fatalf("nested query redaction changed: %#v", nested)
	}
	if root["url"] != "https://api.example.com/result?token="+Redacted+"&kind=ok" {
		t.Fatalf("URL field was not redacted safely: %#v", root["url"])
	}
	if root["inputTokens"] != 123 || root["apiKeySet"] != true || root["passwordIsSet"] != true {
		t.Fatalf("diagnostic scalar fields changed: %#v", root)
	}
	if root["password"] != Redacted {
		t.Fatalf("password was not redacted: %#v", root["password"])
	}
	if root["note"] != "Bearer "+Redacted {
		t.Fatalf("credential text was not redacted: %#v", root["note"])
	}
	items := root["items"].([]any)
	if len(items) != 3 || items[0] != "one" || items[1] != "two" || items[2] != ItemsTruncated {
		t.Fatalf("array bound changed: %#v", items)
	}
	raw, err := json.Marshal(sanitized)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"secret-header", "secret-query", "secret-nested-key", "secret-url", "secret-password", "secret-text"} {
		if bytes.Contains(raw, []byte(secret)) {
			t.Errorf("sanitized structure still contains %q: %s", secret, raw)
		}
	}
}

func TestSanitizeValueStringByteLimit(t *testing.T) {
	sanitized := SanitizeValue(map[string]any{
		"note": "Bearer secret-text",
		"long": "abcdefghij",
	}, Limits{MaxStringBytes: 4}, 0).(map[string]any)
	if sanitized["note"] != "Bear"+StringTruncated || sanitized["long"] != "abcd"+StringTruncated {
		t.Fatalf("string bound changed: %#v", sanitized)
	}
}

func TestSanitizeValueDepthLimit(t *testing.T) {
	input := map[string]any{"a": map[string]any{"b": map[string]any{"c": "value"}}}
	sanitized := SanitizeValue(input, Limits{MaxDepth: 2}, 0).(map[string]any)
	a := sanitized["a"].(map[string]any)
	b := a["b"].(map[string]any)
	if b["c"] != DepthTruncated {
		t.Fatalf("depth limit was not enforced: %#v", sanitized)
	}
}

func TestSensitiveValueDetectsProtectedAndSecrets(t *testing.T) {
	if !SensitiveValue(map[string]any{"inputProtection": "protected"}, SensitiveKey) {
		t.Fatal("protected marker was not detected")
	}
	if !SensitiveValue(map[string]any{"nested": []any{"Bearer secret"}}, SensitiveKey) {
		t.Fatal("nested credential text was not detected")
	}
	if !SensitiveValue(map[string]any{"key": "x"}, SensitiveQueryKey) {
		t.Fatal("query key was not detected as sensitive")
	}
	if SensitiveValue(map[string]any{"text": "Welcome", "inputTokens": 12}, SensitiveKey) {
		t.Fatal("safe diagnostic fields were marked sensitive")
	}
}
