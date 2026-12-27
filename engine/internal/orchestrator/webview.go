package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/vilox-io/vilox-device/errs"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/store"
	"github.com/vilox-io/vilox/engine/internal/webview"
)

// SetWebViews wires the DOM reader shared by check.web operations.
func (o *Orchestrator) SetWebViews(m *webview.Manager) { o.WebViews = m }

// webScope identifies the run-owned browser. The run id is the owner; there is
// no separate hold record in the new execution model.
func (o *Orchestrator) webScope(c *cellRun) (webview.Scope, error) {
	owner := "run:" + c.runID
	scope := webview.Scope{WorkspaceID: c.workspaceID, HoldID: owner, AttemptID: c.attemptID, OwnerID: owner, OwnerScope: "run", App: c.appID}
	if configuredAppID(c.definition, c.device.Platform) != c.appID {
		return scope, nil
	}
	apps, _ := c.definition.Config["app"].(map[string]any)
	platformApp, _ := apps[c.device.Platform].(map[string]any)
	if raw, exists := platformApp["webviewPort"]; exists {
		port, ok := contracts.JSONInteger(raw)
		if !ok || port < 1025 || port > 65535 {
			return scope, errors.New("WEBVIEW_PORT_INVALID")
		}
		scope.DebugPort = int(port)
	}
	return scope, nil
}

func (o *Orchestrator) webAnchor(ctx context.Context, c *cellRun) (webview.NativeAnchor, error) {
	// WebView ownership needs the foreground identity, not an actionable
	// UI frame. A page transition can invalidate a full tree mid-capture.
	foreground, err := c.provider.AppContext(ctx, c.device)
	if err != nil {
		return webview.NativeAnchor{}, err
	}
	scope, err := o.webScope(c)
	if err != nil {
		return webview.NativeAnchor{}, err
	}
	return webview.NativeAnchor{
		AnchorID:         "run:" + c.attemptID,
		WorkspaceID:      scope.WorkspaceID,
		HoldID:           scope.HoldID,
		OwnerID:          scope.OwnerID,
		DeviceID:         c.device.DeviceID,
		Epoch:            c.device.Epoch,
		SessionID:        c.device.SessionID,
		AppContext:       foreground,
		StudioInstanceID: "run",
	}, nil
}

func (o *Orchestrator) webOperation(ctx context.Context, c *cellRun, operation string, params map[string]any) stepOutcome {
	if o.WebViews == nil {
		return stepOutcome{Err: errors.New("WEBVIEW_UNAVAILABLE")}
	}
	manager := o.WebViews
	scope, err := o.webScope(c)
	if err != nil {
		return stepOutcome{Err: err}
	}
	anchor, err := o.webAnchor(ctx, c)
	if err != nil {
		return stepOutcome{Err: err}
	}
	switch operation {
	case "web.targets":
		targets, err := manager.Targets(ctx, scope, c.device, anchor)
		if err != nil {
			return stepOutcome{Err: err}
		}
		return stepOutcome{Value: targets}
	case "web.bind":
		var request contracts.WebBindRequest
		if err := decodeOperationParams(params, &request); err != nil {
			return stepOutcome{Err: err}
		}
		binding, err := manager.Bind(ctx, scope, c.device, anchor, request)
		if err != nil {
			return stepOutcome{Err: err}
		}
		return stepOutcome{Value: binding}
	case "web.inspect":
		var request contracts.WebInspectRequest
		if err := decodeOperationParams(params, &request); err != nil {
			return stepOutcome{Err: err}
		}
		inspection, err := manager.Inspect(ctx, scope, c.device, anchor, request)
		if err != nil {
			return stepOutcome{Err: err}
		}
		return stepOutcome{Value: inspection}
	default:
		return stepOutcome{Err: errors.New("UNKNOWN_WEBVIEW_OPERATION")}
	}
}

