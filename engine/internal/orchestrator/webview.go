package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/webview"
	"errors"
	"strings"
	"time"
)

func (o *Orchestrator) webScope(ctx context.Context, w contracts.Workspace, a contracts.Attempt) (webview.Scope, contracts.Device, error) {
	d, err := o.Authority.Device(ctx, a.DeviceID)
	if err != nil {
		return webview.Scope{}, d, err
	}
	h, err := o.Authority.Hold(ctx, a.HoldID, w.WorkspaceID)
	if err != nil {
		return webview.Scope{}, d, err
	}
	app := contracts.AppID(w.Apps, d.Platform, d.Kind)
	if app == "" {
		return webview.Scope{}, d, errors.New("WORKSPACE_APP_NOT_DECLARED")
	}
	scope := webview.Scope{WorkspaceID: w.WorkspaceID, HoldID: h.HoldID, OwnerID: h.OwnerID, OwnerScope: h.OwnerKind, AttemptID: a.AttemptID, App: app}
	run, err := o.Status(ctx, w.WorkspaceID, a.RunID)
	if err != nil {
		return scope, d, err
	}
	if run.Kind == "exploration" {
		var exploration ExplorationDefinition
		if _, err = o.Store.GetInWorkspace(ctx, "exploration_definition", a.DefinitionHash, w.WorkspaceID, &exploration); err != nil {
			return scope, d, err
		}
		if exploration.Execution == nil {
			return scope, d, nil
		}
	}
	definition, err := o.attemptExecutionDefinition(ctx, w.WorkspaceID, a)
	if err != nil {
		return scope, d, err
	}
	apps, _ := definition.Config["app"].(map[string]any)
	platformApp, _ := apps[d.Platform].(map[string]any)
	if raw, exists := platformApp["webviewPort"]; exists {
		port, ok := contracts.JSONInteger(raw)
		if !ok || port < 1025 || port > 65535 {
			return scope, d, errors.New("INVALID_FROZEN_WEBVIEW_PORT")
		}
		scope.DebugPort = int(port)
	}
	return scope, d, nil
}

func (o *Orchestrator) webOperation(ctx context.Context, w contracts.Workspace, a contracts.Attempt, operation string, params map[string]any) (any, error) {
	manager := o.Authority.WebViews
	if manager == nil {
		return nil, errors.New("WEBVIEW_UNAVAILABLE")
	}
	scope, d, err := o.webScope(ctx, w, a)
	if err != nil {
		return nil, err
	}
	anchor, release, err := o.Authority.ObserveWebContext(ctx, w.WorkspaceID, a.HoldID, a.AttemptID)
	if err != nil {
		return nil, err
	}
	defer release()
	if err = o.addAttemptEvidence(ctx, w.WorkspaceID, a.AttemptID, []string{anchor.EvidenceRef}); err != nil {
		return nil, err
	}
	if err = o.Authority.ValidateWebAnchorRead(ctx, w.WorkspaceID, a.HoldID, anchor); err != nil {
		return nil, err
	}
	var result any
	switch operation {
	case "web.targets":
		result, err = manager.Targets(ctx, scope, d, anchor)
	case "web.bind":
		var request contracts.WebBindRequest
		if err = decodeOperationParams(params, &request); err != nil {
			return nil, err
		}
		var binding contracts.WebBinding
		binding, err = manager.Bind(ctx, scope, d, anchor, request)
		if err == nil {
			err = o.Authority.EnableWebBinding(ctx, w.WorkspaceID, a.HoldID, anchor, binding)
		}
		result = binding
	case "web.inspect":
		var request contracts.WebInspectRequest
		if err = decodeOperationParams(params, &request); err != nil {
			return nil, err
		}
		var inspection contracts.WebInspection
		inspection, err = manager.Inspect(ctx, scope, d, anchor, request)
		if err == nil {
			err = o.addAttemptEvidence(ctx, w.WorkspaceID, a.AttemptID, []string{inspection.EvidenceRef})
		}
		result = inspection
	default:
		return nil, errors.New("UNKNOWN_WEBVIEW_OPERATION")
	}
	if err != nil {
		return nil, err
	}
	if err = o.Authority.ValidateWebAnchorRead(ctx, w.WorkspaceID, a.HoldID, anchor); err != nil {
		return nil, err
	}
	return result, nil
}

