package agentloop

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/vilox-io/vilox/engine/internal/store"
)

func newDraftTestService(t *testing.T, session Session) (*Service, string) {
	t.Helper()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.DB.Close() })
	workspace := session.WorkspaceID
	if workspace == "" {
		workspace = "ws-draft-test"
	}
	if session.ID == "" {
		session.ID = "session-draft-test"
	}
	session.WorkspaceID = workspace
	if err := db.Put(context.Background(), sessionKind, session.ID, workspace, session); err != nil {
		t.Fatal(err)
	}
	return &Service{Store: db}, workspace
}

func draftTestParams(sessionID string, checks ...map[string]any) map[string]any {
	params := map[string]any{"sessionId": sessionID}
	if len(checks) > 0 {
		params["checks"] = checks
	}
	return params
}

func TestDraftReturnsProvenanceAndVisualCheck(t *testing.T) {
	session := Session{
		ID:    "session-draft-1",
		Title: "Checkout flow",
		Target: Target{
			AppID: "app.checkout",
			App:   "com.example.app",
		},
		Calls: []ToolCall{
			{
				ID: "call_obs1", Method: "device.observe", Status: "done",
				Evidence: []EvidenceRef{{Kind: "screenshot", Ref: "ev_shot1"}, {Kind: "tree", Ref: "ev_tree1"}},
				Observed: []observedText{{Ref: 1, ID: "cart", Text: "Cart"}},
				Result:   encode(map[string]any{"screenshot": "RAW_SCREENSHOT_PAYLOAD", "description": "RAW_MODEL_RESPONSE"}),
			},
			{
				ID: "call_tap", Method: "device.act", Status: "done",
				Params: encode(map[string]any{
					"action": "tap", "observationId": "call_obs1", "nodeRef": 1,
					"selector": map[string]any{"id": "cart"}, "expectedApp": "com.example.app",
				}),
			},
			{
				ID: "call_obs2", Method: "device.observe", Status: "done",
				Evidence: []EvidenceRef{{Kind: "screenshot", Ref: "ev_shot2"}, {Kind: "tree", Ref: "ev_tree2"}},
				Observed: []observedText{{Ref: 1, ID: "total", Text: "Total 42"}},
				Result:   encode(map[string]any{"screenshot": "RAW_SCREENSHOT_PAYLOAD", "description": "RAW_MODEL_RESPONSE"}),
			},
			{
				ID: "call_failed", Method: "device.act", Status: "failed",
				Params: encode(map[string]any{"action": "type", "text": "FAILED_CALL_SECRET"}),
				Error:  "FAILED_CALL_SECRET",
			},
		},
	}
	service, workspace := newDraftTestService(t, session)
	params := draftTestParams(session.ID,
		map[string]any{"observationId": "call_obs2", "nodeRef": 1, "condition": "text", "expected": "Total 42"},
		map[string]any{"observationId": "call_obs2", "condition": "visual", "expected": "The total is clearly visible without clipping"},
	)
	result, err := service.Draft(context.Background(), workspace, params)
	if err != nil {
		t.Fatalf("Draft: %v", err)
	}
	if result["verified"] != false || result["checkCount"] != 2 {
		t.Fatalf("draft summary = %#v", result)
	}
	source, _ := result["source"].(string)
	for _, want := range []string{
		`await context.agent.check("The total is clearly visible without clipping", "check2");`,
		`requires: {"check1":"ui","check2":"visual"}`,
		`toHaveText("Total 42")`,
	} {
		if !strings.Contains(source, want) {
			t.Fatalf("source missing %q:\n%s", want, source)
		}
	}
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("marshal draft result: %v", err)
	}
	for _, secret := range []string{"RAW_SCREENSHOT_PAYLOAD", "RAW_MODEL_RESPONSE", "FAILED_CALL_SECRET"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("draft leaked %q: %s", secret, raw)
		}
	}
	var decoded struct {
		Source     string          `json:"source"`
		Verified   bool            `json:"verified"`
		CheckCount int             `json:"checkCount"`
		Provenance draftProvenance `json:"provenance"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal draft result: %v", err)
	}
	if decoded.Verified || decoded.CheckCount != 2 || decoded.Source != source {
		t.Fatalf("decoded draft summary = %#v", decoded)
	}
	provenance := decoded.Provenance
	if provenance.SessionID != session.ID {
		t.Fatalf("provenance.sessionId = %q, want %q", provenance.SessionID, session.ID)
	}
	wantActions := []draftActionProvenance{{
		Step: 0, Operation: "tap", CallID: "call_tap", ObservationID: "call_obs1", NodeRef: 1,
	}}
	if !reflect.DeepEqual(provenance.Actions, wantActions) {
		t.Fatalf("provenance.actions = %#v, want %#v", provenance.Actions, wantActions)
	}
	wantObservations := []draftObservationProvenance{
		{ObservationID: "call_obs1", Method: "device.observe", EvidenceRefs: []string{"ev_shot1", "ev_tree1"}},
		{ObservationID: "call_obs2", Method: "device.observe", EvidenceRefs: []string{"ev_shot2", "ev_tree2"}},
	}
	if !reflect.DeepEqual(provenance.Observations, wantObservations) {
		t.Fatalf("provenance.observations = %#v, want %#v", provenance.Observations, wantObservations)
	}
	wantChecks := []draftCheckProvenance{
		{
			Step: 1, ObligationID: "check1", Condition: "text", ObservationID: "call_obs2", NodeRef: 1,
			AuthorSource: "author", EvidenceRefs: []string{"ev_shot2", "ev_tree2"},
		},
		{
			Step: 2, ObligationID: "check2", Condition: "visual", ObservationID: "call_obs2",
			AuthorSource: "author", EvidenceRefs: []string{"ev_shot2", "ev_tree2"},
		},
	}
	if !reflect.DeepEqual(provenance.Checks, wantChecks) {
		t.Fatalf("provenance.checks = %#v, want %#v", provenance.Checks, wantChecks)
	}
}

func TestDraftUsesStableIDAndKeepsRepeatedRowControlsScoped(t *testing.T) {
	screen := &liveScreen{
		ObservationID: "call_obs",
		DeviceID:      "device-1",
		AppID:         "dev.vilox.fixture",
		Nodes: []screenNode{
			{Ref: 1, ID: "lab-nav-dup", Text: "Duplicates", CaptionClass: "android.widget.TextView", Enabled: true, Clickable: true},
			{Ref: 2, ID: "lab-dup-shuffle", Text: "Shuffle ids", CaptionClass: "android.widget.TextView", Enabled: true, Clickable: true},
			{Ref: 3, ID: "lab-dup-row-7", Enabled: true},
			{Ref: 4, Parent: 3, ID: "lab-dup-delete-96688d01", Text: "删除", CaptionClass: "android.widget.TextView", Enabled: true, Clickable: true},
			{Ref: 5, ID: "lab-dup-row-8", Enabled: true},
			{Ref: 6, Parent: 5, ID: "lab-dup-delete-0057dc91", Text: "删除", CaptionClass: "android.widget.TextView", Enabled: true, Clickable: true},
		},
	}
	session := Session{
		ID:     "session-draft-stable-selectors",
		Title:  "Stable selector draft",
		Target: Target{AppID: "app.fixture", App: "dev.vilox.fixture"},
		Screen: screen,
		Calls: []ToolCall{
			{ID: "call_launch", Method: "app.launch", Status: "done", Params: encode(map[string]any{"appId": "dev.vilox.fixture"})},
			{ID: "call_obs", Method: "device.observe", Status: "done", Evidence: []EvidenceRef{{Kind: "tree", Ref: "ev_tree"}}},
		},
	}
	for index, ref := range []int{1, 2, 4} {
		params := map[string]any{
			"action": "tap", "deviceId": "device-1", "observationId": "call_obs", "nodeRef": float64(ref),
		}
		if err := session.resolveAction(params); err != nil {
			t.Fatalf("resolveAction(%d): %v", ref, err)
		}
		session.Calls = append(session.Calls, ToolCall{
			ID: fmt.Sprintf("call_tap_%d", index), Method: "device.act", Status: "done", Params: encode(params),
		})
	}
	service, workspace := newDraftTestService(t, session)
	result, err := service.Draft(context.Background(), workspace, draftTestParams(session.ID))
	if err != nil {
		t.Fatalf("Draft: %v", err)
	}
	source := result["source"].(string)
	for _, want := range []string{
		`context.ui.locator({"id":"lab-nav-dup"}).click()`,
		`context.ui.locator({"id":"lab-dup-shuffle"}).click()`,
		`context.ui.locator({"ancestor":{"id":"lab-dup-row-7"},"kind":"descendant","locator":{"text":"删除"}}).click()`,
	} {
		if !strings.Contains(source, want) {
			t.Fatalf("source missing %q:\n%s", want, source)
		}
	}
	for _, unwanted := range []string{
		`"text":"Duplicates"`,
		`"text":"Shuffle ids"`,
		`"id":"lab-dup-delete-`,
	} {
		if strings.Contains(source, unwanted) {
			t.Fatalf("source retained unstable selector fragment %q:\n%s", unwanted, source)
		}
	}
}

