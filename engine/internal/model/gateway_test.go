package model

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/errs"
	"github.com/vilox-io/vilox/engine/internal/evidence"
	"github.com/vilox-io/vilox/engine/internal/store"
)

const modelGatewayTestWorkspace = "workspace_model_gateway_test"

type modelGatewayFixture struct {
	db        *store.Store
	ev        *evidence.Store
	gateway   *Gateway
	workspace string
}

func newModelGatewayFixture(t *testing.T) *modelGatewayFixture {
	t.Helper()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open state store: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatalf("open evidence store: %v", err)
	}
	workspace := contracts.Workspace{
		WorkspaceID: modelGatewayTestWorkspace,
		Name:        "model gateway test",
		Root:        t.TempDir(),
		Apps:        map[string]string{},
		Policy:      map[string]any{},
		Evidence:    map[string]any{},
	}
	if err := db.Put(context.Background(), "workspace", workspace.WorkspaceID, workspace.WorkspaceID, workspace); err != nil {
		t.Fatalf("put workspace: %v", err)
	}
	gateway := New(db, ev)
	t.Cleanup(gateway.Close)
	return &modelGatewayFixture{db: db, ev: ev, gateway: gateway, workspace: workspace.WorkspaceID}
}

func (f *modelGatewayFixture) put(t *testing.T, kind string, body []byte) contracts.EvidenceItem {
	t.Helper()
	item, err := f.ev.Put(context.Background(), f.workspace, kind, body)
	if err != nil {
		t.Fatalf("put %s evidence: %v", kind, err)
	}
	return item
}

func (f *modelGatewayFixture) configure(t *testing.T, endpoint string) {
	t.Helper()
	_, err := f.gateway.Configure(context.Background(), f.workspace, 0, []Config{{
		WorkspaceID: f.workspace, ConnectionID: "stub", Provider: "local", Protocol: "chat-completions",
		Endpoint: endpoint, Model: "stub-model",
	}}, map[string]string{"generate": "stub", "decide": "stub", "vision": "stub"})
	if err != nil {
		t.Fatalf("configure model: %v", err)
	}
}

func (f *modelGatewayFixture) configureResponses(t *testing.T, endpoint, reasoningEffort string) {
	t.Helper()
	current, err := f.gateway.Configuration(context.Background(), f.workspace)
	if err != nil {
		t.Fatalf("read model configuration: %v", err)
	}
	_, err = f.gateway.Configure(context.Background(), f.workspace, current.Revision, []Config{{
		WorkspaceID: f.workspace, ConnectionID: "stub", Provider: "local", Protocol: "openai-responses",
		Endpoint: endpoint, Model: "stub-model", ReasoningEffort: reasoningEffort,
	}}, map[string]string{"generate": "stub", "decide": "stub", "vision": "stub"})
	if err != nil {
		t.Fatalf("configure responses model: %v", err)
	}
}

func testPNG(t *testing.T) []byte {
	t.Helper()
	imageData := image.NewRGBA(image.Rect(0, 0, 2, 2))
	imageData.Set(0, 0, color.RGBA{R: 255, A: 255})
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, imageData); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buffer.Bytes()
}

type capturedModelRequest struct {
	raw  []byte
	body map[string]any
}

type loopbackModelServer struct {
	mu       sync.Mutex
	server   *httptest.Server
	requests []capturedModelRequest
	respond  func(map[string]any) (int, string)
}

func newLoopbackModelServer(t *testing.T, respond func(map[string]any) (int, string)) *loopbackModelServer {
	t.Helper()
	result := &loopbackModelServer{respond: respond}
	result.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		result.mu.Lock()
		result.requests = append(result.requests, capturedModelRequest{raw: raw, body: body})
		result.mu.Unlock()
		status, payload := http.StatusInternalServerError, `{"error":"no response"}`
		if result.respond != nil {
			status, payload = result.respond(body)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, payload)
	}))
	t.Cleanup(result.server.Close)
	return result
}

func (s *loopbackModelServer) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.requests)
}

func (s *loopbackModelServer) last(t *testing.T) capturedModelRequest {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.requests) == 0 {
		t.Fatal("model server received no request")
	}
	return s.requests[len(s.requests)-1]
}

func chatCompletionResponse(content, finishReason string) string {
	raw, _ := json.Marshal(map[string]any{
		"model": "stub-model",
		"choices": []any{map[string]any{
			"finish_reason": finishReason,
			"message":       map[string]any{"content": content},
		}},
		"usage": map[string]any{"prompt_tokens": 3, "completion_tokens": 2},
	})
	return string(raw)
}

func openAIResponsesResponse(content string) string {
	raw, _ := json.Marshal(map[string]any{
		"model":  "stub-model",
		"status": "completed",
		"output": []any{map[string]any{
			"type": "message", "role": "assistant", "status": "completed", "phase": "final_answer",
			"content": []any{map[string]any{"type": "output_text", "text": content}},
		}},
		"usage": map[string]any{"input_tokens": 5, "output_tokens": 2},
	})
	return string(raw)
}

func jsonMap(t *testing.T, value any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("encode json: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode json: %v", err)
	}
	return out
}

func reviewDecisionResponse(decision map[string]any) string {
	raw, _ := json.Marshal(decision)
	return chatCompletionResponse(string(raw), "stop")
}

func (f *modelGatewayFixture) reviewConfig(endpoint string) Config {
	return Config{
		WorkspaceID: f.workspace, ConnectionID: "stub", Provider: "local", Protocol: "chat-completions",
		Endpoint: endpoint, Model: "stub-model",
	}
}

func testReviewSpan() *ReviewSpan {
	return &ReviewSpan{OnStart: func() error { return nil }}
}

