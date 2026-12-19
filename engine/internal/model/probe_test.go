package model

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/evidence"
	"github.com/vilox-io/vilox/engine/internal/store"
)

func TestProbeResponseClassification(t *testing.T) {
	actionSchema := probeDecideActionSchema()
	validateAction := func(raw []byte) string {
		return classifyProbeAction(raw, actionSchema)
	}
	cases := []struct {
		name     string
		validate func([]byte) string
		raw      string
		want     string
	}{
		{name: "generate verified", validate: classifyProbeStructuredGenerate, raw: `{"sum":42,"tags":["probe","json"]}`},
		{name: "decide verified", validate: validateAction, raw: probeTestDecideNative},
		{name: "image input verified", validate: classifyProbeImageInput, raw: `{"left":" Blue ","right":" RED "}`},
		{name: "image text verified", validate: classifyProbeImageText, raw: `{"text":" 4827 "}`},
		{name: "region exact verified", validate: classifyProbeRegion, raw: `{"box":[562.5,437.5,812.5,687.5]}`},
		{name: "region IoU exactly half verified", validate: classifyProbeRegion, raw: `{"box":[562.5,312.5,812.5,812.5]}`},

		{name: "generate plain text unparseable", validate: classifyProbeStructuredGenerate, raw: `not json`, want: probeResponseUnparseable},
		{name: "generate fenced JSON unparseable", validate: classifyProbeStructuredGenerate, raw: "```json\n{\"sum\":42,\"tags\":[\"probe\",\"json\"]}\n```", want: probeResponseUnparseable},
		{name: "generate trailing data unparseable", validate: classifyProbeStructuredGenerate, raw: `{"sum":42,"tags":["probe","json"]} extra`, want: probeResponseUnparseable},
		{name: "generate missing field shape invalid", validate: classifyProbeStructuredGenerate, raw: `{"sum":42}`, want: probeResponseShapeInvalid},
		{name: "generate extra field shape invalid", validate: classifyProbeStructuredGenerate, raw: `{"sum":42,"tags":["probe","json"],"extra":true}`, want: probeResponseShapeInvalid},
		{name: "generate uppercase key shape invalid", validate: classifyProbeStructuredGenerate, raw: `{"Sum":42,"tags":["probe","json"]}`, want: probeResponseShapeInvalid},
		{name: "generate string sum shape invalid", validate: classifyProbeStructuredGenerate, raw: `{"sum":"42","tags":["probe","json"]}`, want: probeResponseShapeInvalid},
		{name: "generate null tags shape invalid", validate: classifyProbeStructuredGenerate, raw: `{"sum":42,"tags":null}`, want: probeResponseShapeInvalid},
		{name: "generate null tag element shape invalid", validate: classifyProbeStructuredGenerate, raw: `{"sum":42,"tags":["probe",null]}`, want: probeResponseShapeInvalid},
		{name: "generate fractional sum shape invalid", validate: classifyProbeStructuredGenerate, raw: `{"sum":42.5,"tags":["probe","json"]}`, want: probeResponseShapeInvalid},
		{name: "generate array top level shape invalid", validate: classifyProbeStructuredGenerate, raw: `[42,"probe","json"]`, want: probeResponseShapeInvalid},
		{name: "generate wrong sum mismatch", validate: classifyProbeStructuredGenerate, raw: `{"sum":41,"tags":["probe","json"]}`, want: probeResponseMismatch},
		{name: "generate wrong tags mismatch", validate: classifyProbeStructuredGenerate, raw: `{"sum":42,"tags":["json","probe"]}`, want: probeResponseMismatch},
		{name: "generate extra tag mismatch", validate: classifyProbeStructuredGenerate, raw: `{"sum":42,"tags":["probe","json","extra"]}`, want: probeResponseMismatch},
		{name: "decide legacy envelope shape invalid", validate: validateAction, raw: `{"choice":"c"}`, want: probeResponseShapeInvalid},
		{name: "decide wrong action type shape invalid", validate: validateAction, raw: `{"type":"done","method":"device.act","params":{"action":"tap","nodeRef":42},"text":"Selected.","result":{},"reason":""}`, want: probeResponseShapeInvalid},
		{name: "decide missing text shape invalid", validate: validateAction, raw: `{"type":"tool","method":"device.act","params":{"action":"tap","nodeRef":42},"result":{},"reason":""}`, want: probeResponseShapeInvalid},
		{name: "decide missing result shape invalid", validate: validateAction, raw: `{"type":"tool","method":"device.act","params":{"action":"tap","nodeRef":42},"text":"Selected.","reason":""}`, want: probeResponseShapeInvalid},
		{name: "decide missing params shape invalid", validate: validateAction, raw: `{"type":"tool","method":"device.act","text":"Selected.","result":{},"reason":""}`, want: probeResponseShapeInvalid},
		{name: "decide extra envelope field shape invalid", validate: validateAction, raw: `{"type":"tool","method":"device.act","params":{"action":"tap","nodeRef":42},"text":"Selected.","result":{},"reason":"","extra":true}`, want: probeResponseShapeInvalid},
		{name: "decide extra params field shape invalid", validate: validateAction, raw: `{"type":"tool","method":"device.act","params":{"action":"tap","nodeRef":42,"extra":true},"text":"Selected.","result":{},"reason":""}`, want: probeResponseShapeInvalid},
		{name: "decide non-empty result shape invalid", validate: validateAction, raw: `{"type":"tool","method":"device.act","params":{"action":"tap","nodeRef":42},"text":"Selected.","result":{"choice":"c"},"reason":""}`, want: probeResponseShapeInvalid},
		{name: "decide unknown method shape invalid", validate: validateAction, raw: `{"type":"tool","method":"device.explode","params":{"action":"tap","nodeRef":42},"text":"Selected.","result":{},"reason":""}`, want: probeResponseShapeInvalid},
		{name: "decide fenced action unparseable", validate: validateAction, raw: "```json\n{\"type\":\"tool\",\"method\":\"device.act\",\"params\":{\"action\":\"tap\",\"nodeRef\":42},\"text\":\"Selected.\",\"result\":{},\"reason\":\"\"}\n```", want: probeResponseUnparseable},
		{name: "decide string nodeRef mismatch", validate: validateAction, raw: `{"type":"tool","method":"device.act","params":{"action":"tap","nodeRef":"42"},"text":"Selected.","result":{},"reason":""}`, want: probeResponseMismatch},
		{name: "decide fractional nodeRef mismatch", validate: validateAction, raw: `{"type":"tool","method":"device.act","params":{"action":"tap","nodeRef":42.5},"text":"Selected.","result":{},"reason":""}`, want: probeResponseMismatch},
		{name: "decide wrong target mismatch", validate: validateAction, raw: `{"type":"tool","method":"device.act","params":{"action":"tap","nodeRef":23},"text":"Selected.","result":{},"reason":""}`, want: probeResponseMismatch},
		{name: "decide wrong action mismatch", validate: validateAction, raw: `{"type":"tool","method":"device.act","params":{"action":"type","nodeRef":42},"text":"Selected.","result":{},"reason":""}`, want: probeResponseMismatch},
		{name: "image input null color shape invalid", validate: classifyProbeImageInput, raw: `{"left":null,"right":"red"}`, want: probeResponseShapeInvalid},
		{name: "image input swapped colors mismatch", validate: classifyProbeImageInput, raw: `{"left":"red","right":"blue"}`, want: probeResponseMismatch},
		{name: "image text numeric field shape invalid", validate: classifyProbeImageText, raw: `{"text":4827}`, want: probeResponseShapeInvalid},
		{name: "image text wrong digits mismatch", validate: classifyProbeImageText, raw: `{"text":"4828"}`, want: probeResponseMismatch},
		{name: "region malformed JSON unparseable", validate: classifyProbeRegion, raw: `{"box":[562.5,437.5`, want: probeResponseUnparseable},
		{name: "region missing box shape invalid", validate: classifyProbeRegion, raw: `{}`, want: probeResponseShapeInvalid},
		{name: "region short box shape invalid", validate: classifyProbeRegion, raw: `{"box":[562.5,437.5,812.5]}`, want: probeResponseShapeInvalid},
		{name: "region extra field shape invalid", validate: classifyProbeRegion, raw: `{"box":[562.5,437.5,812.5,687.5],"extra":true}`, want: probeResponseShapeInvalid},
		{name: "region quoted coordinate shape invalid", validate: classifyProbeRegion, raw: `{"box":["562.5",437.5,812.5,687.5]}`, want: probeResponseShapeInvalid},
		{name: "region null coordinate shape invalid", validate: classifyProbeRegion, raw: `{"box":[null,437.5,812.5,687.5]}`, want: probeResponseShapeInvalid},
		{name: "region negative coordinate invalid", validate: classifyProbeRegion, raw: `{"box":[-0.001,437.5,812.5,687.5]}`, want: probeRegionCoordinates},
		{name: "region above maximum coordinate invalid", validate: classifyProbeRegion, raw: `{"box":[562.5,437.5,1000.001,687.5]}`, want: probeRegionCoordinates},
		{name: "region positive overflow coordinate invalid", validate: classifyProbeRegion, raw: `{"box":[1e400,437.5,812.5,687.5]}`, want: probeRegionCoordinates},
		{name: "region negative overflow coordinate invalid", validate: classifyProbeRegion, raw: `{"box":[-1e400,437.5,812.5,687.5]}`, want: probeRegionCoordinates},
		{name: "region NaN literal unparseable", validate: classifyProbeRegion, raw: `{"box":[NaN,437.5,812.5,687.5]}`, want: probeResponseUnparseable},
		{name: "region reversed x coordinate invalid", validate: classifyProbeRegion, raw: `{"box":[812.5,437.5,562.5,687.5]}`, want: probeRegionCoordinates},
		{name: "region zero area coordinate invalid", validate: classifyProbeRegion, raw: `{"box":[562.5,437.5,562.5,687.5]}`, want: probeRegionCoordinates},
		{name: "region legal extremes below threshold", validate: classifyProbeRegion, raw: `{"box":[0,0,1000,1000]}`, want: probeRegionBelowThreshold},
		{name: "region just below half IoU", validate: classifyProbeRegion, raw: `{"box":[562.5,300,812.5,812.5]}`, want: probeRegionBelowThreshold},
		{name: "region valid coordinates wrong location below threshold", validate: classifyProbeRegion, raw: `{"box":[0,0,200,200]}`, want: probeRegionBelowThreshold},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.validate([]byte(tc.raw)); got != tc.want {
				t.Fatalf("classification = %q, want %q for %s", got, tc.want, tc.raw)
			}
		})
	}

	for _, raw := range []string{
		`{"box":[0,0,1000,1000]}`,
		`{"box":[562.5,300,812.5,812.5]}`,
		`{"box":[-0.001,437.5,812.5,687.5]}`,
		`{"box":[NaN,437.5,812.5,687.5]}`,
	} {
		if validProbeRegion([]byte(raw)) {
			t.Fatalf("validProbeRegion accepted %s", raw)
		}
	}
	if !validProbeRegion([]byte(`{"box":[562.5,312.5,812.5,812.5]}`)) {
		t.Fatal("validProbeRegion rejected a box at exactly 0.5 IoU")
	}
}