func TestDraftVisualCheckRequiresNonEmptyAuthorExpectation(t *testing.T) {
	session := Session{
		ID: "session-visual",
		Screen: &liveScreen{
			ObservationID: "call_obs",
		},
		Calls: []ToolCall{
			{ID: "call_launch", Method: "app.launch", Status: "done", Params: encode(map[string]any{"appId": "com.example.app"})},
			{
				ID: "call_obs", Method: "device.observe", Status: "done",
				Evidence: []EvidenceRef{{Kind: "screenshot", Ref: "ev_shot"}},
			},
		},
	}
	service, workspace := newDraftTestService(t, session)
	for _, expected := range []any{nil, "", "   ", true} {
		_, err := service.Draft(context.Background(), workspace, draftTestParams(session.ID, map[string]any{
			"condition": "visual", "expected": expected,
		}))
		if err == nil || err.Error() != "AGENT_DRAFT_CHECK_EXPECTED_INVALID" {
			t.Fatalf("visual expected=%#v error = %v, want AGENT_DRAFT_CHECK_EXPECTED_INVALID", expected, err)
		}
	}
	result, err := service.Draft(context.Background(), workspace, draftTestParams(session.ID, map[string]any{
		"condition": "visual", "expected": "A clear error banner is shown",
	}))
	if err != nil {
		t.Fatalf("Draft visual: %v", err)
	}
	if result["verified"] != false || result["checkCount"] != 1 {
		t.Fatalf("draft summary = %#v", result)
	}
	source := result["source"].(string)
	for _, want := range []string{
		`await context.agent.check("A clear error banner is shown", "check1");`,
		`requires: {"check1":"visual"}`,
	} {
		if !strings.Contains(source, want) {
			t.Fatalf("source missing %q:\n%s", want, source)
		}
	}
	if strings.Contains(source, "expect(") {
		t.Fatalf("visual check became a deterministic assertion:\n%s", source)
	}
	provenance := result["provenance"].(draftProvenance)
	if len(provenance.Checks) != 1 {
		t.Fatalf("provenance.checks = %#v", provenance.Checks)
	}
	check := provenance.Checks[0]
	if check.ObligationID != "check1" || check.Condition != "visual" || check.ObservationID != "call_obs" ||
		check.AuthorSource != "author" || !reflect.DeepEqual(check.EvidenceRefs, []string{"ev_shot"}) || check.NodeRef != 0 {
		t.Fatalf("visual check provenance = %#v", check)
	}
}