func stringMapField(t *testing.T, value map[string]any, key string) string {
	t.Helper()
	text, ok := value[key].(string)
	if !ok {
		t.Fatalf("field %q is %T, want string", key, value[key])
	}
	return text
}

func reviewPromptEntries(t *testing.T, body map[string]any) []map[string]any {
	t.Helper()
	messages, ok := body["messages"].([]any)
	if !ok || len(messages) < 2 {
		t.Fatalf("chat request missing messages: %#v", body)
	}
	user, ok := messages[1].(map[string]any)
	if !ok {
		t.Fatalf("user message has type %T", messages[1])
	}
	parts, ok := user["content"].([]any)
	if !ok || len(parts) == 0 {
		t.Fatalf("user message missing content parts: %#v", user)
	}
	first, ok := parts[0].(map[string]any)
	if !ok {
		t.Fatalf("first user part has type %T", parts[0])
	}
	prompt := stringMapField(t, first, "text")
	var entries []map[string]any
	if err := json.Unmarshal([]byte(prompt), &entries); err != nil {
		t.Fatalf("decode review prompt: %v\n%s", err, prompt)
	}
	return entries
}

func reviewSystemPrompt(t *testing.T, body map[string]any) string {
	t.Helper()
	messages, ok := body["messages"].([]any)
	if !ok || len(messages) < 1 {
		t.Fatalf("chat request missing system message: %#v", body)
	}
	system, ok := messages[0].(map[string]any)
	if !ok {
		t.Fatalf("system message has type %T", messages[0])
	}
	return stringMapField(t, system, "content")
}

type staticEvidenceReader struct {
	body []byte
	item contracts.EvidenceItem
	err  error
}

func (r staticEvidenceReader) ReadModelOwned(context.Context, string, string) ([]byte, contracts.EvidenceItem, error) {
	return r.body, r.item, r.err
}

func TestReviewRejectsUnsafeEvidenceBeforeCallingModel(t *testing.T) {
	fixture := newModelGatewayFixture(t)
	ctx := context.Background()
	requestBody, err := fixture.ev.Put(ctx, fixture.workspace, "request_body", []byte("u301-body"))
	if err != nil {
		t.Fatal(err)
	}
	responseBody, err := fixture.ev.Put(ctx, fixture.workspace, "response_body", []byte("u302-body"))
	if err != nil {
		t.Fatal(err)
	}
	unknown, err := fixture.ev.Put(ctx, fixture.workspace, "document", []byte(`{"value":"u303"}`))
	if err != nil {
		t.Fatal(err)
	}
	invalidTree, err := fixture.ev.Put(ctx, fixture.workspace, "tree", []byte(`[{"nodeId":`))
	if err != nil {
		t.Fatal(err)
	}
	server := newLoopbackModelServer(t, func(map[string]any) (int, string) {
		return 200, reviewDecisionResponse(map[string]any{"status": "unverified"})
	})

	connection := Config{
		WorkspaceID: fixture.workspace, ConnectionID: "stub", Provider: "local", Protocol: "chat-completions",
		Endpoint: server.server.URL, Model: "stub-model",
	}
	cases := []struct {
		name string
		gate *Gateway
		refs []ReviewReference
		code string
	}{
		{name: "request body policy", gate: fixture.gateway, refs: []ReviewReference{{Role: "current", EvidenceID: requestBody.EvidenceID}}, code: "MODEL_EVIDENCE_POLICY_DENIED"},
		{name: "response body policy", gate: fixture.gateway, refs: []ReviewReference{{Role: "current", EvidenceID: responseBody.EvidenceID}}, code: "MODEL_EVIDENCE_POLICY_DENIED"},
		{name: "unknown kind", gate: fixture.gateway, refs: []ReviewReference{{Role: "current", EvidenceID: unknown.EvidenceID}}, code: "MODEL_EVIDENCE_KIND_DENIED"},
		{name: "invalid tree", gate: fixture.gateway, refs: []ReviewReference{{Role: "current", EvidenceID: invalidTree.EvidenceID}}, code: "MODEL_EVIDENCE_INVALID"},
		{name: "empty refs", gate: fixture.gateway, refs: nil, code: "MODEL_EVIDENCE_EMPTY"},
		{name: "nil evidence reader", gate: New(fixture.db, nil), refs: []ReviewReference{{Role: "current", EvidenceID: "ev_missing"}}, code: "MODEL_EVIDENCE_POLICY_DENIED"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tc.gate.Review(ctx, fixture.workspace, "owner", connection, tc.refs, "goal", testReviewSpan())
			if !errs.HasCode(err, tc.code) {
				t.Fatalf("Review error = %v, want %s", err, tc.code)
			}
		})
	}
	if server.count() != 0 {
		t.Fatalf("rejected evidence still called model %d times", server.count())
	}

	readerCases := []struct {
		name   string
		reader EvidenceReader
		code   string
	}{
		{
			name:   "reader error code preserved",
			reader: staticEvidenceReader{err: errors.New("MODEL_EVIDENCE_INVALID: custom reader")},
			code:   "MODEL_EVIDENCE_INVALID",
		},
		{
			name:   "reader policy denial preserved",
			reader: staticEvidenceReader{body: []byte(`[]`), item: contracts.EvidenceItem{EvidenceID: "ev_custom", WorkspaceID: fixture.workspace, Kind: "response_body"}},
			code:   "MODEL_EVIDENCE_POLICY_DENIED",
		},
		{
			name:   "reader wrong workspace",
			reader: staticEvidenceReader{body: []byte(`[]`), item: contracts.EvidenceItem{EvidenceID: "ev_custom", WorkspaceID: "other-workspace", Kind: "tree"}},
			code:   "MODEL_EVIDENCE_POLICY_DENIED",
		},
		{
			name:   "reader wrong id",
			reader: staticEvidenceReader{body: []byte(`[]`), item: contracts.EvidenceItem{EvidenceID: "ev_other", WorkspaceID: fixture.workspace, Kind: "tree"}},
			code:   "MODEL_EVIDENCE_POLICY_DENIED",
		},
	}
	for _, tc := range readerCases {
		t.Run(tc.name, func(t *testing.T) {
			gateway := New(fixture.db, tc.reader)
			t.Cleanup(gateway.Close)
			_, err := gateway.Review(ctx, fixture.workspace, "owner", connection,
				[]ReviewReference{{Role: "current", EvidenceID: "ev_custom"}}, "goal", testReviewSpan())
			if !errs.HasCode(err, tc.code) {
				t.Fatalf("Review error = %v, want %s", err, tc.code)
			}
		})
	}
	if server.count() != 0 {
		t.Fatalf("invalid reader evidence reached model %d times", server.count())
	}
}