func webMatches(view contracts.WebInspection, matcher string, expected any) (bool, bool) {
	if !view.Complete {
		return false, false
	}
	if matcher == "count" {
		n, ok := contracts.JSONInteger(expected)
		return ok && view.Total == n, ok
	}
	if matcher == "hidden" && view.Total == 0 {
		return true, true
	}
	if view.Total != 1 || len(view.Elements) != 1 {
		return false, false
	}
	e := view.Elements[0]
	switch matcher {
	case "visible":
		v, ok := expected.(bool)
		return ok && e.Visible == v, ok
	case "hidden":
		return !e.Visible, true
	case "text":
		v, ok := expected.(string)
		// Layout whitespace belongs to rendered text semantics. Normalize both
		// sides here; raw evidence and input-value comparisons remain exact.
		return ok && e.TextComplete && strings.Join(strings.Fields(e.Text), " ") == strings.Join(strings.Fields(v), " "), ok && e.TextComplete
	case "value":
		v, ok := expected.(string)
		return ok && e.ValueAvailable && e.Value != nil && *e.Value == v, ok && e.ValueAvailable && e.Value != nil
	case "enabled":
		v, ok := expected.(bool)
		return ok && e.Enabled == v, ok
	case "editable":
		v, ok := expected.(bool)
		return ok && e.Editable == v, ok
	case "focused":
		v, ok := expected.(bool)
		return ok && e.Focused == v, ok
	case "checked":
		v, ok := expected.(bool)
		return ok && e.Checked != nil && *e.Checked == v, ok && e.Checked != nil
	}
	return false, false
}

func (o *Orchestrator) checkWeb(ctx context.Context, w contracts.Workspace, a contracts.Attempt, params map[string]any) (contracts.CheckResult, error) {
	if err := contracts.Validate("AttemptCheckWebParams", params); err != nil {
		return contracts.CheckResult{}, err
	}
	checkCtx, cancel := context.WithTimeout(ctx, durationParam(params, 10000))
	defer cancel()
	end, _ := checkCtx.Deadline()
	status, message := "fail", "DOM did not satisfy the frozen expectation"
	refs := []string{}
	for {
		value, err := o.webOperation(checkCtx, w, a, "web.inspect", map[string]any{"contextId": params["contextId"], "selector": params["selector"]})
		if err != nil {
			return o.recordCheck(ctx, w, a, getString(params, "obligationId"), "ui", "dom-tree", "unverified", refs, "DOM observation unavailable: "+err.Error(), executedCheckRequest{"check.web", params})
		}
		view := value.(contracts.WebInspection)
		refs = []string{view.EvidenceRef}
		matched, known := webMatches(view, getString(params, "matcher"), params["expected"])
		if negated, _ := params["negated"].(bool); negated && known {
			matched = !matched
		}
		if !known {
			status = "unverified"
		} else {
			status = "fail"
		}
		if known && matched {
			status, message = "pass", ""
			break
		}
		if time.Now().After(end) {
			break
		}
		select {
		case <-checkCtx.Done():
			if ctx.Err() != nil {
				return contracts.CheckResult{}, ctx.Err()
			}
			return o.recordCheck(ctx, w, a, getString(params, "obligationId"), "ui", "dom-tree", status, refs, message, executedCheckRequest{"check.web", params})
		case <-time.After(100 * time.Millisecond):
		}
	}
	return o.recordCheck(ctx, w, a, getString(params, "obligationId"), "ui", "dom-tree", status, refs, message, executedCheckRequest{"check.web", params})
}
