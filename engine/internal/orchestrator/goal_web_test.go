package orchestrator

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/webview"
	"dev.vilox/engine/internal/workersup"
)

// A local protocol double exercises the shared Manager and real Authority
// settlement. It does not establish WebView support on a phone.
type goalWebBrowser struct {
	captureReadBrowser
	value string
	sends int
}

func (b *goalWebBrowser) Attach(context.Context, webview.Inventory, string) (webview.Page, error) {
	return b, nil
}
func (b *goalWebBrowser) Call(ctx context.Context, method string, params map[string]any, mutation bool) (json.RawMessage, error) {
	if mutation {
		args := params["arguments"].([]any)
		raw, _ := json.Marshal(args[len(args)-1])
		var value struct {
			Value struct {
				Text string `json:"text"`
			} `json:"value"`
		}
		if err := json.Unmarshal(raw, &value); err != nil {
			return nil, err
		}
		b.value = value.Value.Text
		b.sends++
		return json.RawMessage(`{"result":{"value":{"phase":"completed"}}}`), nil
	}
	if params["returnByValue"] == true {
		return json.Marshal(map[string]any{"result": map[string]any{"value": map[string]any{"complete": true, "total": 1, "elements": []contracts.WebElement{{Tag: "INPUT", ID: "username", Text: "", TextComplete: true, Value: &b.value, ValueAvailable: true, Enabled: true, Visible: true, Editable: true, Focused: true, Bounds: contracts.WebBox{X: 2, Y: 3, Width: 100, Height: 40}}}}}})
	}
	return b.captureReadBrowser.Call(ctx, method, params, false)
}

type goalWebAdapter struct{ browser *goalWebBrowser }

func (a goalWebAdapter) Open(context.Context, contracts.Device, string, webview.Options, webview.Resources) (webview.Browser, error) {
	return a.browser, nil
}

func TestGoalDOMUsesOneBoundContextAndCompilesPortableCaseWithExplicitCheck(t *testing.T) {
	o, workspace, attempt := liveAgentAttempt(t)
	browser := &goalWebBrowser{}
	manager := webview.New(o.Store, o.Evidence, map[string]webview.Adapter{"android": goalWebAdapter{browser}})
	o.Authority.SetWebViews(manager)
	defer manager.CloseOwner(context.Background(), workspace.WorkspaceID, attempt.RunID)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeGoalDecision(t, w, readGoalDecision(t, r), "web.fill")
	}))
	defer server.Close()
	configureAgentModel(t, o, "decide", server.URL)
	selector := contracts.WebSelector{Steps: []contracts.WebSelectorStep{{Kind: "css", Value: "[id=\"username\"]"}}}
	request := contracts.GoalRequest{OperationID: "dom", Goal: "Fill the account on the page", Inputs: map[string]contracts.GoalInput{"account": {Text: "9007199254740993", Replace: true}}, Web: contracts.GoalWebScope{URL: "https://fixture.invalid/", DebugPort: 9222, Until: []contracts.GoalWebCondition{{Selector: selector, Matcher: "value", Expected: "9007199254740993"}}}}
	result, err := o.runGoal(context.Background(), workspace.WorkspaceID, attempt, request)
	if err != nil || result.Status != "completed" || len(result.Inputs) != 1 || result.Inputs[0].Settlement != "settled_ok" || result.Inputs[0].CertaintyMode != "verified_tool_receipt" || browser.sends != 1 {
		t.Fatal(result, err, browser.sends)
	}
	if len(result.Steps) != 1 || result.Steps[0].NativeAnchorID == "" || result.Steps[0].ObservationID != "" {
		t.Fatal("DOM input lost its own source identity", result.Steps)
	}
	source, err := compileGoalTypeScript(contracts.GoalSpec{Goal: request.Goal, Inputs: request.Inputs, Web: request.Web}, result, "")
	if err != nil || !strings.Contains(source, `"`+browser.value+`"`) || !strings.Contains(source, "goal-web-check-1") || strings.Contains(source, "contextId") || strings.Contains(source, "captureId") || strings.Contains(source, "nodeId") || strings.Contains(source, "\"act\"") {
		t.Fatal(source, err)
	}
	definition := collectGoalTestSource(t, o, workspace.WorkspaceID, source)
	if err := workersup.ValidateQualification(definition); err != nil {
		t.Fatal("controlled DOM case lost its dependency proof", err)
	}
}

// Collect the actual generated TypeScript through the production supervisor.
// Qualification must use its source-graph-bound AST proof, never text matching.
func collectGoalTestSource(t *testing.T, o *Orchestrator, workspace, source string) workersup.Definition {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	bootstrap, err := filepath.Abs("../../../worker/dist/runner.js")
	if err != nil {
		t.Fatal(err)
	}
	supervisor := &workersup.Supervisor{Store: o.Store, Node: node, Bootstrap: bootstrap}
	before := o.Workers
	o.Workers = supervisor
	t.Cleanup(func() {
		if err := supervisor.Close(context.Background()); err != nil {
			t.Error(err)
		}
		o.Workers = before
	})
	definition, err := o.CollectSource(context.Background(), workspace, source, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(definition.Manifest) != 1 {
		t.Fatal("generated source registered unexpected tests", definition.Manifest)
	}
	return definition
}
func TestGoalDOMSelectorsNeverUseAnAmbiguousIDOrCaptureIndex(t *testing.T) {
	view := contracts.WebInspection{Complete: true, Elements: []contracts.WebElement{
		{ID: "duplicate", Text: "same", TextComplete: true, Enabled: true, Visible: true},
		{ID: "duplicate", Text: "same", TextComplete: true, Enabled: true, Visible: true},
	}}
	if candidates := goalWebCandidates(view, contracts.GoalRequest{}); len(candidates) != 0 {
		t.Fatal(candidates)
	}
	value := "quote\"\n\\end"
	if got, want := cssAttribute("id", value), fmt.Sprintf(`[id="quote\22 \a \5c end"]`); got != want {
		t.Fatal(got, want)
	}
}
