package evidence

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/vilox-io/vilox/engine/internal/errs"
	statestore "github.com/vilox-io/vilox/engine/internal/store"
)

func newEvidenceTestStore(t *testing.T) (*Store, *statestore.Store) {
	t.Helper()
	db, err := statestore.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open state store: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	result, err := New(db)
	if err != nil {
		t.Fatalf("open evidence store: %v", err)
	}
	return result, db
}

func evidenceTestURL(host, path, user, credential, queryKey, queryValue, extra string) string {
	raw := "https://"
	if user != "" {
		raw += user + ":" + credential + "@"
	}
	raw += host + path
	if queryKey != "" {
		raw += "?" + queryKey + "=" + queryValue
		if extra != "" {
			raw += "&" + extra
		}
	} else if extra != "" {
		raw += "?" + extra
	}
	return raw
}

func TestReadModelOwnedRedactsTreeAndKeepsRawMetadata(t *testing.T) {
	ctx := context.Background()
	store, _ := newEvidenceTestStore(t)
	visibleCredentialText := "Authorization: Bearer " + "u208" + " and password=" + "u209"
	treeURL := evidenceTestURL("example.com", "/path", "alice", "u771", "token", "u772", "safe=1&tab=2")
	raw, err := json.Marshal([]map[string]any{
		{
			"nodeId": "n1", "text": "Welcome", "inputProtection": "public",
			"editable": true, "enabled": true, "bounds": []int{0, 0, 100, 40},
		},
		{
			"nodeId": "n2", "text": "u201", "label": "u202", "hint": "u203",
			"placeholder": "u204", "inputProtection": "protected", "editable": true,
			"children": []map[string]any{{"nodeId": "n2c", "text": "u205"}},
		},
		{"nodeId": "n3", "text": "u206", "inputProtection": "unknown", "editable": true},
		{"nodeId": "n4", "text": "u207", "editable": true},
		{"nodeId": "n5", "text": visibleCredentialText},
		{"nodeId": "n6", "text": treeURL},
		{"nodeId": "n7", "text": "u210", "protected": true},
	})
	if err != nil {
		t.Fatal(err)
	}
	item, err := store.Put(ctx, "workspace-a", "tree", raw)
	if err != nil {
		t.Fatal(err)
	}
	stored, storedItem, err := store.ReadOwned(ctx, item.EvidenceID, "workspace-a")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(stored, raw) || storedItem != item {
		t.Fatal("ReadOwned must return the original evidence and metadata")
	}

	sanitized, modelItem, err := store.ReadModelOwned(ctx, item.EvidenceID, "workspace-a")
	if err != nil {
		t.Fatal(err)
	}
	if modelItem != item {
		t.Fatalf("model evidence metadata changed: got %#v want %#v", modelItem, item)
	}
	for _, value := range []string{
		"u201", "u202", "u203", "u204", "u205", "u206", "u207",
		"u208", "u209", "u210", "alice", "u771", "u772",
	} {
		if bytes.Contains(sanitized, []byte(value)) {
			t.Errorf("model tree still contains %q: %s", value, sanitized)
		}
	}
	var nodes []map[string]any
	if err := json.Unmarshal(sanitized, &nodes); err != nil {
		t.Fatalf("sanitized tree is not JSON: %v\n%s", err, sanitized)
	}
	byID := map[string]map[string]any{}
	for _, node := range nodes {
		id, _ := node["nodeId"].(string)
		byID[id] = node
	}
	if byID["n1"]["text"] != "Welcome" {
		t.Fatalf("public diagnostic text was removed: %#v", byID["n1"])
	}
	for _, id := range []string{"n2", "n3", "n4", "n7"} {
		for _, field := range []string{"text", "label", "hint", "placeholder", "children"} {
			if _, present := byID[id][field]; present {
				t.Errorf("protected node %s still exposes %s: %#v", id, field, byID[id])
			}
		}
	}
	if byID["n2"]["nodeId"] != "n2" {
		t.Fatal("protected node identity must remain for local diagnosis")
	}
	if text, _ := byID["n5"]["text"].(string); text != "Authorization=[redacted]" {
		t.Fatalf("visible credential text was not redacted: %q", text)
	}
	if text, _ := byID["n6"]["text"].(string); text != "https://example.com/path?token=[redacted]&safe=1&tab=2" {
		t.Fatalf("URL diagnostics changed: %q", text)
	}

	again, err := SanitizeModelPayload("tree", sanitized)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(again, sanitized) {
		t.Fatalf("tree sanitization is not idempotent:\nfirst:  %s\nsecond: %s", sanitized, again)
	}
}