func TestReviewRedactsEvidenceAndPreservesRawBytes(t *testing.T) {
	fixture := newModelGatewayFixture(t)
	ctx := context.Background()
	imageBytes := testPNG(t)
	shot := fixture.put(t, "screenshot", imageBytes)

	treeRaw, err := json.Marshal([]map[string]any{
		{
			"nodeId": "n-public", "text": "Public heading", "enabled": true,
			"bounds": []int{0, 0, 200, 40}, "inputProtection": "public",
		},
		{
			"nodeId": "n-protected", "text": "u401", "label": "u402", "hint": "u403",
			"placeholder": "u404", "editable": true, "enabled": true, "inputProtection": "protected",
			"bounds":   []int{0, 40, 200, 80},
			"children": []map[string]any{{"nodeId": "n-child", "text": "u405"}},
		},
		{"nodeId": "n-unknown", "text": "u406", "editable": true, "enabled": true, "bounds": []int{0, 80, 200, 120}},
		{"nodeId": "n-credential", "text": "Authorization: Bearer u407", "enabled": true, "bounds": []int{0, 120, 200, 160}},
	})
	if err != nil {
		t.Fatal(err)
	}
	tree := fixture.put(t, "tree", treeRaw)

	encodedBody := base64.StdEncoding.EncodeToString([]byte("u412-body"))
	networkRaw, err := json.Marshal(map[string]any{
		"flow": map[string]any{
			"flowId": "flow-1", "method": "POST",
			"url":    "https://user-alpha:pass-alpha@api.example.com/v1/orders?token=query-alpha&view=full",
			"status": 201, "lifecycle": "closed", "incomplete": false, "truncated": false,
			"error": "Authorization: Bearer u414",
		},
		"headers": map[string]any{
			"Authorization": []string{"Bearer u410"},
			"X-Trace":       []string{"trace-1"},
		},
		"query":        map[string]any{"token": []string{"u411"}, "page": []string{"2"}},
		"bodyBase64":   encodedBody,
		"decoded":      map[string]any{"password": "u413", "orderId": "order-1"},
		"evidenceRefs": []string{"ev_child"},
	})
	if err != nil {
		t.Fatal(err)
	}
	network := fixture.put(t, "network_flow", networkRaw)

	backendRaw, err := json.Marshal(map[string]any{
		"status": 200, "orderStatus": "paid",
		"message":            "Authorization: Bearer u415",
		"accessToken":        "u416",
		"headers":            map[string]any{"Authorization": "Bearer u417", "Content-Type": "application/json"},
		"nested":             map[string]any{"password": "u418", "visible": "ready"},
		"request_body":       "u419",
		"responseBodyBase64": base64.StdEncoding.EncodeToString([]byte("u420")),
	})
	if err != nil {
		t.Fatal(err)
	}
	backend := fixture.put(t, "backend_response", backendRaw)

	server := newLoopbackModelServer(t, func(map[string]any) (int, string) {
		return 200, reviewDecisionResponse(map[string]any{
			"status": "pass", "publicExplanation": "matches", "evidenceRefs": []string{shot.EvidenceID},
		})
	})
	refs := []ReviewReference{
		{Role: "current", EvidenceID: shot.EvidenceID},
		{Role: "current", EvidenceID: tree.EvidenceID},
		{Role: "current", EvidenceID: network.EvidenceID},
		{Role: "current", EvidenceID: backend.EvidenceID},
	}
	decision, err := fixture.gateway.Review(ctx, fixture.workspace, "attempt-1", fixture.reviewConfig(server.server.URL), refs, "goal", testReviewSpan())
	if err != nil {
		t.Fatalf("Review: %v", err)
	}
	if decision["status"] != "pass" {
		t.Fatalf("decision status = %v, want pass", decision["status"])
	}
	if server.count() != 1 {
		t.Fatalf("model calls = %d, want 1", server.count())
	}
	request := server.last(t)
	rawRequest := string(request.raw)
	for _, secret := range []string{
		"u401", "u402", "u403", "u404", "u405", "u406", "u407", "pass-alpha", "query-alpha",
		"u410", "u411", "u412-body", encodedBody, "u413", "u414", "u415", "u416", "u417", "u418", "u419", "u420",
	} {
		if strings.Contains(rawRequest, secret) {
			t.Errorf("model request leaked %q: %s", secret, rawRequest)
		}
	}
	for _, wanted := range []string{"Public heading", "flow-1", "api.example.com", "/v1/orders", "headerCount", "hasBody", "orderStatus", "paid"} {
		if !strings.Contains(rawRequest, wanted) {
			t.Errorf("model request lost diagnostic %q: %s", wanted, rawRequest)
		}
	}

	entries := reviewPromptEntries(t, request.body)
	byRef := map[string]map[string]any{}
	for _, entry := range entries {
		if ref, ok := entry["evidenceRef"].(string); ok {
			byRef[ref] = entry
		}
	}
	treeEntry, ok := byRef[tree.EvidenceID]
	if !ok {
		t.Fatalf("tree evidence missing from prompt: %#v", byRef)
	}
	var nodes []map[string]any
	if err := json.Unmarshal([]byte(stringMapField(t, treeEntry, "text")), &nodes); err != nil {
		t.Fatalf("decode sanitized tree: %v", err)
	}
	nodeByID := map[string]map[string]any{}
	for _, node := range nodes {
		nodeByID[node["nodeId"].(string)] = node
	}
	for _, id := range []string{"n-protected", "n-unknown"} {
		node := nodeByID[id]
		if node == nil {
			t.Fatalf("protected node %s missing", id)
		}
		for _, field := range []string{"text", "label", "hint", "placeholder", "children"} {
			if _, present := node[field]; present {
				t.Errorf("protected node %s still contains %s: %#v", id, field, node)
			}
		}
	}
	if nodeByID["n-public"]["text"] != "Public heading" {
		t.Fatalf("public diagnostic text changed: %#v", nodeByID["n-public"])
	}
	if nodeByID["n-credential"]["text"] != "Authorization=[redacted]" {
		t.Fatalf("tree credential text not redacted: %#v", nodeByID["n-credential"])
	}

	networkEntry, ok := byRef[network.EvidenceID]
	if !ok {
		t.Fatalf("network evidence missing: %#v", byRef)
	}
	var projected map[string]any
	if err := json.Unmarshal([]byte(stringMapField(t, networkEntry, "text")), &projected); err != nil {
		t.Fatalf("decode sanitized network evidence: %v", err)
	}
	if projected["headerCount"] != float64(2) || projected["queryCount"] != float64(2) || projected["hasBody"] != true {
		t.Fatalf("network projection lost diagnostic counts: %#v", projected)
	}
	for _, omitted := range []string{"headers", "query", "bodyBase64", "decoded"} {
		if _, present := projected[omitted]; present {
			t.Errorf("network projection still contains %s: %#v", omitted, projected)
		}
	}
	flow := projected["flow"].(map[string]any)
	if flow["flowId"] != "flow-1" || flow["host"] != "api.example.com" || flow["path"] != "/v1/orders" {
		t.Fatalf("network projection lost flow diagnostics: %#v", flow)
	}

	backendEntry, ok := byRef[backend.EvidenceID]
	if !ok {
		t.Fatalf("backend evidence missing: %#v", byRef)
	}
	var backendProjected map[string]any
	if err := json.Unmarshal([]byte(stringMapField(t, backendEntry, "text")), &backendProjected); err != nil {
		t.Fatalf("decode sanitized backend evidence: %v", err)
	}
	if backendProjected["status"] != float64(200) || backendProjected["orderStatus"] != "paid" ||
		backendProjected["request_body"] != "[omitted]" || backendProjected["responseBodyBase64"] != "[omitted]" {
		t.Fatalf("backend projection lost safe fields: %#v", backendProjected)
	}

	for _, original := range []struct {
		item contracts.EvidenceItem
		raw  []byte
	}{
		{shot, imageBytes}, {tree, treeRaw}, {network, networkRaw}, {backend, backendRaw},
	} {
		raw, item, err := fixture.ev.ReadOwned(ctx, original.item.EvidenceID, fixture.workspace)
		if err != nil {
			t.Fatalf("read raw evidence: %v", err)
		}
		if !bytes.Equal(raw, original.raw) || item != original.item {
			t.Errorf("raw evidence or metadata changed for %s", original.item.EvidenceID)
		}
	}
}