func TestProbeResponseMessagesDoNotExposeResponseContent(t *testing.T) {
	const secret = "secret-probe-response-token-731"
	for _, code := range []string{probeResponseUnparseable, probeResponseShapeInvalid, probeRegionCoordinates} {
		message := probeResponseFailureMessage(code, "sample explanation "+secret)
		if message == "" || strings.Contains(message, secret) || strings.Contains(message, "{") || strings.Contains(message, "1000") {
			t.Fatalf("message for %s is not generic: %q", code, message)
		}
	}
}

const probeTestWorkspace = "workspace_model_probe_test"

type probeTestFixture struct {
	gateway   *Gateway
	workspace string
}

func newProbeTestFixture(t *testing.T, endpoint string) *probeTestFixture {
	t.Helper()
	return newProbeTestFixtureWithProtocol(t, "chat-completions", endpoint)
}

func newProbeTestFixtureWithProtocol(t *testing.T, protocol, endpoint string) *probeTestFixture {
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
		WorkspaceID: probeTestWorkspace,
		Name:        "model probe test",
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
	_, err = gateway.Configure(context.Background(), workspace.WorkspaceID, 0, []Config{{
		WorkspaceID: workspace.WorkspaceID, ConnectionID: "probe", Provider: "local", Protocol: protocol,
		Endpoint: endpoint, Model: "probe-model",
	}}, map[string]string{"generate": "probe", "decide": "probe", "vision": "probe"})
	if err != nil {
		t.Fatalf("configure probe connection: %v", err)
	}
	return &probeTestFixture{gateway: gateway, workspace: workspace.WorkspaceID}
}