func TestDraftExistingChecksLocalStepsAndLaunchFixture(t *testing.T) {
	checked := true
	session := Session{
		ID:    "session-existing",
		Title: "Existing behavior",
		Target: Target{
			AppID: "app.existing", App: "com.example.app",
		},
		Calls: []ToolCall{
			{ID: "call_launch", Method: "app.launch", Status: "done", Params: encode(map[string]any{"appId": "com.example.app"})},
			{
				ID: "call_obs", Method: "device.observe", Status: "done",
				Evidence: []EvidenceRef{{Kind: "tree", Ref: "ev_tree"}, {Kind: "screenshot", Ref: "ev_shot"}},
				Observed: []observedText{
					{Ref: 1, ID: "title", Text: "Home"},
					{Ref: 2, ID: "email", Editable: true},
					{Ref: 3, ID: "remember", Checked: &checked},
				},
			},
			{
				ID: "call_local", Method: "agent.localInput", Status: "done",
				Params: encode(map[string]any{
					"observationId": "call_obs", "nodeRef": 2, "action": "type",
					"replace": true, "valueOmitted": true, "protected": true,
				}),
			},
		},
	}
	service, workspace := newDraftTestService(t, session)
	params := draftTestParams(session.ID,
		map[string]any{"observationId": "call_obs", "nodeRef": 1, "condition": "text", "expected": "Home"},
		map[string]any{"observationId": "call_obs", "nodeRef": 2, "condition": "inputValue", "expected": "ada@example.com"},
		map[string]any{"observationId": "call_obs", "nodeRef": 3, "condition": "checked", "expected": true},
	)
	params["localSteps"] = []map[string]any{{"observationId": "call_obs", "module": "./steps/login.js"}}
	result, err := service.Draft(context.Background(), workspace, params)
	if err != nil {
		t.Fatalf("Draft: %v", err)
	}
	if result["verified"] != false || result["checkCount"] != 3 {
		t.Fatalf("draft summary = %#v", result)
	}
	source := result["source"].(string)
	for _, want := range []string{
		`import { apply as localStep1 } from "./steps/login.js";`,
		`await localStep1(context);`,
		`toHaveText("Home")`,
		`toEqual("ada@example.com")`,
		`toBeChecked()`,
		`requires: {"check1":"ui","check2":"value","check3":"ui"}`,
	} {
		if !strings.Contains(source, want) {
			t.Fatalf("source missing %q:\n%s", want, source)
		}
	}
	provenance := result["provenance"].(draftProvenance)
	wantActions := []draftActionProvenance{
		{Step: 0, Operation: "launch", CallID: "call_launch"},
		{Step: 4, Operation: "raw", CallID: "call_local", ObservationID: "call_obs", NodeRef: 2},
	}
	if !reflect.DeepEqual(provenance.Actions, wantActions) {
		t.Fatalf("provenance.actions = %#v, want %#v", provenance.Actions, wantActions)
	}
	if len(provenance.Checks) != 3 || provenance.Checks[2].ObligationID != "check3" ||
		provenance.Checks[2].Condition != "checked" || provenance.Checks[2].NodeRef != 3 {
		t.Fatalf("provenance.checks = %#v", provenance.Checks)
	}

	fixtureParams := draftTestParams(session.ID)
	fixtureParams["launchFixture"] = "./fixtures/login.js"
	fixtureParams["localSteps"] = []map[string]any{{"observationId": "call_obs", "module": "./steps/login.js"}}
	fixture, err := service.Draft(context.Background(), workspace, fixtureParams)
	if err != nil {
		t.Fatalf("Draft launchFixture: %v", err)
	}
	fixtureSource := fixture["source"].(string)
	if !strings.Contains(fixtureSource, `import { launch } from "./fixtures/login.js";`+"\n") ||
		!strings.Contains(fixtureSource, `await context.use(launch);`) {
		t.Fatalf("launchFixture source = %s", fixtureSource)
	}
	fixtureProvenance := fixture["provenance"].(draftProvenance)
	if len(fixtureProvenance.Actions) == 0 || fixtureProvenance.Actions[0].Step != 0 ||
		fixtureProvenance.Actions[0].CallID != "call_launch" {
		t.Fatalf("launchFixture provenance = %#v", fixtureProvenance.Actions)
	}
}