func TestReviewSanitizesCustomReaderPayload(t *testing.T) {
	fixture := newModelGatewayFixture(t)
	treeRaw := []byte(`[{"nodeId":"n1","text":"Authorization: Bearer u421","enabled":true,"bounds":[0,0,10,10]}]`)
	item := contracts.EvidenceItem{
		EvidenceID: "ev_custom_tree", WorkspaceID: fixture.workspace, Kind: "tree",
		Hash: "original-hash", Size: "87", Availability: "available",
	}
	gateway := New(fixture.db, staticEvidenceReader{body: treeRaw, item: item})
	t.Cleanup(gateway.Close)
	server := newLoopbackModelServer(t, func(map[string]any) (int, string) {
		return 200, reviewDecisionResponse(map[string]any{
			"status": "pass", "publicExplanation": "ok", "evidenceRefs": []string{item.EvidenceID},
		})
	})
	decision, err := gateway.Review(context.Background(), fixture.workspace, "owner", fixture.reviewConfig(server.server.URL),
		[]ReviewReference{{Role: "current", EvidenceID: item.EvidenceID}}, "goal", testReviewSpan())
	if err != nil {
		t.Fatalf("Review: %v", err)
	}
	if decision["status"] != "pass" {
		t.Fatalf("decision status = %v, want pass", decision["status"])
	}
	request := server.last(t)
	if strings.Contains(string(request.raw), "u421") {
		t.Fatalf("custom reader payload bypassed gateway sanitization: %s", request.raw)
	}
	if !strings.Contains(string(request.raw), "[redacted]") {
		t.Fatalf("custom reader payload was not redacted: %s", request.raw)
	}
}