type probeTestServer struct {
	server   *httptest.Server
	mu       sync.Mutex
	requests int
	bodies   []map[string]any
}

func newProbeTestServer(t *testing.T, respond func(index int) (int, string)) *probeTestServer {
	t.Helper()
	fake := &probeTestServer{}
	fake.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var requestBody map[string]any
		_ = json.Unmarshal(raw, &requestBody)
		fake.mu.Lock()
		index := fake.requests
		fake.requests++
		fake.bodies = append(fake.bodies, requestBody)
		fake.mu.Unlock()
		status, body := respond(index)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(fake.server.Close)
	return fake
}

func (s *probeTestServer) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requests
}

func (s *probeTestServer) request(index int) map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	if index < 0 || index >= len(s.bodies) {
		return nil
	}
	return s.bodies[index]
}

func probeTestChatResponse(t *testing.T, content, finishReason string) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"model": "probe-model",
		"choices": []any{map[string]any{
			"finish_reason": finishReason,
			"message":       map[string]any{"content": content},
		}},
		"usage": map[string]any{"prompt_tokens": 11, "completion_tokens": 7},
	})
	if err != nil {
		t.Fatalf("encode synthetic response: %v", err)
	}
	return string(raw)
}

func probeTestResponsesResponse(t *testing.T, content string) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"model":  "probe-model",
		"status": "completed",
		"output": []any{map[string]any{
			"type": "message", "role": "assistant", "status": "completed", "phase": "final_answer",
			"content": []any{map[string]any{"type": "output_text", "text": content}},
		}},
		"usage": map[string]any{"input_tokens": 11, "output_tokens": 7},
	})
	if err != nil {
		t.Fatalf("encode synthetic response: %v", err)
	}
	return string(raw)
}

// probeTestDecideNative is the decide sample answer in the internal object
// contract, which is what chat-completions models emit and what the gateway
// hands to the probe on every protocol after decoding.
const probeTestDecideNative = `{"type":"tool","method":"device.act","params":{"action":"tap","nodeRef":42},"text":"Selected candidate.","result":{},"reason":""}`

// probeTestWireDecide encodes a native decide answer into the strict
// Responses wire form: dynamic object fields travel as serialized JSON text.
func probeTestWireDecide(t *testing.T, native string) string {
	t.Helper()
	var envelope map[string]any
	if err := json.Unmarshal([]byte(native), &envelope); err != nil {
		t.Fatalf("decode native decide fixture: %v", err)
	}
	for _, field := range []string{"params", "result"} {
		encoded, err := json.Marshal(envelope[field])
		if err != nil {
			t.Fatalf("encode wire field %s: %v", field, err)
		}
		envelope[field] = string(encoded)
	}
	wire, err := json.Marshal(envelope)
	if err != nil {
		t.Fatalf("encode wire decide fixture: %v", err)
	}
	return string(wire)
}

