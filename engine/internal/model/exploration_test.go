package model

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/errs"
)

func encodeJSONString(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("encode json: %v", err)
	}
	return string(raw)
}

func (f *modelGatewayFixture) reconfigure(t *testing.T, endpoint string) {
	t.Helper()
	current, err := f.gateway.Configuration(context.Background(), f.workspace)
	if err != nil {
		t.Fatalf("read model configuration: %v", err)
	}
	_, err = f.gateway.Configure(context.Background(), f.workspace, current.Revision, []Config{{
		WorkspaceID: f.workspace, ConnectionID: "stub", Provider: "local", Protocol: "chat-completions",
		Endpoint: endpoint, Model: "stub-model",
	}}, map[string]string{"generate": "stub", "decide": "stub", "vision": "stub"})
	if err != nil {
		t.Fatalf("configure model: %v", err)
	}
}

func TestDescribeScreenReturnsValidatedGroundingAndRedactsOutput(t *testing.T) {
	fixture := newModelGatewayFixture(t)
	shot := fixture.put(t, "screenshot", testPNG(t))
	output := map[string]any{
		"description": "Orders screen, Authorization: Bearer secret-bearer, token at https://alice:secret-password@api.example.com/orders?token=secret-query&page=2",
		"evidenceRef": shot.EvidenceID,
		"regions": []any{
			map[string]any{"label": "  Orders heading  ", "box": []any{40, 20, 400, 90}},
			map[string]any{"label": "Submit", "box": []any{700, 800, 900, 860}},
		},
	}
	server := newLoopbackModelServer(t, func(map[string]any) (int, string) {
		return 200, chatCompletionResponse(encodeJSONString(t, output), "stop")
	})
	fixture.reconfigure(t, server.server.URL)

	question := "What controls are visible?"
	result, err := fixture.gateway.DescribeScreen(context.Background(), fixture.workspace, "owner", shot.EvidenceID, question)
	if err != nil {
		t.Fatalf("DescribeScreen: %v", err)
	}
	var grounded ScreenGrounding
	if err := json.Unmarshal([]byte(result), &grounded); err != nil {
		t.Fatalf("DescribeScreen did not return structured grounding JSON: %v\n%s", err, result)
	}
	if grounded.EvidenceRef != shot.EvidenceID {
		t.Fatalf("evidenceRef = %q, want %q", grounded.EvidenceRef, shot.EvidenceID)
	}
	wantDescription := "Orders screen, Authorization=[redacted], token at https://api.example.com/orders?token=[redacted]&page=2"
	if grounded.Description != wantDescription {
		t.Fatalf("description = %q, want %q", grounded.Description, wantDescription)
	}
	if len(grounded.Regions) != 2 {
		t.Fatalf("regions = %#v, want 2", grounded.Regions)
	}
	if grounded.Regions[0].Label != "Orders heading" || grounded.Regions[1].Label != "Submit" {
		t.Fatalf("region labels = %#v", grounded.Regions)
	}
	if len(grounded.Regions[0].Box) != 4 || grounded.Regions[0].Box[0] != 40 ||
		grounded.Regions[0].Box[3] != 90 {
		t.Fatalf("region box changed: %#v", grounded.Regions[0].Box)
	}
	for _, leaked := range []string{"secret-bearer", "secret-password", "secret-query", "alice"} {
		if strings.Contains(result, leaked) {
			t.Errorf("structured output leaked %q: %s", leaked, result)
		}
	}

	if server.count() != 1 {
		t.Fatalf("model calls = %d, want 1", server.count())
	}
	request := server.last(t)
	if !strings.Contains(string(request.raw), shot.EvidenceID) {
		t.Fatalf("model request omitted the supplied evidence ref: %s", request.raw)
	}
	messages, _ := request.body["messages"].([]any)
	if len(messages) < 2 {
		t.Fatalf("chat request missing messages: %#v", request.body)
	}
	user, _ := messages[1].(map[string]any)
	parts, _ := user["content"].([]any)
	if len(parts) < 2 {
		t.Fatalf("user request missing screenshot: %#v", user)
	}
	textPart, _ := parts[0].(map[string]any)
	if stringMapField(t, textPart, "text") != question {
		t.Fatalf("question was not preserved: %#v", textPart)
	}
	imagePart, _ := parts[1].(map[string]any)
	imageURL, _ := imagePart["image_url"].(map[string]any)
	wantImage := "data:image/png;base64," + base64.StdEncoding.EncodeToString(testPNG(t))
	if imageURL["url"] != wantImage {
		t.Fatalf("screenshot payload changed: got %v", imageURL["url"])
	}
}