func TestReviewRequiresGroundedCitations(t *testing.T) {
	fixture := newModelGatewayFixture(t)
	shotA := fixture.put(t, "screenshot", testPNG(t))
	shotB := fixture.put(t, "screenshot", testPNG(t))
	tree := fixture.put(t, "tree", []byte(`[{"nodeId":"n1","text":"Visible","enabled":true,"bounds":[0,0,10,10]}]`))
	ctx := context.Background()

	type citationCase struct {
		name            string
		refs            []ReviewReference
		decision        map[string]any
		wantStatus      string
		wantExplanation string
	}
	passCase := func(name string, refs []ReviewReference, cited []string, status string) citationCase {
		decision := map[string]any{"status": status, "publicExplanation": "reason"}
		if cited != nil {
			decision["evidenceRefs"] = cited
		}
		return citationCase{name: name, refs: refs, decision: decision, wantStatus: status}
	}
	missingRefCase := func(name string, refs []ReviewReference, cited []string, wantExplanation string) citationCase {
		decision := map[string]any{"status": "pass", "publicExplanation": "model claimed pass"}
		if cited != nil {
			decision["evidenceRefs"] = cited
		}
		return citationCase{
			name: name, refs: refs, decision: decision, wantStatus: "unverified", wantExplanation: wantExplanation,
		}
	}
	singleShot := []ReviewReference{{Role: "current", EvidenceID: shotA.EvidenceID}}
	singleTree := []ReviewReference{{Role: "current", EvidenceID: tree.EvidenceID}}
	pair := []ReviewReference{{Role: "current", EvidenceID: shotA.EvidenceID}, {Role: "reference", EvidenceID: shotB.EvidenceID}}
	mixed := []ReviewReference{{Role: "current", EvidenceID: shotA.EvidenceID}, {Role: "current", EvidenceID: tree.EvidenceID}}
	cases := []citationCase{
		passCase("single screenshot pass cites ref", singleShot, []string{shotA.EvidenceID}, "pass"),
		passCase("single screenshot fail cites ref", singleShot, []string{shotA.EvidenceID}, "fail"),
		missingRefCase("single screenshot pass missing ref", singleShot, nil, "requires citing the supplied evidence ref"),
		missingRefCase("single screenshot pass empty refs", singleShot, []string{}, "requires citing the supplied evidence ref"),
		passCase("single screenshot unverified without refs", singleShot, nil, "unverified"),
		passCase("single tree pass cites ref", singleTree, []string{tree.EvidenceID}, "pass"),
		missingRefCase("single tree pass missing ref", singleTree, nil, "requires citing the supplied evidence ref"),
		passCase("mixed screenshot tree cites screenshot", mixed, []string{shotA.EvidenceID}, "pass"),
		missingRefCase("mixed screenshot tree cites only tree", mixed, []string{tree.EvidenceID}, "requires citing the supplied evidence ref"),
		passCase("two screenshots pass cites both", pair, []string{shotA.EvidenceID, shotB.EvidenceID}, "pass"),
		missingRefCase("two screenshots pass missing reference", pair, []string{shotA.EvidenceID}, "every required supplied evidence ref"),
		missingRefCase("two screenshots pass missing current", pair, []string{shotB.EvidenceID}, "every required supplied evidence ref"),
		passCase("two screenshots unverified without refs", pair, nil, "unverified"),
		passCase("duplicate screenshot role cites once", []ReviewReference{{Role: "current", EvidenceID: shotA.EvidenceID}, {Role: "reference", EvidenceID: shotA.EvidenceID}}, []string{shotA.EvidenceID}, "pass"),
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := newLoopbackModelServer(t, func(map[string]any) (int, string) {
				return 200, reviewDecisionResponse(tc.decision)
			})
			value, err := fixture.gateway.Review(ctx, fixture.workspace, "owner", fixture.reviewConfig(server.server.URL), tc.refs, "goal", testReviewSpan())
			if err != nil {
				t.Fatalf("Review: %v", err)
			}
			if value["status"] != tc.wantStatus {
				t.Fatalf("status = %v, want %s (value=%#v)", value["status"], tc.wantStatus, value)
			}
			if tc.wantExplanation != "" {
				explanation, _ := value["publicExplanation"].(string)
				if !strings.Contains(explanation, tc.wantExplanation) {
					t.Fatalf("publicExplanation = %q, want substring %q", explanation, tc.wantExplanation)
				}
			}
			if server.count() != 1 {
				t.Fatalf("model calls = %d, want 1", server.count())
			}
		})
	}

	errorCases := []struct {
		name     string
		decision map[string]any
		raw      string
		code     string
	}{
		{
			name:     "out of scope citation",
			decision: map[string]any{"status": "pass", "publicExplanation": "ok", "evidenceRefs": []string{"ev_outside"}},
			code:     "MODEL_EVIDENCE_REF_OUT_OF_SCOPE",
		},
		{
			name:     "out of scope citation on unverified",
			decision: map[string]any{"status": "unverified", "publicExplanation": "ok", "evidenceRefs": []string{"ev_outside"}},
			code:     "MODEL_EVIDENCE_REF_OUT_OF_SCOPE",
		},
		{
			name:     "evidenceRefs not array",
			decision: map[string]any{"status": "pass", "publicExplanation": "ok", "evidenceRefs": shotA.EvidenceID},
			code:     "MODEL_OUTPUT_INVALID",
		},
		{
			name:     "evidenceRefs non-string",
			decision: map[string]any{"status": "pass", "publicExplanation": "ok", "evidenceRefs": []any{123}},
			code:     "MODEL_OUTPUT_INVALID",
		},
		{
			name:     "evidenceRefs empty string",
			decision: map[string]any{"status": "pass", "publicExplanation": "ok", "evidenceRefs": []string{""}},
			code:     "MODEL_OUTPUT_INVALID",
		},
		{
			name:     "invalid status",
			decision: map[string]any{"status": "maybe", "publicExplanation": "ok"},
			code:     "MODEL_OUTPUT_INVALID",
		},
		{
			name: "malformed model output",
			raw:  chatCompletionResponse("not-json", "stop"),
			code: "MODEL_OUTPUT_INVALID",
		},
	}
	for _, tc := range errorCases {
		t.Run(tc.name, func(t *testing.T) {
			response := tc.raw
			if response == "" {
				response = reviewDecisionResponse(tc.decision)
			}
			server := newLoopbackModelServer(t, func(map[string]any) (int, string) { return 200, response })
			_, err := fixture.gateway.Review(ctx, fixture.workspace, "owner", fixture.reviewConfig(server.server.URL), singleShot, "goal", testReviewSpan())
			if !errs.HasCode(err, tc.code) {
				t.Fatalf("Review error = %v, want %s", err, tc.code)
			}
		})
	}
}