func probeTestVerifiedAnswers() []string {
	return probeTestVerifiedAnswersForDecide(probeTestDecideNative)
}

func probeTestVerifiedAnswersForDecide(decide string) []string {
	return []string{
		`{"sum":42,"tags":["probe","json"]}`,
		decide,
		`{"left":"blue","right":"red"}`,
		`{"text":"4827"}`,
		`{"box":[562.5,437.5,812.5,687.5]}`,
	}
}

func probeTestVerifiedWireAnswers(t *testing.T) []string {
	t.Helper()
	return probeTestVerifiedAnswersForDecide(probeTestWireDecide(t, probeTestDecideNative))
}

func probeTestAssertRole(t *testing.T, role string, got contracts.ModelProbeRole, wantStatus string) {
	t.Helper()
	if got.Status != wantStatus {
		t.Fatalf("%s status = %q (%q), want %q", role, got.Status, got.Message, wantStatus)
	}
	if wantStatus == probeVerified && got.Message != "" {
		t.Fatalf("%s verified message = %q, want empty", role, got.Message)
	}
	if wantStatus != probeVerified && got.Message == "" {
		t.Fatalf("%s %s result has no message", role, wantStatus)
	}
}

func TestProbeAllFiveVerifiedAndRecordsUsage(t *testing.T) {
	answers := probeTestVerifiedAnswers()
	fake := newProbeTestServer(t, func(index int) (int, string) {
		if index >= len(answers) {
			return http.StatusInternalServerError, `{}`
		}
		return http.StatusOK, probeTestChatResponse(t, answers[index], "stop")
	})
	fixture := newProbeTestFixture(t, fake.server.URL)
	result, err := fixture.gateway.Probe(context.Background(), fixture.workspace, "probe")
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if fake.count() != 5 || len(result.Checks) != 5 {
		t.Fatalf("requests = %d, checks = %d, want 5 and 5", fake.count(), len(result.Checks))
	}
	if result.WorkspaceID != fixture.workspace || result.ConnectionID != "probe" || result.Provider != "local" || result.Protocol != "chat-completions" || result.Model != "probe-model" {
		t.Fatalf("unexpected result identity: %#v", result)
	}
	for _, check := range result.Checks {
		if check.Status != probeVerified || check.ErrorCode != "" || check.Message != "" {
			t.Fatalf("%s/%s = %s %s %q, want verified", check.Role, check.Capability, check.Status, check.ErrorCode, check.Message)
		}
		if check.InputTokens == nil || *check.InputTokens != 11 || check.OutputTokens == nil || *check.OutputTokens != 7 {
			t.Fatalf("%s/%s usage = (%v, %v), want (11, 7)", check.Role, check.Capability, check.InputTokens, check.OutputTokens)
		}
		if check.DurationMs < 0 {
			t.Fatalf("%s/%s duration = %d", check.Role, check.Capability, check.DurationMs)
		}
	}
	probeTestAssertRole(t, GenerateCapability, result.Generate, probeVerified)
	probeTestAssertRole(t, DecideCapability, result.Decide, probeVerified)
	probeTestAssertRole(t, VisionCapability, result.Vision, probeVerified)
}

func TestProbeEachResponseFailureLeavesOtherChecksAndRolesVerified(t *testing.T) {
	cases := []struct {
		name      string
		index     int
		content   string
		finish    string
		wantCode  string
		notInText string
	}{
		{name: "generate unparseable", index: 0, content: "secret-probe-token not json", finish: "stop", wantCode: probeResponseUnparseable, notInText: "secret-probe-token"},
		{name: "decide shape invalid", index: 1, content: `{"type":"done","result":{"choice":7},"secret":"secret-probe-token"}`, finish: "stop", wantCode: probeResponseShapeInvalid, notInText: "secret-probe-token"},
		{name: "image input semantic mismatch", index: 2, content: `{"left":"green","right":"green"}`, finish: "stop", wantCode: probeResponseMismatch, notInText: "green"},
		{name: "image text semantic mismatch", index: 3, content: `{"text":"9999"}`, finish: "stop", wantCode: probeResponseMismatch, notInText: "9999"},
		{name: "region coordinates invalid", index: 4, content: `{"box":[-1,437.5,1001,687.5]}`, finish: "stop", wantCode: probeRegionCoordinates, notInText: "-1"},
		{name: "region below threshold", index: 4, content: `{"box":[0,0,1000,1000]}`, finish: "stop", wantCode: probeRegionBelowThreshold, notInText: "1000"},
		{name: "incomplete response", index: 2, content: `{"left":"blue","right":"red"} secret-probe-token`, finish: "length", wantCode: "MODEL_RESPONSE_INCOMPLETE", notInText: "secret-probe-token"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			answers := probeTestVerifiedAnswers()
			answers[tc.index] = tc.content
			fake := newProbeTestServer(t, func(index int) (int, string) {
				if index >= len(answers) {
					return http.StatusInternalServerError, `{}`
				}
				finish := "stop"
				if index == tc.index {
					finish = tc.finish
				}
				return http.StatusOK, probeTestChatResponse(t, answers[index], finish)
			})
			fixture := newProbeTestFixture(t, fake.server.URL)
			result, err := fixture.gateway.Probe(context.Background(), fixture.workspace, "probe")
			if err != nil {
				t.Fatalf("Probe: %v", err)
			}
			if fake.count() != 5 || len(result.Checks) != 5 {
				t.Fatalf("requests = %d, checks = %d, want 5 and 5", fake.count(), len(result.Checks))
			}
			for index, check := range result.Checks {
				if index != tc.index {
					if check.Status != probeVerified || check.ErrorCode != "" || check.Message != "" {
						t.Fatalf("check %d = %s %s %q, want verified", index, check.Status, check.ErrorCode, check.Message)
					}
					continue
				}
				if check.Status != probeUnverified || check.ErrorCode != tc.wantCode {
					t.Fatalf("failing check = %s %s %q, want unverified %s", check.Status, check.ErrorCode, check.Message, tc.wantCode)
				}
				if check.Message == "" || strings.Contains(check.Message, tc.notInText) || strings.Contains(check.ErrorCode, tc.notInText) {
					t.Fatalf("failure leaked response data or lost its reason: code=%q message=%q", check.ErrorCode, check.Message)
				}
			}
			wantGenerate, wantDecide, wantVision := probeVerified, probeVerified, probeVerified
			if tc.index == 0 {
				wantGenerate = probeUnverified
			} else if tc.index == 1 {
				wantDecide = probeUnverified
			} else {
				wantVision = probeUnverified
			}
			probeTestAssertRole(t, GenerateCapability, result.Generate, wantGenerate)
			probeTestAssertRole(t, DecideCapability, result.Decide, wantDecide)
			probeTestAssertRole(t, VisionCapability, result.Vision, wantVision)
			if wantVision != probeUnverified && result.Vision.Message != "" {
				t.Fatalf("vision message = %q", result.Vision.Message)
			}
		})
	}
}

