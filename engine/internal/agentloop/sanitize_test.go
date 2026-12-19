package agentloop

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/model"
)

func TestScreenTextRedactsBeforeTruncating(t *testing.T) {
	out := screenText("password=super-secret-value\n" + strings.Repeat("x", 130))
	if strings.Contains(out, "super-secret-value") {
		t.Fatalf("screenText leaked password: %q", out)
	}
	if !strings.Contains(out, "[redacted]") {
		t.Fatalf("screenText did not mark redaction: %q", out)
	}
	if !strings.HasSuffix(out, "…") {
		t.Fatalf("screenText did not truncate after redaction: %q", out)
	}
	if got := screenText("  Sign in  "); got != "Sign in" {
		t.Fatalf("screenText changed benign text: %q", got)
	}
}

func TestSanitizeResultRedactsVisibleFieldsAndLocators(t *testing.T) {
	input := map[string]any{
		"text":   "Welcome",
		"label":  "Bearer label-secret",
		"source": "/workspace/case.vilox.ts",
		"body": map[string]any{
			"user":     "alice",
			"password": "body-secret",
		},
		"selector": map[string]any{
			"kind":     "descendant",
			"ancestor": map[string]any{"id": "form-password"},
			"locator":  map[string]any{"text": "password=selector-secret"},
		},
		"selectors": []any{
			map[string]any{"kind": "css", "value": "#password"},
		},
		"url": "https://url-owner:SYNTHETIC_CREDENTIAL_MARKER@example.com/reset/token=path-secret?page=2&token=query-secret#frag-secret",
		"arguments": map[string]any{
			"page":   "2",
			"token":  "arg-secret",
			"nested": map[string]any{"sig": "sig-secret"},
		},
		"inputTokens": 42,
		"apiKeySet":   true,
		"note":        "plain diagnostic",
	}
	out, ok := sanitizeResult(input).(map[string]any)
	if !ok {
		t.Fatalf("sanitizeResult root type = %T", sanitizeResult(input))
	}
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatalf("marshal sanitized result: %v", err)
	}
	for _, secret := range []string{
		"label-secret", "body-secret", "selector-secret", "path-secret", "query-secret",
		"frag-secret", "arg-secret", "sig-secret", "url-owner", "SYNTHETIC_CREDENTIAL_MARKER",
	} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("sanitized result still contains %q: %s", secret, raw)
		}
	}
	if out["text"] != "Welcome" || out["source"] != "/workspace/case.vilox.ts" || out["note"] != "plain diagnostic" {
		t.Fatalf("benign fields changed: %#v", out)
	}
	if tokens, ok := contracts.JSONInteger(out["inputTokens"]); !ok || tokens != 42 || out["apiKeySet"] != true {
		t.Fatalf("diagnostic fields changed: %#v", out)
	}
	body := out["body"].(map[string]any)
	if body["user"] != "alice" || body["password"] != "[redacted]" {
		t.Fatalf("body redaction changed: %#v", body)
	}
	selector := out["selector"].(map[string]any)
	locator := selector["locator"].(map[string]any)
	if locator["text"] != "password=[redacted]" {
		t.Fatalf("nested locator was not redacted: %#v", locator)
	}
	if ancestor := selector["ancestor"].(map[string]any); ancestor["id"] != "form-password" {
		t.Fatalf("benign locator identity changed: %#v", ancestor)
	}
	if got := out["selectors"].([]any)[0].(map[string]any)["value"]; got != "#password" {
		t.Fatalf("benign CSS selector changed: %#v", got)
	}
	url := out["url"].(string)
	if !strings.Contains(url, "page=2") || !strings.Contains(url, "token=[redacted]") {
		t.Fatalf("URL diagnostics lost: %q", url)
	}
	arguments := out["arguments"].(map[string]any)
	if arguments["page"] != "2" || arguments["token"] != "[redacted]" {
		t.Fatalf("query arguments redaction changed: %#v", arguments)
	}
	if nested := arguments["nested"].(map[string]any); nested["sig"] != "[redacted]" {
		t.Fatalf("nested query secret survived: %#v", nested)
	}
}