func TestDraftWebTextCheckAndVisualCheck(t *testing.T) {
	session := Session{
		ID:    "session-web",
		Title: "Web check",
		Calls: []ToolCall{
			{ID: "call_launch", Method: "app.launch", Status: "done", Params: encode(map[string]any{"appId": "com.example.app"})},
			{
				ID: "call_web", Method: "web.observe", Status: "done",
				Params: encode(map[string]any{
					"deviceId": "device-1", "url": "https://example.test/checkout",
					"rootPath": []any{}, "title": "Checkout",
				}),
				Observed: []observedText{{Ref: 1, ID: "submit", Text: "Submit"}},
				Evidence: []EvidenceRef{{Kind: "evidence", Ref: "ev_web"}},
			},
		},
	}
	service, workspace := newDraftTestService(t, session)
	result, err := service.Draft(context.Background(), workspace, draftTestParams(session.ID,
		map[string]any{"observationId": "call_web", "nodeRef": 1, "condition": "text", "expected": "Submit"},
	))
	if err != nil {
		t.Fatalf("Draft web text check: %v", err)
	}
	source := result["source"].(string)
	if !strings.Contains(source, "dom-tree") {
		t.Fatalf("web check requires missing dom-tree:\n%s", source)
	}
	provenance := result["provenance"].(draftProvenance)
	if !reflect.DeepEqual(provenance.Observations, []draftObservationProvenance{{
		ObservationID: "call_web", Method: "web.observe", EvidenceRefs: []string{"ev_web"},
	}}) {
		t.Fatalf("web provenance.observations = %#v", provenance.Observations)
	}
	if len(provenance.Checks) != 1 || provenance.Checks[0].ObservationID != "call_web" ||
		!reflect.DeepEqual(provenance.Checks[0].EvidenceRefs, []string{"ev_web"}) {
		t.Fatalf("web provenance.checks = %#v", provenance.Checks)
	}
	visual, err := service.Draft(context.Background(), workspace, draftTestParams(session.ID,
		map[string]any{"observationId": "call_web", "condition": "visual", "expected": "The submit button is shown"},
	))
	if err != nil {
		t.Fatalf("Draft web visual check: %v", err)
	}
	if !strings.Contains(visual["source"].(string), `await context.agent.check("The submit button is shown", "check1");`) {
		t.Fatalf("web visual source = %s", visual["source"])
	}
	_, err = service.Draft(context.Background(), workspace, draftTestParams(session.ID,
		map[string]any{"observationId": "call_web", "nodeRef": 1, "condition": "inputValue", "expected": "x"},
	))
	if err == nil || err.Error() != "AGENT_DRAFT_CHECK_CONDITION_UNSUPPORTED" {
		t.Fatalf("web inputValue error = %v, want AGENT_DRAFT_CHECK_CONDITION_UNSUPPORTED", err)
	}
}