func TestProbeProviderAndTransportFailuresStayDistinctAndRedacted(t *testing.T) {
	t.Run("provider HTTP rejection", func(t *testing.T) {
		const secret = "secret-provider-body-931"
		fake := newProbeTestServer(t, func(index int) (int, string) {
			return http.StatusTooManyRequests, `{"error":"` + secret + `"}`
		})
		fixture := newProbeTestFixture(t, fake.server.URL)
		result, err := fixture.gateway.Probe(context.Background(), fixture.workspace, "probe")
		if err != nil {
			t.Fatalf("Probe: %v", err)
		}
		if fake.count() != 5 || len(result.Checks) != 5 {
			t.Fatalf("requests = %d, checks = %d, want 5 and 5", fake.count(), len(result.Checks))
		}
		for _, check := range result.Checks {
			if check.Status != probeUnverified || check.ErrorCode != "MODEL_PROVIDER_REJECTED" || check.HttpStatus != http.StatusTooManyRequests {
				t.Fatalf("%s/%s = %s %s HTTP %d", check.Role, check.Capability, check.Status, check.ErrorCode, check.HttpStatus)
			}
			if check.InputTokens != nil || check.OutputTokens != nil {
				t.Fatalf("rejected request reported usage: %v %v", check.InputTokens, check.OutputTokens)
			}
			if !strings.Contains(check.Message, "HTTP 429") || strings.Contains(check.Message, secret) || strings.Contains(check.ErrorCode, secret) {
				t.Fatalf("provider rejection leaked body or lost HTTP status: code=%q message=%q", check.ErrorCode, check.Message)
			}
		}
		for _, summary := range []contracts.ModelProbeRole{result.Generate, result.Decide, result.Vision} {
			if summary.Status != probeUnverified || strings.Contains(summary.Message, secret) {
				t.Fatalf("role summary = %q %q", summary.Status, summary.Message)
			}
		}
	})

	t.Run("transport failure", func(t *testing.T) {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen: %v", err)
		}
		endpoint := "http://" + listener.Addr().String() + "/v1"
		if err := listener.Close(); err != nil {
			t.Fatalf("close listener: %v", err)
		}
		fixture := newProbeTestFixture(t, endpoint)
		result, err := fixture.gateway.Probe(context.Background(), fixture.workspace, "probe")
		if err != nil {
			t.Fatalf("Probe: %v", err)
		}
		if len(result.Checks) != 5 {
			t.Fatalf("checks = %d, want 5", len(result.Checks))
		}
		for _, check := range result.Checks {
			if check.Status != probeUnverified || check.ErrorCode != "MODEL_REQUEST_FAILED" || check.HttpStatus != 0 {
				t.Fatalf("%s/%s = %s %s HTTP %d", check.Role, check.Capability, check.Status, check.ErrorCode, check.HttpStatus)
			}
			if check.Message != "The model request could not be completed." || check.InputTokens != nil || check.OutputTokens != nil {
				t.Fatalf("transport failure message/usage = %q %v %v", check.Message, check.InputTokens, check.OutputTokens)
			}
		}
	})

	t.Run("gateway envelope invalid is distinct from probe content", func(t *testing.T) {
		const secret = "secret-gateway-envelope-552"
		fake := newProbeTestServer(t, func(index int) (int, string) {
			return http.StatusOK, "not a provider envelope " + secret
		})
		fixture := newProbeTestFixture(t, fake.server.URL)
		result, err := fixture.gateway.Probe(context.Background(), fixture.workspace, "probe")
		if err != nil {
			t.Fatalf("Probe: %v", err)
		}
		if fake.count() != 5 {
			t.Fatalf("requests = %d, want 5", fake.count())
		}
		for _, check := range result.Checks {
			if check.Status != probeUnverified || check.ErrorCode != "MODEL_RESPONSE_INVALID" {
				t.Fatalf("%s/%s = %s %s", check.Role, check.Capability, check.Status, check.ErrorCode)
			}
			if check.Message != "The provider returned a response that the gateway could not parse." || strings.Contains(check.Message, secret) {
				t.Fatalf("gateway parse failure message = %q", check.Message)
			}
		}
	})
}