func TestReviewResponseErrorClassification(t *testing.T) {
	fixture := newModelGatewayFixture(t)
	shot := fixture.put(t, "screenshot", testPNG(t))
	ctx := context.Background()
	cases := []struct {
		name       string
		status     int
		payload    string
		code       string
		httpStatus int
	}{
		{name: "provider rejected", status: 503, payload: `{"error":"busy"}`, code: "MODEL_PROVIDER_REJECTED", httpStatus: 503},
		{name: "invalid envelope", status: 200, payload: `{`, code: "MODEL_RESPONSE_INVALID"},
		{name: "incomplete response", status: 200, payload: chatCompletionResponse("{}", "length"), code: "MODEL_RESPONSE_INCOMPLETE"},
		{name: "filtered response", status: 200, payload: chatCompletionResponse("{}", "content_filter"), code: "MODEL_RESPONSE_REFUSED"},
		{
			name:   "refusal field",
			status: 200,
			payload: func() string {
				raw, _ := json.Marshal(map[string]any{
					"model": "stub-model",
					"choices": []any{map[string]any{
						"finish_reason": "stop",
						"message":       map[string]any{"content": "", "refusal": "cannot help"},
					}},
				})
				return string(raw)
			}(),
			code: "MODEL_RESPONSE_REFUSED",
		},
		{name: "empty response", status: 200, payload: chatCompletionResponse("   ", "stop"), code: "MODEL_RESPONSE_EMPTY"},
		{name: "invalid model output", status: 200, payload: chatCompletionResponse("not-json", "stop"), code: "MODEL_OUTPUT_INVALID"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := newLoopbackModelServer(t, func(map[string]any) (int, string) { return tc.status, tc.payload })
			_, err := fixture.gateway.Review(ctx, fixture.workspace, "owner", fixture.reviewConfig(server.server.URL),
				[]ReviewReference{{Role: "current", EvidenceID: shot.EvidenceID}}, "goal", testReviewSpan())
			if !errs.HasCode(err, tc.code) {
				t.Fatalf("Review error = %v, want %s", err, tc.code)
			}
			if tc.httpStatus != 0 {
				var rejection *ProviderRejection
				if !errors.As(err, &rejection) || rejection.Status != tc.httpStatus {
					t.Fatalf("ProviderRejection = %#v, want HTTP %d", rejection, tc.httpStatus)
				}
			}
		})
	}
}