func TestDescribeScreenGroundingReturnsTypedResult(t *testing.T) {
	fixture := newModelGatewayFixture(t)
	shot := fixture.put(t, "screenshot", testPNG(t))
	server := newLoopbackModelServer(t, func(map[string]any) (int, string) {
		return 200, chatCompletionResponse(encodeJSONString(t, map[string]any{
			"description": "Orders screen",
			"evidenceRef": shot.EvidenceID,
			"regions": []any{
				map[string]any{"label": "Orders heading", "box": []any{40, 20, 400, 90}},
			},
		}), "stop")
	})
	fixture.reconfigure(t, server.server.URL)
	grounding, err := fixture.gateway.DescribeScreenGrounding(
		context.Background(), fixture.workspace, "owner", shot.EvidenceID, "What is visible?",
	)
	if err != nil {
		t.Fatalf("DescribeScreenGrounding: %v", err)
	}
	if grounding.Description != "Orders screen" || grounding.EvidenceRef != shot.EvidenceID || len(grounding.Regions) != 1 {
		t.Fatalf("unexpected grounding: %#v", grounding)
	}
	if grounding.Regions[0].Label != "Orders heading" || len(grounding.Regions[0].Box) != 4 || grounding.Regions[0].Box[2] != 400 {
		t.Fatalf("unexpected region: %#v", grounding.Regions[0])
	}
}

func TestDescribeScreenAllowsDescriptionWithoutRegions(t *testing.T) {
	fixture := newModelGatewayFixture(t)
	shot := fixture.put(t, "screenshot", testPNG(t))
	server := newLoopbackModelServer(t, func(map[string]any) (int, string) {
		return 200, chatCompletionResponse(encodeJSONString(t, map[string]any{
			"description": "Sign in form", "evidenceRef": shot.EvidenceID,
		}), "stop")
	})
	fixture.reconfigure(t, server.server.URL)
	result, err := fixture.gateway.DescribeScreen(context.Background(), fixture.workspace, "owner", shot.EvidenceID, "Describe")
	if err != nil {
		t.Fatalf("DescribeScreen: %v", err)
	}
	grounded, err := ParseScreenGrounding(result, shot.EvidenceID)
	if err != nil {
		t.Fatal(err)
	}
	if grounded.Description != "Sign in form" || grounded.EvidenceRef != shot.EvidenceID || len(grounded.Regions) != 0 {
		t.Fatalf("unexpected grounding: %#v", grounded)
	}
}

func TestDescribeScreenRejectsInvalidGrounding(t *testing.T) {
	fixture := newModelGatewayFixture(t)
	shot := fixture.put(t, "screenshot", testPNG(t))
	ctx := context.Background()

	valid := func() map[string]any {
		return map[string]any{
			"description": "Visible screen", "evidenceRef": shot.EvidenceID,
			"regions": []any{map[string]any{"label": "Button", "box": []any{0, 0, 100, 100}}},
		}
	}
	withRegions := func(regions ...any) map[string]any {
		value := valid()
		value["regions"] = regions
		return value
	}
	region := func(label string, box ...any) any {
		return map[string]any{"label": label, "box": box}
	}
	manyRegions := make([]any, 33)
	for index := range manyRegions {
		manyRegions[index] = region("item", 0, 0, 1, 1)
	}
	cases := []struct {
		name   string
		output any
		raw    string
		code   string
	}{
		{name: "missing evidence ref", output: map[string]any{"description": "Visible"}, code: "MODEL_EVIDENCE_REF_OUT_OF_SCOPE"},
		{name: "empty evidence ref", output: map[string]any{"description": "Visible", "evidenceRef": ""}, code: "MODEL_EVIDENCE_REF_OUT_OF_SCOPE"},
		{name: "out of scope evidence ref", output: map[string]any{"description": "Visible", "evidenceRef": "ev_other"}, code: "MODEL_EVIDENCE_REF_OUT_OF_SCOPE"},
		{name: "empty description", output: map[string]any{"description": "   ", "evidenceRef": shot.EvidenceID}, code: "MODEL_SCREEN_DESCRIPTION_INVALID"},
		{name: "extra field", output: map[string]any{"description": "Visible", "evidenceRef": shot.EvidenceID, "confidence": 1}, code: "MODEL_SCREEN_DESCRIPTION_INVALID"},
		{name: "malformed json", raw: "not-json", code: "MODEL_SCREEN_DESCRIPTION_INVALID"},
		{name: "trailing json", raw: encodeJSONString(t, valid()) + `{"extra":true}`, code: "MODEL_SCREEN_DESCRIPTION_INVALID"},
		{name: "empty region label", output: withRegions(region("  ", 0, 0, 10, 10)), code: "MODEL_SCREEN_DESCRIPTION_INVALID"},
		{name: "short box", output: withRegions(region("Button", 0, 0, 10)), code: "MODEL_SCREEN_DESCRIPTION_INVALID"},
		{name: "long box", output: withRegions(region("Button", 0, 0, 10, 10, 20)), code: "MODEL_SCREEN_DESCRIPTION_INVALID"},
		{name: "negative coordinate", output: withRegions(region("Button", -1, 0, 10, 10)), code: "MODEL_SCREEN_DESCRIPTION_INVALID"},
		{name: "coordinate above range", output: withRegions(region("Button", 0, 0, 1001, 10)), code: "MODEL_SCREEN_DESCRIPTION_INVALID"},
		{name: "reversed x", output: withRegions(region("Button", 100, 0, 100, 10)), code: "MODEL_SCREEN_DESCRIPTION_INVALID"},
		{name: "reversed y", output: withRegions(region("Button", 0, 50, 10, 20)), code: "MODEL_SCREEN_DESCRIPTION_INVALID"},
		{name: "too many regions", output: withRegions(manyRegions...), code: "MODEL_SCREEN_DESCRIPTION_INVALID"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := tc.raw
			if raw == "" {
				raw = encodeJSONString(t, tc.output)
			}
			server := newLoopbackModelServer(t, func(map[string]any) (int, string) {
				return 200, chatCompletionResponse(raw, "stop")
			})
			fixture.reconfigure(t, server.server.URL)
			_, err := fixture.gateway.DescribeScreen(ctx, fixture.workspace, "owner", shot.EvidenceID, "Describe")
			if !errs.HasCode(err, tc.code) {
				t.Fatalf("DescribeScreen error = %v, want %s", err, tc.code)
			}
		})
	}

	maxRegions := make([]any, MaxScreenGroundingRegions)
	for index := range maxRegions {
		maxRegions[index] = region("item", 0, 0, 1, 1)
	}
	server := newLoopbackModelServer(t, func(map[string]any) (int, string) {
		value := valid()
		value["regions"] = maxRegions
		return 200, chatCompletionResponse(encodeJSONString(t, value), "stop")
	})
	fixture.reconfigure(t, server.server.URL)
	if _, err := fixture.gateway.DescribeScreen(ctx, fixture.workspace, "owner", shot.EvidenceID, "Describe"); err != nil {
		t.Fatalf("DescribeScreen rejected %d regions: %v", MaxScreenGroundingRegions, err)
	}
}