func probeTestBlockingServer(t *testing.T) (*httptest.Server, *atomic.Int64, <-chan struct{}) {
	t.Helper()
	var requests atomic.Int64
	started := make(chan struct{}, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		started <- struct{}{}
		<-r.Context().Done()
	}))
	t.Cleanup(server.Close)
	return server, &requests, started
}

func TestProbeInFlightTimeoutStopsRemainingSamples(t *testing.T) {
	server, requests, _ := probeTestBlockingServer(t)
	fixture := newProbeTestFixture(t, server.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	result, err := fixture.gateway.Probe(ctx, fixture.workspace, "probe")
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("requests = %d, want only the in-flight sample", got)
	}
	if len(result.Checks) != 5 {
		t.Fatalf("checks = %d, want 5", len(result.Checks))
	}
	for index, check := range result.Checks {
		if check.Status != probeUnverified || check.ErrorCode != "MODEL_REQUEST_TIMEOUT" {
			t.Fatalf("check %d = %s %s %q", index, check.Status, check.ErrorCode, check.Message)
		}
		if check.Message == "" || check.InputTokens != nil || check.OutputTokens != nil {
			t.Fatalf("check %d message/usage = %q %v %v", index, check.Message, check.InputTokens, check.OutputTokens)
		}
		if index > 0 && (check.DurationMs != 0 || check.HttpStatus != 0) {
			t.Fatalf("unsent check %d recorded duration/status = %d/%d", index, check.DurationMs, check.HttpStatus)
		}
	}
	probeTestAssertRole(t, GenerateCapability, result.Generate, probeUnverified)
	probeTestAssertRole(t, DecideCapability, result.Decide, probeUnverified)
	probeTestAssertRole(t, VisionCapability, result.Vision, probeUnverified)
}

func TestProbeInFlightCancelStopsRemainingSamples(t *testing.T) {
	server, requests, started := probeTestBlockingServer(t)
	fixture := newProbeTestFixture(t, server.URL)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type outcome struct {
		result contracts.ModelProbeResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := fixture.gateway.Probe(ctx, fixture.workspace, "probe")
		done <- outcome{result: result, err: err}
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("probe did not send its first sample")
	}
	cancel()
	var got outcome
	select {
	case got = <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Probe did not return after cancellation")
	}
	if got.err != nil {
		t.Fatalf("Probe: %v", got.err)
	}
	if count := requests.Load(); count != 1 {
		t.Fatalf("requests = %d, want only the in-flight sample", count)
	}
	if len(got.result.Checks) != 5 {
		t.Fatalf("checks = %d, want 5", len(got.result.Checks))
	}
	for index, check := range got.result.Checks {
		if check.Status != probeUnverified || check.ErrorCode != "MODEL_REQUEST_CANCELED" {
			t.Fatalf("check %d = %s %s %q", index, check.Status, check.ErrorCode, check.Message)
		}
		if index > 0 && (check.DurationMs != 0 || check.InputTokens != nil || check.OutputTokens != nil) {
			t.Fatalf("unsent check %d recorded execution data: %#v", index, check)
		}
	}
	probeTestAssertRole(t, GenerateCapability, got.result.Generate, probeUnverified)
	probeTestAssertRole(t, DecideCapability, got.result.Decide, probeUnverified)
	probeTestAssertRole(t, VisionCapability, got.result.Vision, probeUnverified)
}