func TestProjectFlowRedactsHostPathErrorAndFallback(t *testing.T) {
	direct := map[string]any{
		"flowId":    "flow-1",
		"lifecycle": "complete",
		"host":      "api.example.com?token=host-secret",
		"path":      "/v1/orders/access_token=path-secret",
		"error":     "Bearer error-secret",
		"method":    "GET",
	}
	out := sanitizeResult(direct).(map[string]any)
	raw, _ := json.Marshal(out)
	for _, secret := range []string{"host-secret", "path-secret", "error-secret"} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("flow projection leaked %q: %s", secret, raw)
		}
	}
	if !strings.Contains(out["host"].(string), "api.example.com") || !strings.Contains(out["path"].(string), "[redacted]") {
		t.Fatalf("flow diagnostics lost: %#v", out)
	}
	if out["error"] != "Bearer [redacted]" || out["method"] != "GET" {
		t.Fatalf("flow error/method changed: %#v", out)
	}

	fallback := map[string]any{
		"flowId":    "flow-2",
		"lifecycle": "complete",
		"method":    "POST",
		"url":       "https://url-owner:SYNTHETIC_CREDENTIAL_MARKER@api.example.com/v1/access_token=path-secret?page=2&token=query-secret",
	}
	out = sanitizeResult(fallback).(map[string]any)
	raw, _ = json.Marshal(out)
	for _, secret := range []string{"url-owner", "SYNTHETIC_CREDENTIAL_MARKER", "path-secret", "query-secret"} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("flow fallback leaked %q: %s", secret, raw)
		}
	}
	if out["host"] != "api.example.com" ||
		!strings.Contains(out["path"].(string), "access_token=") ||
		!strings.Contains(out["path"].(string), "redacted") {
		t.Fatalf("flow fallback host/path = %#v", out)
	}
}

func TestToolCallMarshalJSONRedactsObservedFieldsWithoutMutation(t *testing.T) {
	call := ToolCall{
		ID:     "call_1",
		Method: "device.observe",
		Status: "done",
		Params: json.RawMessage(`{"text":"password=param-secret","selector":{"text":"token=selector-secret"},"source":"Bearer source-secret"}`),
		Result: json.RawMessage(`{"title":"Bearer result-secret","page":2}`),
		Error:  "authorization: error-secret",
		Observed: []observedText{
			{Ref: 1, ID: "node", Text: "password=observed-secret"},
			{Ref: 2, ID: "ok", Text: "Welcome"},
		},
	}
	raw, err := json.Marshal(call)
	if err != nil {
		t.Fatalf("marshal tool call: %v", err)
	}
	for _, secret := range []string{"param-secret", "selector-secret", "source-secret", "result-secret", "error-secret", "observed-secret"} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("tool call serialization leaked %q: %s", secret, raw)
		}
	}
	if !strings.Contains(string(raw), "Welcome") || !strings.Contains(string(raw), `"page":2`) {
		t.Fatalf("tool call lost useful fields: %s", raw)
	}
	if call.Observed[0].Text != "password=observed-secret" {
		t.Fatalf("MarshalJSON mutated observed text: %q", call.Observed[0].Text)
	}
}

func TestToolCallMarshalJSONRedactsMalformedRawMessage(t *testing.T) {
	call := ToolCall{
		ID:     "call_bad",
		Method: "device.observe",
		Status: "done",
		Params: json.RawMessage("password=raw-param-secret"),
		Result: json.RawMessage("token: raw-result-secret"),
	}
	raw, err := json.Marshal(call)
	if err != nil {
		t.Fatalf("marshal malformed raw message: %v", err)
	}
	if strings.Contains(string(raw), "raw-param-secret") || strings.Contains(string(raw), "raw-result-secret") {
		t.Fatalf("malformed raw fields leaked secrets: %s", raw)
	}
}