// webInputOperation executes one admitted DOM input through the webview
// manager, never through the device-native input path.
func (o *Orchestrator) webInputOperation(ctx context.Context, c *cellRun, operation string, params map[string]any) stepOutcome {
	if o.WebViews == nil {
		return stepOutcome{Err: errors.New("WEBVIEW_UNAVAILABLE")}
	}
	inputID := getString(params, "inputId")
	if inputID == "" {
		return stepOutcome{Err: errors.New("INPUT_ID_REQUIRED")}
	}
	stepCtx, cancel := c.inputContext(ctx)
	defer cancel()
	// CDP and WebKit stop preflight on cancellation but drain a sent call.
	stop := context.AfterFunc(c.execution, cancel)
	defer stop()
	target := operationTarget(operation, params)
	sequence, err := c.nextSequence()
	if err != nil {
		return stepOutcome{Err: err}
	}
	wire := map[string]any{}
	for _, key := range []string{"contextId", "captureId", "selector", "anchorId", "text"} {
		if value, ok := params[key]; ok {
			wire[key] = value
		}
	}
	wire["app"] = c.appID
	command := contracts.NativeCommand{
		ProtocolVersion: contracts.NativeProtocolVersion,
		RequestID:       inputID,
		SessionID:       c.device.SessionID,
		Sequence:        sequence,
		Operation:       operation,
		Params:          wire,
	}
	anchor, err := o.webAnchor(stepCtx, c)
	if err != nil {
		return stepOutcome{Target: target, Err: err}
	}
	if wire["anchorId"] != anchor.AnchorID {
		return stepOutcome{Target: target, Err: webRejectionError("web context identity differs")}
	}
	command.TimeoutMs, err = c.inputBudget(stepCtx, 0)
	if err != nil {
		return stepOutcome{Target: target, NativeEffect: "not_applied", Err: err}
	}
	receipt, sent, err := o.WebViews.Execute(stepCtx, c.device, command, anchor)
	outcome := stepOutcome{Target: target, InputSent: sent, InputPartial: receipt.Partial, Err: err}
	switch {
	case err != nil && !sent:
		outcome.NativeEffect = "not_applied"
	case err == nil && !receipt.Partial && (receipt.Outcome == "native_settled_ok" || receipt.Outcome == "settled_ok"):
		outcome.NativeEffect = "applied"
		outcome.Value = contracts.NativeInput{
			InputID:       inputID,
			OwnerID:       c.runID,
			DeviceID:      c.device.DeviceID,
			AttemptID:     c.attemptID,
			Epoch:         c.device.Epoch,
			PayloadHash:   receipt.PayloadHash,
			Operation:     operation,
			Payload:       wire,
			StudioState:   "dispatching",
			Settlement:    "settled_ok",
			CreatedAt:     store.Now(),
			CertaintyMode: "verified_tool_receipt",
			Sequence:      sequence,
			SessionID:     c.device.SessionID,
			Receipt:       receipt,
			FinishedAt:    store.Now(),
		}
	case err == nil && !receipt.Partial && receipt.Outcome == "rejected_before_effect":
		outcome.NativeEffect = "not_applied"
		outcome.Err = webRejectionError(receipt.TerminalBasis)
	default:
		outcome.NativeEffect = "unknown"
		c.unsettledInput.Store(true)
		if err == nil {
			outcome.Err = errors.New("WEB_INPUT_OUTCOME_UNKNOWN")
		}
	}
	return outcome
}

// Keep the public code stable. Renderer exceptions can include page data,
// so only expose the fixed precondition failures from the DOM adapter.
func webRejectionError(basis string) error {
	switch basis {
	case "unsupported web input", "invalid web action", "web context missing", "web context identity differs",
		"web capture stale or selector changed", "captured DOM element is not actionable",
		"App owner changed before DOM input", "WebView owner is closing", "frame target covered or outside viewport",
		"web protocol rejected before send":
		return fmt.Errorf("INPUT_REJECTED: %s", basis)
	}
	if reason, ok := strings.CutPrefix(basis, "DOM precondition rejected: "); ok {
		switch reason {
		case "WEBVIEW_DOCUMENT_UNAVAILABLE", "CAPTURE_UNAVAILABLE", "TARGET_CAPTURE_INCOMPLETE",
			"ROOT_CHANGED", "ROOT_AMBIGUOUS", "TARGET_CHANGED", "TARGET_REMOVED", "TARGET_NOT_ENABLED", "TARGET_NOT_RENDERED", "ROOT_OR_TARGET_NOT_VISIBLE",
			"TARGET_COVERED", "NOT_EDITABLE":
			return fmt.Errorf("INPUT_REJECTED: %s", reason)
		}
	} else if errs.IsCode(basis) {
		return fmt.Errorf("INPUT_REJECTED: %s", basis)
	}
	return errors.New("INPUT_REJECTED")
}