func TestProbeOpenAIResponsesSendsStrictDecideSchema(t *testing.T) {
	answers := probeTestVerifiedWireAnswers(t)
	fake := newProbeTestServer(t, func(index int) (int, string) {
		if index >= len(answers) {
			return http.StatusInternalServerError, `{}`
		}
		return http.StatusOK, probeTestResponsesResponse(t, answers[index])
	})
	fixture := newProbeTestFixtureWithProtocol(t, "openai-responses", fake.server.URL)
	result, err := fixture.gateway.Probe(context.Background(), fixture.workspace, "probe")
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if fake.count() != 5 || len(result.Checks) != 5 {
		t.Fatalf("requests = %d, checks = %d, want 5 and 5", fake.count(), len(result.Checks))
	}
	for _, check := range result.Checks {
		if check.Status != probeVerified || check.ErrorCode != "" || check.Message != "" {
			t.Fatalf("%s/%s = %s %s %q, want verified", check.Role, check.Capability, check.Status, check.ErrorCode, check.Message)
		}
		if check.InputTokens == nil || *check.InputTokens != 11 || check.OutputTokens == nil || *check.OutputTokens != 7 {
			t.Fatalf("%s/%s usage = (%v, %v), want (11, 7)", check.Role, check.Capability, check.InputTokens, check.OutputTokens)
		}
	}
	probeTestAssertRole(t, GenerateCapability, result.Generate, probeVerified)
	probeTestAssertRole(t, DecideCapability, result.Decide, probeVerified)
	probeTestAssertRole(t, VisionCapability, result.Vision, probeVerified)

	for index := 0; index < 5; index++ {
		body := fake.request(index)
		if body == nil {
			t.Fatalf("probe request %d has no body", index)
		}
		if body["store"] != false {
			t.Fatalf("probe request %d store = %#v, want false", index, body["store"])
		}
		input, _ := body["input"].([]any)
		if len(input) != 2 {
			t.Fatalf("probe request %d input = %#v, want two messages", index, body["input"])
		}
		systemMessage, _ := input[0].(map[string]any)
		if systemMessage["role"] != "developer" {
			t.Fatalf("probe request %d system role = %#v, want developer", index, systemMessage["role"])
		}
		format := openAIResponsesTextFormat(t, body)
		if index == 1 {
			if format["type"] != "json_schema" || format["name"] != "vilox_action" || format["strict"] != true {
				t.Fatalf("decide probe text.format = %#v, want strict vilox_action json_schema", format)
			}
			wantSchema := jsonMap(t, map[string]any{
				"type": "object",
				"properties": map[string]any{
					"type":   map[string]any{"type": "string", "enum": []string{"tool"}},
					"method": map[string]any{"type": "string", "enum": []string{"device.act"}},
					"params": map[string]any{"type": "string", "description": strictDynamicObjectHint},
					"text":   map[string]any{"type": "string"},
					"result": map[string]any{"type": "string", "description": strictDynamicObjectHint},
					"reason": map[string]any{"type": "string"},
				},
				"required":             []string{"method", "params", "reason", "result", "text", "type"},
				"additionalProperties": false,
			})
			if !reflect.DeepEqual(format["schema"], wantSchema) {
				t.Fatalf("decide probe schema = %#v, want %#v", format["schema"], wantSchema)
			}
			continue
		}
		if format["type"] != "json_object" || len(format) != 1 {
			t.Fatalf("probe request %d text.format = %#v, want json_object", index, format)
		}
	}
}

func TestProbeChatCompletionsKeepsJSONObjectAndValidatesAction(t *testing.T) {
	answers := probeTestVerifiedAnswers()
	fake := newProbeTestServer(t, func(index int) (int, string) {
		if index >= len(answers) {
			return http.StatusInternalServerError, `{}`
		}
		return http.StatusOK, probeTestChatResponse(t, answers[index], "stop")
	})
	fixture := newProbeTestFixture(t, fake.server.URL)
	result, err := fixture.gateway.Probe(context.Background(), fixture.workspace, "probe")
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if fake.count() != 5 || len(result.Checks) != 5 {
		t.Fatalf("requests = %d, checks = %d, want 5 and 5", fake.count(), len(result.Checks))
	}
	for _, check := range result.Checks {
		if check.Status != probeVerified || check.ErrorCode != "" {
			t.Fatalf("%s/%s = %s %s %q, want verified", check.Role, check.Capability, check.Status, check.ErrorCode, check.Message)
		}
	}
	for index := 0; index < 5; index++ {
		body := fake.request(index)
		if body == nil {
			t.Fatalf("probe request %d has no body", index)
		}
		if _, ok := body["text"]; ok {
			t.Fatalf("probe request %d used Responses text.format: %#v", index, body)
		}
		responseFormat, _ := body["response_format"].(map[string]any)
		if len(responseFormat) != 1 || responseFormat["type"] != "json_object" {
			t.Fatalf("probe request %d response_format = %#v, want json_object", index, body["response_format"])
		}
	}
}

func TestProbeOpenAIResponsesDecideRejectionStaysUnverifiedWithoutFallback(t *testing.T) {
	const secret = "{{SECRET_zzc7nd2d}}"
	answers := probeTestVerifiedWireAnswers(t)
	fake := newProbeTestServer(t, func(index int) (int, string) {
		if index == 1 {
			return http.StatusUnprocessableEntity, `{"error":"` + secret + `"}`
		}
		if index >= len(answers) {
			return http.StatusInternalServerError, `{}`
		}
		return http.StatusOK, probeTestResponsesResponse(t, answers[index])
	})
	fixture := newProbeTestFixtureWithProtocol(t, "openai-responses", fake.server.URL)
	result, err := fixture.gateway.Probe(context.Background(), fixture.workspace, "probe")
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if fake.count() != 5 || len(result.Checks) != 5 {
		t.Fatalf("requests = %d, checks = %d, want 5 and 5", fake.count(), len(result.Checks))
	}
	for index, check := range result.Checks {
		if index == 1 {
			if check.Status != probeUnverified || check.ErrorCode != "MODEL_PROVIDER_REJECTED" || check.HttpStatus != http.StatusUnprocessableEntity {
				t.Fatalf("decide rejection = %s %s HTTP %d", check.Status, check.ErrorCode, check.HttpStatus)
			}
			if !strings.Contains(check.Message, "HTTP 422") || strings.Contains(check.Message, secret) || strings.Contains(check.ErrorCode, secret) {
				t.Fatalf("decide rejection message = %q", check.Message)
			}
			continue
		}
		if check.Status != probeVerified || check.ErrorCode != "" {
			t.Fatalf("check %d = %s %s %q, want verified", index, check.Status, check.ErrorCode, check.Message)
		}
	}
	probeTestAssertRole(t, GenerateCapability, result.Generate, probeVerified)
	probeTestAssertRole(t, DecideCapability, result.Decide, probeUnverified)
	probeTestAssertRole(t, VisionCapability, result.Vision, probeVerified)

	format := openAIResponsesTextFormat(t, fake.request(1))
	if format["type"] != "json_schema" || format["name"] != "vilox_action" || format["strict"] != true {
		t.Fatalf("rejected decide request format = %#v, want strict vilox_action json_schema", format)
	}
}