func TestReadModelOwnedDeniesBodyAndUnknownKinds(t *testing.T) {
	ctx := context.Background()
	store, _ := newEvidenceTestStore(t)
	cases := []struct {
		kind string
		code string
	}{
		{"request_body", "MODEL_EVIDENCE_POLICY_DENIED"},
		{"response_body", "MODEL_EVIDENCE_POLICY_DENIED"},
		{"dom_snapshot", "MODEL_EVIDENCE_KIND_DENIED"},
		{"document", "MODEL_EVIDENCE_KIND_DENIED"},
	}
	for _, tc := range cases {
		t.Run(tc.kind, func(t *testing.T) {
			item, err := store.Put(ctx, "workspace-a", tc.kind, []byte(`{"value":"u301"}`))
			if err != nil {
				t.Fatal(err)
			}
			_, _, err = store.ReadModelOwned(ctx, item.EvidenceID, "workspace-a")
			if !errs.HasCode(err, tc.code) {
				t.Fatalf("got error %v, want code %s", err, tc.code)
			}
		})
	}
}

func TestReadModelOwnedSanitizesNetworkFlow(t *testing.T) {
	ctx := context.Background()
	store, _ := newEvidenceTestStore(t)
	encodedBody := base64.StdEncoding.EncodeToString([]byte("u786-body"))
	networkURL := evidenceTestURL("api.example.com", "/v1/orders", "alice", "u781", "token", "u782", "page=2&view=full")
	captured := map[string]any{
		"flow": map[string]any{
			"flowId": "flow-1", "method": "POST", "url": networkURL,
			"status": 201, "lifecycle": "closed", "incomplete": false, "truncated": false,
			"error": "Authorization: Bearer " + "u783",
		},
		"headers": map[string]any{
			"Authorization": []string{"Bearer " + "u784"},
			"X-Request-Id":  []string{"req-1"},
		},
		"query":        map[string]any{"token": []string{"u785"}, "view": []string{"full"}},
		"bodyBase64":   encodedBody,
		"decoded":      map[string]any{"password": "u787", "orderId": "o-1"},
		"evidenceRefs": []string{"ev_child"},
	}
	body, _ := json.Marshal(captured)
	item, err := store.Put(ctx, "workspace-a", "network_flow", body)
	if err != nil {
		t.Fatal(err)
	}
	sanitized, _, err := store.ReadModelOwned(ctx, item.EvidenceID, "workspace-a")
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{
		"u781", "u782", "u783", "u784", "u785",
		"u786-body", encodedBody, "u787", "bodyBase64", `"decoded"`,
	} {
		if bytes.Contains(sanitized, []byte(value)) {
			t.Errorf("model network evidence still contains %q: %s", value, sanitized)
		}
	}
	var projected map[string]any
	if err := json.Unmarshal(sanitized, &projected); err != nil {
		t.Fatalf("projected network evidence is not JSON: %v\n%s", err, sanitized)
	}
	if projected["headerCount"] != float64(2) || projected["queryCount"] != float64(2) || projected["hasBody"] != true {
		t.Fatalf("captured request diagnostic counts are wrong: %#v", projected)
	}
	for _, omitted := range []string{"headers", "query", "bodyBase64", "decoded"} {
		if _, present := projected[omitted]; present {
			t.Fatalf("captured request still contains %s: %#v", omitted, projected)
		}
	}
	flow, _ := projected["flow"].(map[string]any)
	if flow["flowId"] != "flow-1" || flow["method"] != "POST" || flow["status"] != float64(201) ||
		flow["host"] != "api.example.com" || flow["path"] != "/v1/orders" {
		t.Fatalf("flow diagnostics were lost: %#v", flow)
	}
	if text, _ := flow["url"].(string); text != "https://api.example.com/v1/orders?token=[redacted]&page=2&view=full" {
		t.Fatalf("flow URL was not safely projected: %q", text)
	}
	if text, _ := flow["error"].(string); text != "Authorization=[redacted]" {
		t.Fatalf("flow error was not safely redacted: %q", text)
	}

	fieldsBody := []byte(`{
		"flowId":"flow-2","part":"request","readAt":"2026-12-18T00:00:00Z",
		"evidenceRefs":["ev_n"],
		"values":{"/field":{"present":true,"json":"\"u788\""}}
	}`)
	fieldItem, err := store.Put(ctx, "workspace-a", "network_flow", fieldsBody)
	if err != nil {
		t.Fatal(err)
	}
	fieldSanitized, _, err := store.ReadModelOwned(ctx, fieldItem.EvidenceID, "workspace-a")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(fieldSanitized, []byte("u788")) || bytes.Contains(fieldSanitized, []byte(`"values"`)) {
		t.Fatalf("network field values leaked content: %s", fieldSanitized)
	}
	var fieldFacts map[string]any
	if err := json.Unmarshal(fieldSanitized, &fieldFacts); err != nil {
		t.Fatal(err)
	}
	if fieldFacts["flowId"] != "flow-2" || fieldFacts["part"] != "request" || fieldFacts["fieldCount"] != float64(1) {
		t.Fatalf("network field diagnostics were lost: %#v", fieldFacts)
	}

	flowListURL := evidenceTestURL("api.example.com", "/items", "", "", "key", "u791", "page=2")
	flowsBody, _ := json.Marshal([]map[string]any{{
		"flowId": "flow-3", "method": "GET", "url": flowListURL,
		"status": 200, "lifecycle": "closed", "incomplete": false, "truncated": false,
		"error": "Authorization: Bearer " + "u792",
	}})
	flowsItem, err := store.Put(ctx, "workspace-a", "network_flow", flowsBody)
	if err != nil {
		t.Fatal(err)
	}
	flowsSanitized, _, err := store.ReadModelOwned(ctx, flowsItem.EvidenceID, "workspace-a")
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"u791", "u792"} {
		if bytes.Contains(flowsSanitized, []byte(value)) {
			t.Errorf("network flow list leaked %q: %s", value, flowsSanitized)
		}
	}
	var flows []map[string]any
	if err := json.Unmarshal(flowsSanitized, &flows); err != nil {
		t.Fatal(err)
	}
	if len(flows) != 1 || flows[0]["host"] != "api.example.com" || flows[0]["path"] != "/items" ||
		flows[0]["url"] != "https://api.example.com/items?key=[redacted]&page=2" {
		t.Fatalf("safe flow URL diagnostics were lost: %#v", flows)
	}
	again, _, err := store.ReadModelOwned(ctx, flowsItem.EvidenceID, "workspace-a")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(again, flowsSanitized) {
		t.Fatalf("network flow sanitization is not idempotent:\nfirst:  %s\nsecond: %s", flowsSanitized, again)
	}

	invalid, err := store.Put(ctx, "workspace-a", "network_flow", []byte(`{"flowId":`))
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = store.ReadModelOwned(ctx, invalid.EvidenceID, "workspace-a")
	if !errs.HasCode(err, "MODEL_EVIDENCE_INVALID") {
		t.Fatalf("malformed network evidence returned %v, want MODEL_EVIDENCE_INVALID", err)
	}
}