func TestGatewayResponsesActionCallsUseStrictSchema(t *testing.T) {
	fixture := newModelGatewayFixture(t)
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"type":   map[string]any{"type": "string", "enum": []string{"tool", "ask", "done", "fail", "wait"}},
			"method": map[string]any{"type": "string", "enum": []string{"app.launch", "device.observe"}},
			"params": map[string]any{"type": "object", "additionalProperties": true},
			"text":   map[string]any{"type": "string"},
			"result": map[string]any{"type": "object", "additionalProperties": true},
			"reason": map[string]any{"type": "string"},
		},
		"required":             []string{"type"},
		"additionalProperties": false,
	}
	// The wire answer carries params and result as serialized JSON object
	// text. The params content exercises escaping, unicode, nesting, arrays,
	// and an integer larger than float precision can represent exactly.
	wireAnswer := `{"type":"tool","method":"device.observe","params":"{\"visualQuestion\":\"read \\\"probe\\\" π\",\"serial\":9007199254740993,\"ratio\":0.5,\"nested\":{\"keep\":\"yes\"},\"labels\":[\"Submit\",\"enabled\"]}","text":"observing","result":"{}","reason":""}`
	wantNative := `{"method":"device.observe","params":{"labels":["Submit","enabled"],"nested":{"keep":"yes"},"ratio":0.5,"serial":9007199254740993,"visualQuestion":"read \"probe\" π"},"reason":"","result":{},"text":"observing","type":"tool"}`
	server := newLoopbackModelServer(t, func(map[string]any) (int, string) {
		return http.StatusOK, openAIResponsesResponse(wireAnswer)
	})
	fixture.configureResponses(t, server.server.URL, "high")

	var records []map[string]any
	ctx := WithCallRecorder(context.Background(), func(record map[string]any) {
		records = append(records, record)
	})
	raw, err := fixture.gateway.GenerateActionJSON(ctx, fixture.workspace, "agent", "system instructions", "plan next step", schema)
	if err != nil {
		t.Fatalf("GenerateActionJSON: %v", err)
	}
	if string(raw) != wantNative {
		t.Fatalf("GenerateActionJSON output = %s, want %s", raw, wantNative)
	}
	if server.count() != 1 {
		t.Fatalf("GenerateActionJSON model calls = %d, want 1", server.count())
	}
	body := server.last(t).body
	if body["model"] != "stub-model" || body["store"] != false {
		t.Fatalf("unexpected Responses request: %#v", body)
	}
	if _, ok := body["response_format"]; ok {
		t.Fatalf("Responses request used chat-completions response_format: %#v", body)
	}
	reasoning, _ := body["reasoning"].(map[string]any)
	if reasoning["effort"] != "high" {
		t.Fatalf("reasoning = %#v, want high", body["reasoning"])
	}
	input, _ := body["input"].([]any)
	if len(input) != 2 {
		t.Fatalf("input = %#v, want two messages", body["input"])
	}
	systemMessage, _ := input[0].(map[string]any)
	if systemMessage["role"] != "developer" {
		t.Fatalf("system role = %#v, want developer", systemMessage["role"])
	}
	userMessage, _ := input[1].(map[string]any)
	parts, _ := userMessage["content"].([]any)
	firstPart, _ := parts[0].(map[string]any)
	if firstPart["type"] != "input_text" || firstPart["text"] != "plan next step" {
		t.Fatalf("user prompt part = %#v", firstPart)
	}
	format := openAIResponsesTextFormat(t, body)
	if format["type"] != "json_schema" || format["name"] != "vilox_action" || format["strict"] != true {
		t.Fatalf("text.format = %#v, want strict vilox_action json_schema", format)
	}
	wireSchema, _ := format["schema"].(map[string]any)
	wireProperties, _ := wireSchema["properties"].(map[string]any)
	for _, field := range []string{"params", "result"} {
		property, _ := wireProperties[field].(map[string]any)
		if property["type"] != "string" || property["description"] != strictDynamicObjectHint {
			t.Fatalf("wire %s property = %#v, want string carrying serialized object text", field, wireProperties[field])
		}
	}
	wireRequired, _ := wireSchema["required"].([]any)
	if len(wireRequired) != len(wireProperties) {
		t.Fatalf("wire required = %#v, want every property required", wireRequired)
	}
	if wireSchema["additionalProperties"] != false {
		t.Fatalf("wire schema additionalProperties = %#v, want false", wireSchema["additionalProperties"])
	}
	if method, _ := wireProperties["method"].(map[string]any); !reflect.DeepEqual(method, jsonMap(t, schema)["properties"].(map[string]any)["method"]) {
		t.Fatalf("wire method property = %#v, want the whitelisted method enum preserved", wireProperties["method"])
	}

	raw, err = fixture.gateway.DecideActionJSON(ctx, fixture.workspace, "agent", "system instructions", "tap next", schema)
	if err != nil {
		t.Fatalf("DecideActionJSON: %v", err)
	}
	if string(raw) != wantNative {
		t.Fatalf("DecideActionJSON output = %s, want %s", raw, wantNative)
	}
	if server.count() != 2 {
		t.Fatalf("DecideActionJSON model calls = %d, want 2", server.count())
	}
	if format := openAIResponsesTextFormat(t, server.last(t).body); format["type"] != "json_schema" || format["strict"] != true {
		t.Fatalf("DecideActionJSON text.format = %#v, want strict json_schema", format)
	}

	raw, err = fixture.gateway.GenerateJSON(ctx, fixture.workspace, "task", "system instructions", "plan task")
	if err != nil {
		t.Fatalf("GenerateJSON: %v", err)
	}
	// GenerateJSON is not an action call: the content passes through verbatim
	// without wire decoding.
	if string(raw) != wireAnswer {
		t.Fatalf("GenerateJSON output = %s", raw)
	}
	if server.count() != 3 {
		t.Fatalf("GenerateJSON model calls = %d, want 3", server.count())
	}
	if format := openAIResponsesTextFormat(t, server.last(t).body); format["type"] != "json_object" || len(format) != 1 {
		t.Fatalf("GenerateJSON text.format = %#v, want json_object", format)
	}
	if len(records) != 3 {
		t.Fatalf("recorded model calls = %d, want 3", len(records))
	}
	if records[0]["capability"] != GenerateCapability || records[1]["capability"] != DecideCapability || records[2]["capability"] != GenerateCapability {
		t.Fatalf("recorded capabilities = %#v, %#v, %#v", records[0]["capability"], records[1]["capability"], records[2]["capability"])
	}
}

func TestGatewayResponsesActionProviderRejectionMakesSinglePost(t *testing.T) {
	fixture := newModelGatewayFixture(t)
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"type": map[string]any{"type": "string", "enum": []string{"done"}},
		},
		"required":             []string{"type"},
		"additionalProperties": false,
	}
	server := newLoopbackModelServer(t, func(map[string]any) (int, string) {
		return http.StatusBadRequest, `{"error":"strict schema unsupported"}`
	})
	fixture.configureResponses(t, server.server.URL, "")

	_, err := fixture.gateway.DecideActionJSON(context.Background(), fixture.workspace, "agent", "system", "decide", schema)
	if !errs.HasCode(err, "MODEL_PROVIDER_REJECTED") {
		t.Fatalf("DecideActionJSON error = %v, want MODEL_PROVIDER_REJECTED", err)
	}
	var rejection *ProviderRejection
	if !errors.As(err, &rejection) || rejection.Status != http.StatusBadRequest {
		t.Fatalf("ProviderRejection = %#v, want HTTP 400", rejection)
	}
	if server.count() != 1 {
		t.Fatalf("provider rejection produced %d POSTs, want 1", server.count())
	}
	format := openAIResponsesTextFormat(t, server.last(t).body)
	if format["type"] != "json_schema" || format["strict"] != true {
		t.Fatalf("rejected request format = %#v, want strict json_schema", format)
	}
}

func TestGatewayChatCompletionsActionKeepsJSONObject(t *testing.T) {
	fixture := newModelGatewayFixture(t)
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"type": map[string]any{"type": "string", "enum": []string{"done"}},
		},
		"required":             []string{"type"},
		"additionalProperties": false,
	}
	server := newLoopbackModelServer(t, func(map[string]any) (int, string) {
		return http.StatusOK, chatCompletionResponse(`{"type":"done","text":"ok"}`, "stop")
	})
	fixture.configure(t, server.server.URL)

	if _, err := fixture.gateway.GenerateActionJSON(context.Background(), fixture.workspace, "agent", "system", "plan", schema); err != nil {
		t.Fatalf("GenerateActionJSON: %v", err)
	}
	if server.count() != 1 {
		t.Fatalf("model calls = %d, want 1", server.count())
	}
	body := server.last(t).body
	if _, ok := body["text"]; ok {
		t.Fatalf("chat-completions request unexpectedly used Responses text.format: %#v", body)
	}
	responseFormat, _ := body["response_format"].(map[string]any)
	if len(responseFormat) != 1 || responseFormat["type"] != "json_object" {
		t.Fatalf("chat-completions response_format = %#v, want json_object", body["response_format"])
	}

	if _, err := fixture.gateway.DecideActionJSON(context.Background(), fixture.workspace, "agent", "system", "decide", schema); err != nil {
		t.Fatalf("DecideActionJSON: %v", err)
	}
	if server.count() != 2 {
		t.Fatalf("model calls = %d, want 2", server.count())
	}
	body = server.last(t).body
	responseFormat, _ = body["response_format"].(map[string]any)
	if len(responseFormat) != 1 || responseFormat["type"] != "json_object" {
		t.Fatalf("chat-completions decide response_format = %#v, want json_object", body["response_format"])
	}
}

