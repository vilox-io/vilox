package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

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
	observation, err := c.observeTree(ctx)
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
		AppContext:       observation.AppContext,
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
	stepCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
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
		TimeoutMs:       remainingTimeout(stepCtx, 15*time.Second).Milliseconds(),
	}
	anchor, err := o.webAnchor(ctx, c)
	if err != nil {
		return stepOutcome{Target: target, Err: err}
	}
	receipt, err := o.WebViews.Execute(stepCtx, c.device, command, anchor)
	if err != nil {
		return stepOutcome{Target: target, Err: err}
	}
	switch receipt.Outcome {
	case "native_settled_ok", "settled_ok":
		return stepOutcome{Target: target, Value: contracts.NativeInput{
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
		}}
	case "rejected_before_effect":
		return stepOutcome{Target: target, Err: errors.New("INPUT_REJECTED")}
	default:
		return stepOutcome{Target: target, Err: errors.New("WEB_INPUT_OUTCOME_UNKNOWN")}
	}
}

func (o *Orchestrator) checkWeb(ctx context.Context, c *cellRun, params map[string]any) stepOutcome {
	if err := contracts.Validate("AttemptCheckWebParams", params); err != nil {
		return stepOutcome{Err: err}
	}
	id := getString(params, "obligationId")
	matcher := getString(params, "matcher")
	expected := params["expected"]
	assertion := rundirAssertion(id, "web", expected, "")
	timeout := durationParam(params, 10*time.Second)
	deadline := time.Now().Add(timeout)
	for {
		inspection := o.webOperation(ctx, c, "web.inspect", map[string]any{"contextId": params["contextId"], "selector": params["selector"]})
		if inspection.Err != nil {
			return stepOutcome{Assertion: assertion, Err: inspection.Err}
		}
		view, _ := inspection.Value.(contracts.WebInspection)
		matched, known := webMatches(view, matcher, expected)
		if negated, _ := params["negated"].(bool); negated && known {
			matched = !matched
		}
		assertion.Actual = webActual(view)
		if known && matched {
			return stepOutcome{Assertion: assertion, Value: map[string]any{"status": "pass", "obligationId": id}}
		}
		if time.Now().After(deadline) {
			if !known {
				return stepOutcome{Assertion: assertion, Err: errors.New("ASSERTION_UNVERIFIED: DOM facts unavailable")}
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

func webActual(view contracts.WebInspection) string {
	if !view.Complete {
		return "incomplete DOM"
	}
	if len(view.Elements) == 1 {
		return view.Elements[0].Text
	}
	return fmt.Sprintf("elements=%d", view.Total)
}

func webMatches(view contracts.WebInspection, matcher string, expected any) (bool, bool) {
	if !view.Complete {
		return false, false
	}
	if matcher == "count" {
		value, ok := contracts.JSONInteger(expected)
		return ok && view.Total == value, ok
	}
	if matcher == "hidden" && view.Total == 0 {
		return true, true
	}
	if view.Total != 1 || len(view.Elements) != 1 {
		return false, false
	}
	element := view.Elements[0]
	switch matcher {
	case "visible":
		value, ok := expected.(bool)
		return ok && element.Visible == value, ok
	case "hidden":
		return !element.Visible, true
	case "text":
		value, ok := expected.(string)
		return ok && element.TextComplete && strings.Join(strings.Fields(element.Text), " ") == strings.Join(strings.Fields(value), " "), ok && element.TextComplete
	case "value":
		value, ok := expected.(string)
		return ok && element.ValueAvailable && element.Value != nil && *element.Value == value, ok && element.ValueAvailable && element.Value != nil
	case "enabled":
		value, ok := expected.(bool)
		return ok && element.Enabled == value, ok
	case "editable":
		value, ok := expected.(bool)
		return ok && element.Editable == value, ok
	case "focused":
		value, ok := expected.(bool)
		return ok && element.Focused == value, ok
	case "checked":
		value, ok := expected.(bool)
		return ok && element.Checked != nil && *element.Checked == value, ok && element.Checked != nil
	}
	return false, false
}