func TestMessageAndLoopPromptRedactTextResultAndApproval(t *testing.T) {
	session := Session{
		ID:          "agent_redact",
		WorkspaceID: "ws-redact",
		Target:      Target{WorkspaceID: "ws-redact"},
		Status:      StatusPlanning,
		Turn:        1,
		Step:        0,
		StepBudget:  24,
		Messages: []Message{
			{Turn: 1, ID: "msg_1", Role: MessageUser, Text: "my password=message-secret"},
			{Turn: 1, ID: "msg_2", Role: MessageTool, Text: "Authorization: Bearer text-secret", Data: map[string]any{"note": "token=data-secret"}},
		},
		Result: map[string]any{"summary": "token=result-secret", "tokenCount": 12},
		Pending: &Approval{
			ID:     "approval_1",
			Kind:   "answer",
			Reason: "password=reason-secret",
			Params: json.RawMessage(`{"text":"password=pending-secret"}`),
			Data:   map[string]any{"note": "Bearer approval-secret"},
		},
	}
	prompt := loopPrompt(session, model.GenerateCapability, nil)
	for _, secret := range []string{
		"message-secret", "text-secret", "data-secret", "result-secret",
		"reason-secret", "pending-secret", "approval-secret",
	} {
		if strings.Contains(prompt, secret) {
			t.Errorf("loop prompt leaked %q: %s", secret, prompt)
		}
	}
	if !strings.Contains(prompt, `"tokenCount":12`) {
		t.Fatalf("loop prompt lost diagnostic token count: %s", prompt)
	}
	if session.Pending.Reason != "password=reason-secret" ||
		!strings.Contains(string(session.Pending.Params), "pending-secret") ||
		session.Pending.Data["note"] != "Bearer approval-secret" {
		t.Fatalf("loopPrompt mutated approval state: %#v", session.Pending)
	}
	if session.Result["summary"] != "token=result-secret" || session.Messages[0].Text != "my password=message-secret" {
		t.Fatalf("loopPrompt mutated session state: %#v", session)
	}
	messageRaw, err := json.Marshal(session.Messages[0])
	if err != nil {
		t.Fatalf("marshal message: %v", err)
	}
	if strings.Contains(string(messageRaw), "message-secret") || !strings.Contains(string(messageRaw), "[redacted]") {
		t.Fatalf("message serialization did not redact text: %s", messageRaw)
	}
}

func TestLiveScreenModelViewAndObservedTextProtectEditableNodes(t *testing.T) {
	screen := &liveScreen{
		ObservationID: "obs-1",
		DeviceID:      "dev-1",
		AppID:         "app-1",
		Nodes: []screenNode{
			{Ref: 1, ID: "title", Text: "Welcome", Label: "Welcome", Enabled: true},
			{Ref: 2, ID: "public", Text: "token=public-secret", Label: "password=label-secret", TextTail: "password=tail-secret", Enabled: true, Editable: true, InputProtection: "public"},
			{Ref: 3, ID: "unknown", Text: "unknown-secret", Label: "unknown-label", Enabled: true, Editable: true, InputProtection: "unknown"},
			{Ref: 4, ID: "protected", Text: "protected-secret", Label: "protected-label", Enabled: true, Editable: true, Protected: true, InputProtection: "protected"},
			{Ref: 5, ID: "legacy", Text: "legacy-secret", Label: "legacy-label", Enabled: true, Editable: true},
			{Ref: 6, ID: "status", Text: "Deployment succeeded", Enabled: true},
		},
	}
	view := screen.modelView()
	if view == nil {
		t.Fatal("modelView returned nil")
	}
	publicNode, ok := view.Nodes[1].(screenNode)
	if !ok {
		t.Fatalf("public node view type = %T", view.Nodes[1])
	}
	if publicNode.Text != "token=[redacted]" || publicNode.Label != "password=[redacted]" || publicNode.TextTail != "password=[redacted]" {
		t.Fatalf("public node model projection not redacted: %#v", publicNode)
	}
	for index, wantProtection := range map[int]string{2: "unknown", 3: "protected", 4: "unknown"} {
		redacted, ok := view.Nodes[index].(redactedScreenNode)
		if !ok {
			t.Fatalf("node %d view type = %T, want redactedScreenNode", index, view.Nodes[index])
		}
		if redacted.InputProtection != wantProtection || redacted.Ref != index+1 {
			t.Fatalf("node %d redacted metadata = %#v", index, redacted)
		}
	}
	rawView, err := json.Marshal(view)
	if err != nil {
		t.Fatalf("marshal screen model view: %v", err)
	}
	for _, secret := range []string{"public-secret", "label-secret", "tail-secret", "unknown-secret", "unknown-label", "protected-secret", "protected-label", "legacy-secret", "legacy-label"} {
		if strings.Contains(string(rawView), secret) {
			t.Errorf("screen model view leaked %q: %s", secret, rawView)
		}
	}
	for _, hiddenID := range []string{`"id":"unknown"`, `"id":"protected"`, `"id":"legacy"`} {
		if strings.Contains(string(rawView), hiddenID) {
			t.Errorf("protected node exposed id %s: %s", hiddenID, rawView)
		}
	}
	if !strings.Contains(string(rawView), "Welcome") || !strings.Contains(string(rawView), "Deployment succeeded") {
		t.Fatalf("screen model view lost public text: %s", rawView)
	}

	observed := screen.observedText()
	observedIDs := map[string]bool{}
	for _, item := range observed {
		observedIDs[item.ID] = true
	}
	for _, want := range []string{"title", "public", "status"} {
		if !observedIDs[want] {
			t.Errorf("observedText missing %q: %#v", want, observed)
		}
	}
	for _, hidden := range []string{"unknown", "protected", "legacy"} {
		if observedIDs[hidden] {
			t.Errorf("observedText exposed protected/unknown node %q: %#v", hidden, observed)
		}
	}
}