func TestGatewayResponsesNonActionFormats(t *testing.T) {
	t.Run("review", func(t *testing.T) {
		fixture := newModelGatewayFixture(t)
		shot := fixture.put(t, "screenshot", testPNG(t))
		server := newLoopbackModelServer(t, func(map[string]any) (int, string) {
			return http.StatusOK, openAIResponsesResponse(`{"status":"unverified","publicExplanation":"insufficient","evidenceRefs":[]}`)
		})
		connection := fixture.reviewConfig(server.server.URL)
		connection.Protocol = "openai-responses"
		connection.ReasoningEffort = "high"
		decision, err := fixture.gateway.Review(context.Background(), fixture.workspace, "owner", connection,
			[]ReviewReference{{Role: "current", EvidenceID: shot.EvidenceID}}, "goal", testReviewSpan())
		if err != nil {
			t.Fatalf("Review: %v", err)
		}
		if decision["status"] != "unverified" {
			t.Fatalf("decision status = %v, want unverified", decision["status"])
		}
		if server.count() != 1 {
			t.Fatalf("Review model calls = %d, want 1", server.count())
		}
		body := server.last(t).body
		format := openAIResponsesTextFormat(t, body)
		if format["type"] != "json_schema" || format["name"] != "vilox_review" || format["strict"] != true {
			t.Fatalf("Review text.format = %#v, want strict review schema", format)
		}
		schema := format["schema"].(map[string]any)
		properties := schema["properties"].(map[string]any)
		items := properties["evidenceRefs"].(map[string]any)["items"].(map[string]any)
		if schema["additionalProperties"] != false || !reflect.DeepEqual(items["enum"], []any{shot.EvidenceID}) {
			t.Fatalf("Review schema must restrict citations to the supplied evidence: %#v", schema)
		}
		if body["store"] != false {
			t.Fatalf("Review store = %#v, want false", body["store"])
		}
		reasoning, _ := body["reasoning"].(map[string]any)
		if reasoning["effort"] != "high" {
			t.Fatalf("Review reasoning = %#v, want high", body["reasoning"])
		}
	})

	t.Run("describe screen", func(t *testing.T) {
		fixture := newModelGatewayFixture(t)
		shot := fixture.put(t, "screenshot", testPNG(t))
		server := newLoopbackModelServer(t, func(map[string]any) (int, string) {
			return http.StatusOK, openAIResponsesResponse(`{"description":"Orders screen","evidenceRef":"` + shot.EvidenceID + `","regions":[]}`)
		})
		fixture.configureResponses(t, server.server.URL, "")
		if _, err := fixture.gateway.DescribeScreen(context.Background(), fixture.workspace, "owner", shot.EvidenceID, "Describe"); err != nil {
			t.Fatalf("DescribeScreen: %v", err)
		}
		if server.count() != 1 {
			t.Fatalf("DescribeScreen model calls = %d, want 1", server.count())
		}
		format := openAIResponsesTextFormat(t, server.last(t).body)
		if format["type"] != "json_schema" || format["name"] != "vilox_screen_grounding" || format["strict"] != true {
			t.Fatalf("DescribeScreen text.format = %#v, want strict vilox_screen_grounding json_schema", format)
		}
		schema, _ := format["schema"].(map[string]any)
		if schema["additionalProperties"] != false {
			t.Fatalf("DescribeScreen schema leaves the root object open: %#v", schema)
		}
		required, _ := schema["required"].([]any)
		if len(required) != 3 {
			t.Fatalf("DescribeScreen schema required = %#v, want all three root fields", required)
		}
		input, _ := server.last(t).body["input"].([]any)
		developer, _ := input[0].(map[string]any)
		content, _ := developer["content"].([]any)
		part, _ := content[0].(map[string]any)
		text, _ := part["text"].(string)
		if strings.Contains(text, actionEncodingInstruction) {
			t.Fatalf("DescribeScreen system input carried the Action encoding instruction: %q", text)
		}
	})

	t.Run("generate json", func(t *testing.T) {
		fixture := newModelGatewayFixture(t)
		server := newLoopbackModelServer(t, func(map[string]any) (int, string) {
			return http.StatusOK, openAIResponsesResponse(`{"ok":true}`)
		})
		fixture.configureResponses(t, server.server.URL, "")
		raw, err := fixture.gateway.GenerateJSON(context.Background(), fixture.workspace, "task", "system", "plan")
		if err != nil {
			t.Fatalf("GenerateJSON: %v", err)
		}
		if string(raw) != `{"ok":true}` {
			t.Fatalf("GenerateJSON output = %s", raw)
		}
		if server.count() != 1 {
			t.Fatalf("GenerateJSON model calls = %d, want 1", server.count())
		}
		if format := openAIResponsesTextFormat(t, server.last(t).body); format["type"] != "json_object" || len(format) != 1 {
			t.Fatalf("GenerateJSON text.format = %#v, want json_object", format)
		}
	})
}