func (o *Orchestrator) checkWeb(ctx context.Context, c *cellRun, params map[string]any) stepOutcome {
	if err := contracts.Validate("AttemptCheckWebParams", params); err != nil {
		return stepOutcome{Err: err}
	}
	id := getString(params, "obligationId")
	matcher := getString(params, "matcher")
	expected := params["expected"]
	negated, _ := params["negated"].(bool)
	assertion := rundirAssertion(id, "web", expected, "")
	assertion.Matcher = matcher
	assertion.Negated = negated
	timeout := durationParam(params, 10*time.Second)
	deadline := time.Now().Add(timeout)
	for {
		inspection := o.webOperation(ctx, c, "web.inspect", map[string]any{"contextId": params["contextId"], "selector": params["selector"]})
		if inspection.Err != nil {
			assertion.Actual = "DOM inspection unavailable"
			if webInspectionUnavailable(inspection.Err) {
				return stepOutcome{
					Assertion: assertion,
					Unverified: "ASSERTION_UNVERIFIED: DOM inspection unavailable: " +
						inspection.Err.Error(),
					Value: typedCheckResult(c, id, "ui", "deterministic", "dom-tree", "unverified"),
				}
			}
			return stepOutcome{Assertion: assertion, Err: inspection.Err}
		}
		view, _ := inspection.Value.(contracts.WebInspection)
		fact := webMatch(view, matcher, expected, negated)
		// Polling consumes this capture in place. No caller receives its ref.
		o.Evidence.Delete(view.EvidenceRef)
		assertion.Actual = fact.actual
		if fact.known && fact.matched {
			return stepOutcome{Assertion: assertion, Value: typedCheckResult(c, id, "ui", "deterministic", "dom-tree", "pass")}
		}
		if time.Now().After(deadline) {
			if !fact.known {
				return stepOutcome{
					Assertion:  assertion,
					Unverified: "ASSERTION_UNVERIFIED: DOM facts unavailable",
					Value:      typedCheckResult(c, id, "ui", "deterministic", "dom-tree", "unverified"),
				}
			}
			return stepOutcome{Assertion: assertion, Err: errors.New("ASSERTION_FAILED: DOM did not satisfy the expectation")}
		}
		select {
		case <-ctx.Done():
			return stepOutcome{Assertion: assertion, Err: ctx.Err()}
		case <-time.After(150 * time.Millisecond):
		}
	}
}

func webInspectionUnavailable(err error) bool {
	switch errs.CodeOf(err) {
	case "WEBVIEW_DOCUMENT_UNAVAILABLE", "WEBVIEW_RESULT_UNAVAILABLE",
		"WEBVIEW_FRAME_DOM_UNAVAILABLE", "WEBVIEW_FRAME_PROJECTION_UNAVAILABLE":
		return true
	}
	return false
}

type webMatchFact struct {
	matched bool
	known   bool
	actual  string
}

func webMatch(view contracts.WebInspection, matcher string, expected any, negated bool) webMatchFact {
	result := func(matched, known bool, actual string) webMatchFact {
		if negated && known {
			matched = !matched
		}
		return webMatchFact{matched: matched, known: known, actual: actual}
	}
	if !view.Complete {
		return result(false, false, "incomplete DOM")
	}
	if matcher == "count" {
		value, ok := contracts.JSONInteger(expected)
		return result(ok && view.Total == value, ok, fmt.Sprintf("%d", view.Total))
	}
	if matcher == "hidden" && view.Total == 0 {
		return result(true, true, "true")
	}
	if view.Total != 1 || len(view.Elements) != 1 {
		actual := "element unavailable"
		if view.Total == 0 {
			actual = "0"
		} else if view.Total > 1 {
			actual = fmt.Sprintf("%d", view.Total)
		}
		return result(false, false, actual)
	}
	element := view.Elements[0]
	switch matcher {
	case "visible":
		value, ok := expected.(bool)
		return result(ok && element.Visible == value, ok, fmt.Sprintf("%t", element.Visible))
	case "hidden":
		return result(!element.Visible, true, fmt.Sprintf("%t", !element.Visible))
	case "text":
		value, ok := expected.(string)
		if !element.TextComplete {
			return result(false, false, "text incomplete")
		}
		matched := ok && strings.Join(strings.Fields(element.Text), " ") == strings.Join(strings.Fields(value), " ")
		return result(matched, ok, webFormActual(element, element.Text))
	case "value":
		value, ok := expected.(string)
		if !element.ValueAvailable || element.Value == nil {
			return result(false, false, "value unavailable")
		}
		matched := ok && *element.Value == value
		return result(matched, ok, webFormActual(element, *element.Value))
	case "enabled":
		value, ok := expected.(bool)
		return result(ok && element.Enabled == value, ok, fmt.Sprintf("%t", element.Enabled))
	case "editable":
		value, ok := expected.(bool)
		return result(ok && element.Editable == value, ok, fmt.Sprintf("%t", element.Editable))
	case "focused":
		value, ok := expected.(bool)
		return result(ok && element.Focused == value, ok, fmt.Sprintf("%t", element.Focused))
	case "checked":
		value, ok := expected.(bool)
		if element.Checked == nil {
			return result(false, false, "checked unavailable")
		}
		return result(ok && *element.Checked == value, ok, fmt.Sprintf("%t", *element.Checked))
	}
	return result(false, false, "matcher unavailable")
}

func webFormActual(element contracts.WebElement, value string) string {
	tag := strings.ToLower(strings.TrimSpace(element.Tag))
	if element.Editable || tag == "input" || tag == "textarea" || tag == "select" {
		return "[protected]"
	}
	return value
}