func TestReadModelOwnedSanitizesBackendAndPlainText(t *testing.T) {
	ctx := context.Background()
	store, _ := newEvidenceTestStore(t)
	encodedBody := base64.StdEncoding.EncodeToString([]byte("u808-body"))
	backendURL := evidenceTestURL("api.example.com", "/result", "alice", "u805", "token", "u806", "kind=ok&safe=1")
	body, _ := json.Marshal(map[string]any{
		"status":             200,
		"message":            "Authorization: Bearer " + "u801",
		"access_token":       "u802",
		"nested":             map[string]any{"password": "u803", "visible": "ready"},
		"headers":            map[string]any{"Authorization": "Bearer " + "u804", "Content-Type": "application/json"},
		"url":                backendURL,
		"request_body":       "u807",
		"body":               "u809-raw-body",
		"rawBody":            "u810-raw-body",
		"responseBodyBase64": encodedBody,
		"inputTokens":        123,
		"apiKeySet":          true,
	})
	item, err := store.Put(ctx, "workspace-a", "backend_response", body)
	if err != nil {
		t.Fatal(err)
	}
	sanitized, _, err := store.ReadModelOwned(ctx, item.EvidenceID, "workspace-a")
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{
		"u801", "u802", "u803", "u804", "u805", "u806", "u807", "u808-body", "u809-raw-body", "u810-raw-body", encodedBody,
	} {
		if bytes.Contains(sanitized, []byte(value)) {
			t.Errorf("model backend evidence still contains %q: %s", value, sanitized)
		}
	}
	var decoded map[string]any
	if err := json.Unmarshal(sanitized, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["status"] != float64(200) || decoded["inputTokens"] != float64(123) || decoded["apiKeySet"] != true {
		t.Fatalf("safe diagnostic fields changed: %#v", decoded)
	}
	if decoded["request_body"] != "[omitted]" || decoded["body"] != "[omitted]" ||
		decoded["rawBody"] != "[omitted]" || decoded["responseBodyBase64"] != "[omitted]" {
		t.Fatalf("request/response body fields were not omitted: %#v", decoded)
	}
	headers, _ := decoded["headers"].(map[string]any)
	if headers["Content-Type"] != "application/json" || headers["Authorization"] != "[redacted]" {
		t.Fatalf("header redaction is wrong: %#v", headers)
	}
	if decoded["url"] != "https://api.example.com/result?token=[redacted]&kind=ok&safe=1" {
		t.Fatalf("backend URL diagnostics were lost: %#v", decoded["url"])
	}

	plainURL := evidenceTestURL("api.example.com", "/x", "alice", "u813", "token", "u814", "kind=ok")
	plainBody := []byte("failed with Bearer " + "u811" + " and password=" + "u812" + " at " + plainURL)
	plainItem, err := store.Put(ctx, "workspace-a", "backend_response", plainBody)
	if err != nil {
		t.Fatal(err)
	}
	plainSanitized, _, err := store.ReadModelOwned(ctx, plainItem.EvidenceID, "workspace-a")
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"u811", "u812", "u813", "u814"} {
		if bytes.Contains(plainSanitized, []byte(value)) {
			t.Errorf("plain backend response leaked %q: %s", value, plainSanitized)
		}
	}
	if !bytes.Contains(plainSanitized, []byte("https://api.example.com/x?token=[redacted]&kind=ok")) {
		t.Fatalf("plain backend diagnostic URL lost: %s", plainSanitized)
	}
}

