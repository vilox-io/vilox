package recording

import (
	"strings"
	"testing"
)

func TestRenderAgentCheckAndRequiresVisual(t *testing.T) {
	check := Step{Operation: "agent.check", Params: map[string]any{
		"expectation":  "The checkout button is visible and enabled",
		"obligationId": "check1",
	}}
	line, err := RenderStep(check)
	if err != nil {
		t.Fatalf("RenderStep(agent.check): %v", err)
	}
	wantLine := `await context.agent.check("The checkout button is visible and enabled", "check1");`
	if line != wantLine {
		t.Fatalf("RenderStep(agent.check) = %q, want %q", line, wantLine)
	}
	source, err := ApplicationSource("Checkout", "app.checkout", []Step{
		{Operation: "launch", Params: map[string]any{"app": "com.example.app"}},
		{Operation: "assert", Params: map[string]any{
			"selector": map[string]any{"id": "total"}, "condition": "text",
			"expected": "Total", "obligationId": "check2",
		}},
		check,
	})
	if err != nil {
		t.Fatalf("ApplicationSource: %v", err)
	}
	for _, want := range []string{
		`import { expect, test } from '@vilox/test';`,
		wantLine,
		`requires: {"check1":"visual","check2":"ui"}`,
	} {
		if !strings.Contains(source, want) {
			t.Fatalf("source missing %q:\n%s", want, source)
		}
	}
}

func TestRenderAgentCheckOnlySourceDoesNotUseExpect(t *testing.T) {
	source, err := ApplicationSource("Visual only", "app.visual", []Step{
		{Operation: "launch", Params: map[string]any{"app": "com.example.app"}},
		{Operation: "agent.check", Params: map[string]any{
			"expectation": "The success banner is shown", "obligationId": "check1",
		}},
	})
	if err != nil {
		t.Fatalf("ApplicationSource: %v", err)
	}
	if strings.Contains(source, "expect(") {
		t.Fatalf("visual check must not emit deterministic expect():\n%s", source)
	}
	for _, want := range []string{
		`import { test } from '@vilox/test';`,
		`await context.agent.check("The success banner is shown", "check1");`,
		`requires: {"check1":"visual"}`,
	} {
		if !strings.Contains(source, want) {
			t.Fatalf("source missing %q:\n%s", want, source)
		}
	}
}

func TestRenderAgentCheckRejectsInvalidExpectationAndObligation(t *testing.T) {
	cases := []struct {
		name   string
		params map[string]any
		want   string
	}{
		{name: "empty expectation", params: map[string]any{"expectation": "  ", "obligationId": "check1"}, want: "RECORDED_EXPECTATION_REQUIRED"},
		{name: "missing expectation", params: map[string]any{"obligationId": "check1"}, want: "RECORDED_EXPECTATION_REQUIRED"},
		{name: "non-string expectation", params: map[string]any{"expectation": true, "obligationId": "check1"}, want: "RECORDED_EXPECTATION_REQUIRED"},
		{name: "missing obligation", params: map[string]any{"expectation": "visible"}, want: "RECORDED_ASSERTION_ID_REQUIRED"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := RenderStep(Step{Operation: "agent.check", Params: tc.params})
			if err == nil || err.Error() != tc.want {
				t.Fatalf("RenderStep error = %v, want %s", err, tc.want)
			}
		})
	}
}

func TestExistingAssertionRenderingUnchanged(t *testing.T) {
	cases := []struct {
		name   string
		params map[string]any
		want   string
	}{
		{
			name:   "text",
			params: map[string]any{"selector": map[string]any{"id": "title"}, "condition": "text", "expected": "Home", "obligationId": "check1"},
			want:   `await expect(context.ui.locator({"id":"title"}), "check1").toHaveText("Home");`,
		},
		{
			name:   "inputValue",
			params: map[string]any{"selector": map[string]any{"id": "email"}, "condition": "inputValue", "expected": "ada@example.com", "obligationId": "check2"},
			want:   `await expect(await context.ui.locator({"id":"email"}).inputValue(), "check2").toEqual("ada@example.com");`,
		},
		{
			name:   "checked false",
			params: map[string]any{"selector": map[string]any{"id": "remember"}, "condition": "checked", "expected": false, "obligationId": "check3"},
			want:   `await expect(context.ui.locator({"id":"remember"}), "check3").not.toBeChecked();`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			line, err := RenderStep(Step{Operation: "assert", Params: tc.params})
			if err != nil {
				t.Fatalf("RenderStep: %v", err)
			}
			if line != tc.want {
				t.Fatalf("RenderStep = %q, want %q", line, tc.want)
			}
		})
	}
}