func TestDraftPreservesSafetyRejections(t *testing.T) {
	session := Session{
		ID: "session-rejections",
		Calls: []ToolCall{
			{ID: "call_launch", Method: "app.launch", Status: "done", Params: encode(map[string]any{"appId": "com.example.app"})},
			{
				ID: "call_obs", Method: "device.observe", Status: "done",
				Observed: []observedText{{Ref: 1, ID: "title", Text: "Home"}},
			},
		},
	}
	service, workspace := newDraftTestService(t, session)
	cases := []struct {
		name   string
		params map[string]any
		want   string
	}{
		{
			name: "duplicate local step",
			params: func() map[string]any {
				p := draftTestParams(session.ID)
				p["localSteps"] = []map[string]any{
					{"observationId": "call_obs", "module": "./steps/a.js"},
					{"observationId": "call_obs", "module": "./steps/b.js"},
				}
				return p
			}(),
			want: "AGENT_DRAFT_DUPLICATE_LOCAL_STEP",
		},
		{
			name:   "unknown observation",
			params: draftTestParams(session.ID, map[string]any{"observationId": "call_missing", "nodeRef": 1, "expected": "Home"}),
			want:   "AGENT_DRAFT_OBSERVATION_UNKNOWN",
		},
		{
			name:   "unsupported condition",
			params: draftTestParams(session.ID, map[string]any{"observationId": "call_obs", "nodeRef": 1, "condition": "regex", "expected": "Home"}),
			want:   "AGENT_DRAFT_CHECK_CONDITION_UNSUPPORTED",
		},
		{
			name:   "invalid target",
			params: draftTestParams(session.ID, map[string]any{"observationId": "call_obs", "nodeRef": 99, "expected": "Home"}),
			want:   "AGENT_DRAFT_CHECK_TARGET_INVALID",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := service.Draft(context.Background(), workspace, tc.params)
			if err == nil || err.Error() != tc.want {
				t.Fatalf("Draft error = %v, want %s", err, tc.want)
			}
		})
	}

	sensitive := Session{
		ID: "session-sensitive",
		Calls: []ToolCall{
			{ID: "call_launch", Method: "app.launch", Status: "done", Params: encode(map[string]any{"appId": "com.example.app"})},
			{
				ID: "call_sensitive", Method: "device.act", Status: "done",
				Params: encode(map[string]any{
					"action": "type", "selector": map[string]any{"id": "email"}, "text": redactedValue,
				}),
			},
		},
	}
	sensitiveService, sensitiveWorkspace := newDraftTestService(t, sensitive)
	if _, err := sensitiveService.Draft(context.Background(), sensitiveWorkspace, draftTestParams(sensitive.ID)); err == nil ||
		err.Error() != "AGENT_DRAFT_SENSITIVE_INPUT" {
		t.Fatalf("sensitive action error = %v, want AGENT_DRAFT_SENSITIVE_INPUT", err)
	}
	twoLaunches := Session{
		ID: "session-two-launches",
		Calls: []ToolCall{
			{ID: "call_launch1", Method: "app.launch", Status: "done", Params: encode(map[string]any{"appId": "com.example.app"})},
			{ID: "call_launch2", Method: "app.launch", Status: "done", Params: encode(map[string]any{"appId": "com.example.app"})},
		},
	}
	twoService, twoWorkspace := newDraftTestService(t, twoLaunches)
	if _, err := twoService.Draft(context.Background(), twoWorkspace, map[string]any{
		"sessionId": twoLaunches.ID, "launchFixture": "./fixtures/login.js",
	}); err == nil || err.Error() != "AGENT_DRAFT_MULTIPLE_LAUNCHES" {
		t.Fatalf("multiple launches error = %v, want AGENT_DRAFT_MULTIPLE_LAUNCHES", err)
	}
	noLaunch := Session{
		ID: "session-no-launch",
		Calls: []ToolCall{{
			ID: "call_obs", Method: "device.observe", Status: "done",
			Observed: []observedText{{Ref: 1, ID: "title", Text: "Home"}},
		}, {
			ID: "call_tap", Method: "device.act", Status: "done",
			Params: encode(map[string]any{
				"action": "tap", "observationId": "call_obs", "nodeRef": 1,
				"selector": map[string]any{"id": "title"},
			}),
		}},
	}
	noLaunchService, noLaunchWorkspace := newDraftTestService(t, noLaunch)
	noLaunchParams := draftTestParams(noLaunch.ID)
	noLaunchParams["launchFixture"] = "./fixtures/login.js"
	if _, err := noLaunchService.Draft(context.Background(), noLaunchWorkspace, noLaunchParams); err == nil ||
		err.Error() != "AGENT_DRAFT_INITIAL_LAUNCH_REQUIRED" {
		t.Fatalf("initial launch error = %v, want AGENT_DRAFT_INITIAL_LAUNCH_REQUIRED", err)
	}
	unresolved := Session{
		ID: "session-unresolved-local",
		Calls: []ToolCall{
			{ID: "call_launch", Method: "app.launch", Status: "done", Params: encode(map[string]any{"appId": "com.example.app"})},
			{ID: "call_obs", Method: "device.observe", Status: "done"},
			{ID: "call_local", Method: "agent.localInput", Status: "done",
				Params: encode(map[string]any{"observationId": "call_obs", "action": "type"})},
		},
	}
	unresolvedService, unresolvedWorkspace := newDraftTestService(t, unresolved)
	if _, err := unresolvedService.Draft(context.Background(), unresolvedWorkspace, draftTestParams(unresolved.ID)); err == nil ||
		err.Error() != "AGENT_DRAFT_LOCAL_INPUT_UNRESOLVED" {
		t.Fatalf("unresolved local input error = %v, want AGENT_DRAFT_LOCAL_INPUT_UNRESOLVED", err)
	}
}