func TestReadModelOwnedScreenshotOwnershipAndInvalidTree(t *testing.T) {
	ctx := context.Background()
	store, db := newEvidenceTestStore(t)
	image := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0x01, 0x02}
	imageItem, err := store.Put(ctx, "workspace-a", "screenshot", image)
	if err != nil {
		t.Fatal(err)
	}
	got, gotItem, err := store.ReadModelOwned(ctx, imageItem.EvidenceID, "workspace-a")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, image) || gotItem != imageItem {
		t.Fatal("screenshot bytes or metadata changed during model read")
	}
	if _, _, err := store.ReadModelOwned(ctx, imageItem.EvidenceID, "workspace-b"); !errs.HasCode(err, "EVIDENCE_NOT_FOUND") {
		t.Fatalf("cross-workspace read returned %v", err)
	}
	invalid, err := store.Put(ctx, "workspace-a", "tree", []byte(`[{"nodeId":"bad"`))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.ReadModelOwned(ctx, invalid.EvidenceID, "workspace-a"); !errs.HasCode(err, "MODEL_EVIDENCE_INVALID") {
		t.Fatalf("invalid tree returned %v", err)
	}
	entries, err := os.ReadDir(filepath.Join(db.Root, "evidence"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("model reads must not rewrite raw evidence files, entries=%d", len(entries))
	}
}