func TestSelectorsAvoidSensitiveText(t *testing.T) {
	screen := &liveScreen{Nodes: []screenNode{
		{Ref: 1, ID: "field-1", Text: "password=[redacted]", Enabled: true},
		{Ref: 2, Text: "password=[redacted]", Enabled: true},
		{Ref: 3, ID: "sign-in", Text: "Sign in", Enabled: true},
		{Ref: 4, Text: "Continue", Enabled: true},
	}}
	selector, err := screen.selector(1)
	if err != nil || selector["id"] != "field-1" || selector["text"] != nil {
		t.Fatalf("sensitive native selector = %#v, %v", selector, err)
	}
	if _, err := screen.selector(2); err == nil || err.Error() != "AGENT_NODE_NEEDS_ANCHOR" {
		t.Fatalf("unaddressable sensitive node error = %v", err)
	}
	selector, err = screen.selector(3)
	if err != nil || selector["id"] != "sign-in" || selector["text"] != nil {
		t.Fatalf("benign native ID selector = %#v, %v", selector, err)
	}
	selector, err = screen.selector(4)
	if err != nil || selector["text"] != "Continue" || selector["id"] != nil {
		t.Fatalf("benign native text fallback = %#v, %v", selector, err)
	}

	web := &webScreen{Nodes: []webNode{
		{Ref: 1, ID: "pw", Text: "password=[redacted]", TextTruncated: true, Enabled: true, Visible: true},
		{Ref: 2, Text: "password=[redacted]", TextTruncated: true, Enabled: true, Visible: true},
		{Ref: 3, Text: "Sign in", Enabled: true, Visible: true},
	}}
	webSelector, err := web.selector(1)
	if err != nil || len(webSelector.Steps) != 1 || webSelector.Steps[0].Value != "#pw" {
		t.Fatalf("sensitive web selector = %#v, %v", webSelector, err)
	}
	if _, err := web.selector(2); err == nil || err.Error() != "AGENT_NODE_NEEDS_ANCHOR" {
		t.Fatalf("unaddressable sensitive web node error = %v", err)
	}
	webSelector, err = web.selector(3)
	if err != nil || len(webSelector.Steps) != 1 || webSelector.Steps[0].Kind != "text" || webSelector.Steps[0].Value != "Sign in" {
		t.Fatalf("benign web selector = %#v, %v", webSelector, err)
	}
}