func TestParseScreenGroundingRejectsMismatchedEvidence(t *testing.T) {
	raw := encodeJSONString(t, map[string]any{
		"description": "Visible screen",
		"evidenceRef": "ev_other",
	})
	_, err := ParseScreenGrounding(raw, "ev_expected")
	if !errs.HasCode(err, "MODEL_EVIDENCE_REF_OUT_OF_SCOPE") {
		t.Fatalf("ParseScreenGrounding error = %v, want MODEL_EVIDENCE_REF_OUT_OF_SCOPE", err)
	}
}

func TestDescribeScreenEnforcesEvidencePolicy(t *testing.T) {
	fixture := newModelGatewayFixture(t)
	ctx := context.Background()
	shot := fixture.put(t, "screenshot", testPNG(t))
	tree := fixture.put(t, "tree", []byte(`[{"nodeId":"n1","text":"Visible","enabled":true,"bounds":[0,0,10,10]}]`))
	requestBody := fixture.put(t, "request_body", []byte("u511"))
	unknown := fixture.put(t, "document", []byte(`{"value":"u512"}`))
	server := newLoopbackModelServer(t, func(map[string]any) (int, string) {
		return 200, chatCompletionResponse(encodeJSONString(t, map[string]any{
			"description": "Visible", "evidenceRef": shot.EvidenceID,
		}), "stop")
	})
	fixture.reconfigure(t, server.server.URL)
	otherWorkspace := "workspace_model_gateway_other"
	if err := fixture.db.Put(ctx, "workspace", otherWorkspace, otherWorkspace, contracts.Workspace{
		WorkspaceID: otherWorkspace, Name: "other", Root: t.TempDir(),
		Apps: map[string]string{}, Policy: map[string]any{}, Evidence: map[string]any{},
	}); err != nil {
		t.Fatalf("put other workspace: %v", err)
	}
	if _, err := fixture.gateway.Configure(ctx, otherWorkspace, 0, []Config{{
		WorkspaceID: otherWorkspace, ConnectionID: "stub", Provider: "local", Protocol: "chat-completions",
		Endpoint: server.server.URL, Model: "stub-model",
	}}, map[string]string{"generate": "stub", "decide": "stub", "vision": "stub"}); err != nil {
		t.Fatalf("configure other workspace: %v", err)
	}
	cases := []struct {
		name       string
		workspace  string
		evidenceID string
		code       string
	}{
		{name: "tree kind denied", workspace: fixture.workspace, evidenceID: tree.EvidenceID, code: "MODEL_EVIDENCE_KIND_DENIED"},
		{name: "request body denied", workspace: fixture.workspace, evidenceID: requestBody.EvidenceID, code: "MODEL_EVIDENCE_POLICY_DENIED"},
		{name: "unknown kind denied", workspace: fixture.workspace, evidenceID: unknown.EvidenceID, code: "MODEL_EVIDENCE_KIND_DENIED"},
		{name: "other workspace denied", workspace: otherWorkspace, evidenceID: shot.EvidenceID, code: "MODEL_EVIDENCE_POLICY_DENIED"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := fixture.gateway.DescribeScreen(ctx, tc.workspace, "owner", tc.evidenceID, "Describe")
			if !errs.HasCode(err, tc.code) {
				t.Fatalf("DescribeScreen error = %v, want %s", err, tc.code)
			}
		})
	}
	if server.count() != 0 {
		t.Fatalf("denied evidence reached model %d times", server.count())
	}
}