func TestReadModelOwnedSanitizesFlowPayloadFields(t *testing.T) {
	ctx := context.Background()
	store, _ := newEvidenceTestStore(t)
	flowURL := evidenceTestURL("api.example.com", "/v1/orders", "alice", "u910", "token", "u911", "page=2&view=full")
	encodedBody := base64.StdEncoding.EncodeToString([]byte("u919-encoded-body"))
	raw, err := json.Marshal(map[string]any{
		"flowId":               "flow-4",
		"seq":                  4,
		"deviceId":             "device-4",
		"sourceLevel":          "decrypted",
		"method":               "POST",
		"url":                  flowURL,
		"status":               202,
		"protocol":             "http/1.1",
		"at":                   "2026-12-18T00:00:00Z",
		"durationMs":           42,
		"requestHeaders":       map[string]any{"Authorization": "Bearer " + "u912", "X-Request-Id": "req-4"},
		"responseHeaders":      map[string]any{"Set-Cookie": "session=u913", "Content-Type": "application/json"},
		"responseTrailers":     map[string]any{"Grpc-Status": "0", "X-Trailer": "u914"},
		"requestTrailers":      map[string]any{"X-Request-Trailer": "u915"},
		"requestBody":          "u916-request-body",
		"responseBody":         "u917-response-body",
		"originalResponseBody": "u918-original-response-body",
		"raw":                  "u920-raw",
		"rawBody":              "u921-raw-body",
		"rawRequest":           "u922-raw-request",
		"rawResponse":          "u923-raw-response",
		"rawResponseBody":      "u924-raw-response-body",
		"originalRequestBody":  "u925-original-request-body",
		"requestPayload":       "u926-request-payload",
		"responsePayload":      "u927-response-payload",
		"requestContent":       "u928-request-content",
		"responseContent":      "u929-response-content",
		"decodedBody":          "u930-decoded-body",
		"bodyBase64":           encodedBody,
		"payloads":             map[string]any{"flow-4:request": "u931-payload"},
		"sections":             []any{map[string]any{"id": "request", "data": map[string]any{"body": "u932-section"}}},
		"requestBodyBase64":    true,
		"responseBodyBase64":   true,
		"requestDecoded":       true,
		"responseDecoded":      true,
		"truncated":            true,
		"incomplete":           false,
		"mock":                 true,
		"patched":              false,
		"ruleId":               "rule-4",
		"grpc":                 true,
		"error":                "Authorization: Bearer " + "u933",
		"decodeError":          "Authorization: Bearer " + "u934",
	})
	if err != nil {
		t.Fatal(err)
	}
	item, err := store.Put(ctx, "workspace-a", "network_flow", raw)
	if err != nil {
		t.Fatal(err)
	}
	stored, storedItem, err := store.ReadOwned(ctx, item.EvidenceID, "workspace-a")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(stored, raw) || storedItem != item {
		t.Fatal("ReadOwned must return the original network flow evidence and metadata")
	}
	sanitized, modelItem, err := store.ReadModelOwned(ctx, item.EvidenceID, "workspace-a")
	if err != nil {
		t.Fatal(err)
	}
	if modelItem != item {
		t.Fatalf("model flow metadata changed: got %#v want %#v", modelItem, item)
	}
	for _, secret := range []string{
		"u910", "alice", "u911", "u912", "u913", "u914", "u915", "req-4",
		"u916-request-body", "u917-response-body", "u918-original-response-body",
		"u919-encoded-body", encodedBody,
		"u920-raw", "u921-raw-body", "u922-raw-request", "u923-raw-response",
		"u924-raw-response-body", "u925-original-request-body",
		"u926-request-payload", "u927-response-payload", "u928-request-content", "u929-response-content",
		"u930-decoded-body", "u931-payload", "u932-section", "u933", "u934",
	} {
		if bytes.Contains(sanitized, []byte(secret)) {
			t.Errorf("model flow evidence still contains %q: %s", secret, sanitized)
		}
	}
	var projected map[string]any
	if err := json.Unmarshal(sanitized, &projected); err != nil {
		t.Fatalf("projected flow evidence is not JSON: %v\n%s", err, sanitized)
	}
	for _, key := range []string{
		"requestHeaders", "responseHeaders", "responseTrailers", "requestTrailers",
		"requestBody", "responseBody", "originalResponseBody", "raw", "rawBody",
		"rawRequest", "rawResponse", "rawResponseBody", "originalRequestBody",
		"requestPayload", "responsePayload", "requestContent", "responseContent",
		"decodedBody", "bodyBase64", "payloads", "sections",
	} {
		if _, present := projected[key]; present {
			t.Errorf("model flow evidence still exposes %s: %#v", key, projected)
		}
	}
	if projected["flowId"] != "flow-4" || projected["seq"] != float64(4) ||
		projected["deviceId"] != "device-4" || projected["sourceLevel"] != "decrypted" ||
		projected["method"] != "POST" || projected["status"] != float64(202) ||
		projected["protocol"] != "http/1.1" || projected["at"] != "2026-12-18T00:00:00Z" ||
		projected["durationMs"] != float64(42) || projected["ruleId"] != "rule-4" {
		t.Fatalf("flow diagnostics changed: %#v", projected)
	}
	for _, flag := range []string{"requestBodyBase64", "responseBodyBase64", "requestDecoded", "responseDecoded", "truncated", "mock", "grpc"} {
		if projected[flag] != true {
			t.Errorf("flow diagnostic %s changed: %#v", flag, projected[flag])
		}
	}
	for _, flag := range []string{"incomplete", "patched"} {
		if projected[flag] != false {
			t.Errorf("flow diagnostic %s changed: %#v", flag, projected[flag])
		}
	}
	if projected["headerCount"] != float64(4) || projected["sectionCount"] != float64(1) || projected["hasBody"] != true {
		t.Fatalf("flow diagnostic counts changed: %#v", projected)
	}
	if projected["url"] != "https://api.example.com/v1/orders?token=[redacted]&page=2&view=full" ||
		projected["host"] != "api.example.com" || projected["path"] != "/v1/orders" {
		t.Fatalf("flow URL diagnostics changed: %#v", projected)
	}
	if projected["error"] != "Authorization=[redacted]" || projected["decodeError"] != "Authorization=[redacted]" {
		t.Fatalf("flow error diagnostics changed: %#v", projected)
	}
	again, err := SanitizeModelPayload("network_flow", sanitized)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(again, sanitized) {
		t.Fatalf("flow sanitization is not idempotent:\nfirst:  %s\nsecond: %s", sanitized, again)
	}
	reread, _, err := store.ReadModelOwned(ctx, item.EvidenceID, "workspace-a")
	if err != nil || !bytes.Equal(reread, sanitized) {
		t.Fatalf("repeated model read changed: %v\n%s", err, reread)
	}
	stored, storedItem, err = store.ReadOwned(ctx, item.EvidenceID, "workspace-a")
	if err != nil || !bytes.Equal(stored, raw) || storedItem != item {
		t.Fatalf("model reads changed raw evidence: %v", err)
	}
}