func TestWebScreenModelViewAndAddressRedaction(t *testing.T) {
	screen := &webScreen{
		Title: "password=title-secret",
		Binding: contracts.WebBinding{
			URL: "https://url-owner:SYNTHETIC_CREDENTIAL_MARKER@example.com/app?token=query-marker",
		},
		Nodes: []webNode{
			{Ref: 1, ID: "welcome", Text: "Welcome", Enabled: true, Visible: true},
			{Ref: 2, ID: "secret-label", Text: "password=node-secret", Enabled: true, Visible: true},
			{Ref: 3, ID: "editable", Text: "editable-secret", Enabled: true, Editable: true, Visible: true},
			{Ref: 4, ID: "protected", Text: "protected-secret", Enabled: true, Protected: true, Visible: true},
		},
	}
	view := screen.modelView()
	if view.Title != "password=[redacted]" {
		t.Fatalf("web title not redacted: %q", view.Title)
	}
	if strings.Contains(view.Binding.URL, "url-owner") || strings.Contains(view.Binding.URL, "SYNTHETIC_CREDENTIAL_MARKER") ||
		strings.Contains(view.Binding.URL, "query-marker") || !strings.Contains(view.Binding.URL, "example.com") {
		t.Fatalf("web binding URL leaked secrets: %q", view.Binding.URL)
	}
	if view.Nodes[0].Text != "Welcome" {
		t.Fatalf("benign web text changed: %q", view.Nodes[0].Text)
	}
	if view.Nodes[1].Text != "password=[redacted]" || !view.Nodes[1].TextTruncated {
		t.Fatalf("redacted web text = %#v", view.Nodes[1])
	}
	if view.Nodes[2].Text != "" || view.Nodes[3].Text != "" {
		t.Fatalf("editable/protected web text leaked: %#v %#v", view.Nodes[2], view.Nodes[3])
	}
	rawView, err := json.Marshal(view)
	if err != nil {
		t.Fatalf("marshal web model view: %v", err)
	}
	for _, secret := range []string{"title-secret", "url-owner", "SYNTHETIC_CREDENTIAL_MARKER", "query-marker", "node-secret", "editable-secret", "protected-secret"} {
		if strings.Contains(string(rawView), secret) {
			t.Errorf("web model view leaked %q: %s", secret, rawView)
		}
	}

	address, fragment := webAddressView("https://url-owner:SYNTHETIC_CREDENTIAL_MARKER@example.com/reset/access_token=path-marker?page=2&token=synthetic-query#Bearer%20fragment-marker")
	if strings.Contains(address, "url-owner") || strings.Contains(address, "SYNTHETIC_CREDENTIAL_MARKER") ||
		strings.Contains(address, "path-marker") || strings.Contains(address, "synthetic-query") ||
		strings.Contains(address, "fragment-marker") {
		t.Fatalf("web address leaked secrets: %q", address)
	}
	if fragment != "" {
		t.Fatalf("sensitive fragment survived: %q", fragment)
	}
	if !strings.Contains(address, "example.com") || !strings.Contains(address, "access_token=") ||
		!strings.Contains(address, "redacted") || !strings.Contains(address, "page=") ||
		strings.Contains(address, "page=2") {
		t.Fatalf("web address lost safe diagnostics: %q", address)
	}
	address, fragment = webAddressView("https://example.com/orders#section-1")
	if address != "https://example.com/orders" || fragment != "section-1" {
		t.Fatalf("safe fragment changed: %q #%q", address, fragment)
	}
}