func TestProbeOpenAIResponsesDecideActionEnvelopeOutcomes(t *testing.T) {
	cases := []struct {
		name       string
		content    string
		wantStatus string
		wantCode   string
	}{
		{
			name: "valid action taps the enabled candidate", content: probeTestWireDecide(t, probeTestDecideNative),
			wantStatus: probeVerified,
		},
		{
			name: "legacy probe envelope rejected", content: `{"choice":"c"}`,
			wantStatus: probeUnverified, wantCode: "MODEL_OUTPUT_INVALID",
		},
		{
			name: "wrong action type", content: probeTestWireDecide(t, `{"type":"done","method":"","params":{},"text":"Selected.","result":{},"reason":""}`),
			wantStatus: probeUnverified, wantCode: "MODEL_OUTPUT_INVALID",
		},
		{
			name: "minimal old schema object rejected", content: `{"type":"tool"}`,
			wantStatus: probeUnverified, wantCode: "MODEL_OUTPUT_INVALID",
		},
		{
			name: "missing text", content: probeTestWireDecide(t, `{"type":"tool","method":"device.act","params":{"action":"tap","nodeRef":42},"result":{},"reason":""}`),
			wantStatus: probeUnverified, wantCode: "MODEL_OUTPUT_INVALID",
		},
		{
			name: "missing result", content: probeTestWireDecide(t, `{"type":"tool","method":"device.act","params":{"action":"tap","nodeRef":42},"text":"Selected.","reason":""}`),
			wantStatus: probeUnverified, wantCode: "MODEL_OUTPUT_INVALID",
		},
		{
			name: "params as native object rejected", content: probeTestDecideNative,
			wantStatus: probeUnverified, wantCode: "MODEL_OUTPUT_INVALID",
		},
		{
			name: "params string not valid JSON rejected", content: `{"type":"tool","method":"device.act","params":"{not json","text":"Selected.","result":"{}","reason":""}`,
			wantStatus: probeUnverified, wantCode: "MODEL_OUTPUT_INVALID",
		},
		{
			name: "params string encoding an array rejected", content: `{"type":"tool","method":"device.act","params":"[1,2]","text":"Selected.","result":"{}","reason":""}`,
			wantStatus: probeUnverified, wantCode: "MODEL_OUTPUT_INVALID",
		},
		{
			name: "wrong target", content: probeTestWireDecide(t, `{"type":"tool","method":"device.act","params":{"action":"tap","nodeRef":23},"text":"Selected.","result":{},"reason":""}`),
			wantStatus: probeUnverified, wantCode: probeResponseMismatch,
		},
		{
			name: "fenced action", content: "```json\n{\"type\":\"tool\",\"method\":\"device.act\",\"params\":\"{}\",\"text\":\"Selected.\",\"result\":\"{}\",\"reason\":\"\"}\n```",
			wantStatus: probeUnverified, wantCode: "MODEL_OUTPUT_INVALID",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			answers := probeTestVerifiedAnswers()
			answers[1] = tc.content
			fake := newProbeTestServer(t, func(index int) (int, string) {
				if index >= len(answers) {
					return http.StatusInternalServerError, `{}`
				}
				return http.StatusOK, probeTestResponsesResponse(t, answers[index])
			})
			fixture := newProbeTestFixtureWithProtocol(t, "openai-responses", fake.server.URL)
			result, err := fixture.gateway.Probe(context.Background(), fixture.workspace, "probe")
			if err != nil {
				t.Fatalf("Probe: %v", err)
			}
			if fake.count() != 5 || len(result.Checks) != 5 {
				t.Fatalf("requests = %d, checks = %d, want 5 and 5", fake.count(), len(result.Checks))
			}
			check := result.Checks[1]
			if check.Status != tc.wantStatus || check.ErrorCode != tc.wantCode {
				t.Fatalf("decide check = %s %s %q, want %s %s", check.Status, check.ErrorCode, check.Message, tc.wantStatus, tc.wantCode)
			}
			for index, other := range result.Checks {
				if index == 1 {
					continue
				}
				if other.Status != probeVerified || other.ErrorCode != "" {
					t.Fatalf("check %d = %s %s %q, want verified", index, other.Status, other.ErrorCode, other.Message)
				}
			}
			probeTestAssertRole(t, GenerateCapability, result.Generate, probeVerified)
			probeTestAssertRole(t, DecideCapability, result.Decide, tc.wantStatus)
			probeTestAssertRole(t, VisionCapability, result.Vision, probeVerified)
			format := openAIResponsesTextFormat(t, fake.request(1))
			if format["type"] != "json_schema" || format["strict"] != true {
				t.Fatalf("decide request format = %#v, want strict json_schema", format)
			}
		})
	}
}