func TestDescribeObservationStoresPlainDescriptionAndGrounding(t *testing.T) {
	const evidenceID = "ev_grounding"
	service := &Service{
		DescribeScreen: func(ctx context.Context, workspace, owner, id, question string) (string, error) {
			if workspace != "ws-grounding" || owner != "agent_grounding" || id != evidenceID || question != "What controls are visible?" {
				t.Fatalf("DescribeScreen args = %q %q %q %q", workspace, owner, id, question)
			}
			return string(encode(map[string]any{
				"description": "Orders screen",
				"evidenceRef": evidenceID,
				"regions": []any{
					map[string]any{"label": "Orders heading", "box": []any{40, 20, 400, 90}},
				},
			})), nil
		},
	}
	session := Session{ID: "agent_grounding", WorkspaceID: "ws-grounding", Screen: &liveScreen{}}
	result := map[string]any{"screenshot": map[string]any{"evidenceId": evidenceID, "bytes": 12}}
	if err := service.describeObservation(
		context.Background(), session, result, []EvidenceRef{{Kind: "screenshot", Ref: evidenceID}}, "What controls are visible?",
	); err != nil {
		t.Fatalf("describeObservation: %v", err)
	}
	if result["description"] != "Orders screen" {
		t.Fatalf("description = %#v, want plain string", result["description"])
	}
	stored, ok := sanitizeResult(result).(map[string]any)
	if !ok {
		t.Fatal("sanitizeResult returned a non-object")
	}
	if stored["description"] != "Orders screen" {
		t.Fatalf("stored description = %#v", stored["description"])
	}
	grounding, ok := stored["grounding"].(map[string]any)
	if !ok {
		t.Fatalf("stored grounding = %#v", stored["grounding"])
	}
	if grounding["evidenceRef"] != evidenceID {
		t.Fatalf("stored evidenceRef = %#v", grounding["evidenceRef"])
	}
	regions, ok := grounding["regions"].([]any)
	if !ok || len(regions) != 1 {
		t.Fatalf("stored regions = %#v", grounding["regions"])
	}
	region, _ := regions[0].(map[string]any)
	if region["label"] != "Orders heading" {
		t.Fatalf("stored region = %#v", region)
	}

	raw, err := json.Marshal(stored)
	if err != nil {
		t.Fatalf("marshal stored result: %v", err)
	}
	if strings.Contains(string(raw), `{\"description\"`) {
		t.Fatalf("stored description is still encoded JSON: %s", raw)
	}

	invalid := &Service{DescribeScreen: func(context.Context, string, string, string, string) (string, error) {
		return "not-json", nil
	}}
	unchanged := map[string]any{"screenshot": map[string]any{"evidenceId": evidenceID}}
	err = invalid.describeObservation(
		context.Background(), session, unchanged, []EvidenceRef{{Kind: "screenshot", Ref: evidenceID}}, "Describe",
	)
	if err == nil || err.Error() != "MODEL_SCREEN_DESCRIPTION_INVALID" {
		t.Fatalf("invalid grounding error = %v", err)
	}
	if _, ok := unchanged["description"]; ok {
		t.Fatalf("invalid grounding mutated description: %#v", unchanged)
	}
	if _, ok := unchanged["grounding"]; ok {
		t.Fatalf("invalid grounding mutated grounding: %#v", unchanged)
	}
}

func TestDescribeObservationRefusesProtectedScreens(t *testing.T) {
	for _, screen := range []*liveScreen{{Protected: true}, {ValuesRedacted: true}} {
		called := false
		service := &Service{DescribeScreen: func(context.Context, string, string, string, string) (string, error) {
			called = true
			return string(encode(map[string]any{"description": "Private screen", "evidenceRef": "ev_shot"})), nil
		}}
		result := map[string]any{}
		err := service.describeObservation(
			context.Background(),
			Session{ID: "agent_protected", WorkspaceID: "ws-grounding", Screen: screen},
			result,
			[]EvidenceRef{{Kind: "screenshot", Ref: "ev_shot"}},
			"Describe",
		)
		if err == nil || err.Error() != "AGENT_PROTECTED_SCREEN" {
			t.Fatalf("protected screen error = %v, want AGENT_PROTECTED_SCREEN", err)
		}
		if called {
			t.Fatal("protected screen reached DescribeScreen")
		}
		if _, ok := result["description"]; ok {
			t.Fatalf("protected screen leaked description: %#v", result)
		}
		if _, ok := result["grounding"]; ok {
			t.Fatalf("protected screen leaked grounding: %#v", result)
		}
	}
}

func TestScreenGroundingPreservesValidatedRegionBudget(t *testing.T) {
	regions := make([]model.ScreenGroundingRegion, model.MaxScreenGroundingRegions)
	for index := range regions {
		regions[index] = model.ScreenGroundingRegion{Label: "Row", Box: []float64{0, 0, 10, 10}}
	}
	result := map[string]any{
		"description": "Grid, token=region-secret",
		"grounding": map[string]any{
			"evidenceRef": "ev_shot",
			"regions":     regions,
		},
	}
	stored := sanitizeResult(result).(map[string]any)
	if stored["description"] != "Grid, token=[redacted]" {
		t.Fatalf("sanitized description = %#v", stored["description"])
	}
	grounding := stored["grounding"].(map[string]any)
	got, ok := grounding["regions"].([]any)
	if !ok || len(got) != model.MaxScreenGroundingRegions {
		t.Fatalf("sanitized regions = %d, want %d", len(got), model.MaxScreenGroundingRegions)
	}
	raw, err := json.Marshal(stored)
	if err != nil {
		t.Fatalf("marshal sanitized grounding: %v", err)
	}
	if strings.Contains(string(raw), "region-secret") || strings.Contains(string(raw), "[truncated:items]") {
		t.Fatalf("sanitized grounding changed validated regions: %s", raw)
	}

	extra := append(append([]model.ScreenGroundingRegion(nil), regions...), model.ScreenGroundingRegion{
		Label: "Extra", Box: []float64{0, 0, 10, 10},
	})
	result["grounding"] = map[string]any{"evidenceRef": "ev_shot", "regions": extra}
	stored = sanitizeResult(result).(map[string]any)
	got = stored["grounding"].(map[string]any)["regions"].([]any)
	if len(got) != model.MaxScreenGroundingRegions+1 || got[model.MaxScreenGroundingRegions] != "[truncated:items]" {
		t.Fatalf("overflow grounding regions = %#v", got)
	}
}

func TestLiveHistorySummarizesScreenGrounding(t *testing.T) {
	regions := []any{map[string]any{"label": "Orders heading", "box": []any{40, 20, 400, 90}}}
	newResult := encode(map[string]any{
		"description": "Orders screen",
		"grounding": map[string]any{
			"evidenceRef": "ev_shot",
			"regions":     regions,
		},
		"screenshot":    map[string]any{"evidenceId": "ev_shot", "bytes": 123},
		"visibleLayers": []any{"layer-a"},
	})
	call := ToolCall{ID: "call_1", Method: "device.observe", Status: "done", Result: newResult}
	history := liveHistory([]ToolCall{call}, map[string]int{})
	if len(history) != 1 {
		t.Fatalf("liveHistory calls = %d, want 1", len(history))
	}
	summary := decode(history[0].Result)
	if summary["description"] != "Orders screen" {
		t.Fatalf("liveHistory description = %#v", summary["description"])
	}
	if _, leaked := summary["screenshot"]; leaked {
		t.Fatalf("liveHistory retained screenshot metadata: %#v", summary)
	}
	grounding, ok := summary["grounding"].(map[string]any)
	if !ok {
		t.Fatalf("liveHistory grounding = %#v", summary["grounding"])
	}
	if _, leaked := grounding["evidenceRef"]; leaked {
		t.Fatalf("liveHistory exposed evidenceRef: %#v", grounding)
	}
	if got, ok := grounding["regions"].([]any); !ok || len(got) != 1 {
		t.Fatalf("liveHistory regions = %#v", grounding["regions"])
	}

	legacyDescription := string(encode(map[string]any{
		"description": "Orders screen",
		"evidenceRef": "ev_shot",
		"regions":     regions,
	}))
	legacy := ToolCall{
		ID: "call_2", Method: "device.observe", Status: "done",
		Result: encode(map[string]any{
			"description": legacyDescription,
			"screenshot":  map[string]any{"evidenceId": "ev_shot", "bytes": 123},
		}),
	}
	history = liveHistory([]ToolCall{legacy}, map[string]int{})
	if len(history) != 1 {
		t.Fatalf("legacy liveHistory calls = %d, want 1", len(history))
	}
	summary = decode(history[0].Result)
	if summary["description"] != "Orders screen" {
		t.Fatalf("legacy liveHistory description = %#v", summary["description"])
	}
	grounding, ok = summary["grounding"].(map[string]any)
	if !ok {
		t.Fatalf("legacy liveHistory grounding = %#v", summary["grounding"])
	}
	if _, leaked := grounding["evidenceRef"]; leaked {
		t.Fatalf("legacy liveHistory exposed evidenceRef: %#v", grounding)
	}

	trimmed := trimCalls([]ToolCall{legacy})
	if len(trimmed) != 1 {
		t.Fatalf("trimCalls returned %d calls", len(trimmed))
	}
	readback := decode(trimmed[0].Result)
	if readback["description"] != "Orders screen" {
		t.Fatalf("trimCalls description = %#v", readback["description"])
	}
	readbackGrounding, ok := readback["grounding"].(map[string]any)
	if !ok || readbackGrounding["evidenceRef"] != "ev_shot" {
		t.Fatalf("trimCalls did not normalize grounding: %#v", readback)
	}
	if got, ok := readbackGrounding["regions"].([]any); !ok || len(got) != 1 {
		t.Fatalf("trimCalls regions = %#v", readbackGrounding["regions"])
	}
}
