package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/webview"
)

// This is a bound view within one goal, not another browser/input owner.
// Manager retains its existing process, document and capture checks.
type goalWebState struct {
	scope   webview.Scope
	device  contracts.Device
	binding contracts.WebBinding
	view    contracts.WebInspection
}

func (o *Orchestrator) observeGoalWeb(ctx context.Context, workspace string, a contracts.Attempt, request contracts.GoalRequest, state *goalWebState) (bool, []string, error) {
	manager := o.Authority.WebViews
	if manager == nil {
		return false, nil, errors.New("WEBVIEW_UNAVAILABLE")
	}
	anchor, release, err := o.Authority.ObserveWebContext(ctx, workspace, a.HoldID, a.AttemptID)
	if err != nil {
		return false, nil, err
	}
	defer release()
	if err := o.addAttemptEvidence(ctx, workspace, a.AttemptID, []string{anchor.EvidenceRef}); err != nil {
		return false, nil, err
	}
	if state.binding.ContextID == "" {
		w, err := o.Workspace(ctx, workspace)
		if err != nil {
			return false, nil, err
		}
		w, err = o.frozenWorkspace(ctx, a, w)
		if err != nil {
			return false, nil, err
		}
		state.scope, state.device, err = o.webScope(ctx, w, a)
		if err != nil {
			return false, nil, err
		}
		state.binding, err = manager.Bind(ctx, state.scope, state.device, anchor, contracts.WebBindRequest{URL: request.Web.URL, RootPath: request.Web.RootPath, DebugPort: request.Web.DebugPort})
		if err != nil {
			return false, nil, err
		}
		if err := o.Authority.EnableWebBinding(ctx, workspace, a.HoldID, anchor, state.binding); err != nil {
			return false, nil, err
		}
	}
	// Standard HTML controls are inspected together. Custom canvas controls
	// remain explicit visual actions rather than invented DOM targets.
	view, err := manager.Inspect(ctx, state.scope, state.device, anchor, contracts.WebInspectRequest{ContextID: state.binding.ContextID,
		Selector: contracts.WebSelector{Steps: []contracts.WebSelectorStep{{Kind: "css", Value: "button,input,textarea,select,a,summary,[role=button],[role=link],[role=textbox]"}}}})
	if err != nil {
		return false, nil, err
	}
	state.view = view
	refs := []string{view.EvidenceRef}
	if err := o.addAttemptEvidence(ctx, workspace, a.AttemptID, refs); err != nil {
		return false, refs, err
	}
	if !view.Complete {
		return false, refs, errors.New("WEBVIEW_INSPECTION_INCOMPLETE")
	}
	complete := len(request.Web.Until) > 0
	for _, condition := range request.Web.Until {
		check, err := manager.Inspect(ctx, state.scope, state.device, anchor, contracts.WebInspectRequest{ContextID: state.binding.ContextID, Selector: condition.Selector})
		if err != nil {
			return false, refs, err
		}
		refs = appendUnique(refs, check.EvidenceRef)
		matched, known := webMatches(check, condition.Matcher, condition.Expected)
		complete = complete && known && matched
	}
	return complete, refs, o.addAttemptEvidence(ctx, workspace, a.AttemptID, refs)
}

func cssAttribute(name, value string) string {
	var escaped strings.Builder
	for _, r := range value {
		if r == '"' || r == '\\' || r < 32 || r == 127 {
			fmt.Fprintf(&escaped, "\\%x ", r)
		} else {
			escaped.WriteRune(r)
		}
	}
	return "[" + name + "=\"" + escaped.String() + "\"]"
}

func goalWebCandidates(view contracts.WebInspection, request contracts.GoalRequest) []goalCandidate {
	result := []goalCandidate{}
	ids, texts := map[string]int{}, map[string]int{}
	for _, element := range view.Elements {
		ids[element.ID]++
		texts[element.Text]++
	}
	replaceInput := false
	for _, input := range request.Inputs {
		replaceInput = replaceInput || input.Replace
	}
	for _, element := range view.Elements {
		if !element.Visible || !element.Enabled {
			continue
		}
		var selector contracts.WebSelector
		if element.ID != "" && ids[element.ID] == 1 {
			selector.Steps = []contracts.WebSelectorStep{{Kind: "css", Value: cssAttribute("id", element.ID)}}
		} else if element.TextComplete && element.Text != "" && texts[element.Text] == 1 {
			selector.Steps = []contracts.WebSelectorStep{{Kind: "text", Value: element.Text, Exact: true}}
		} else {
			continue
		}
		operations := []string{"web.click"}
		if element.Editable && replaceInput {
			operations = append(operations, "web.fill")
		}
		value := "[value unavailable]"
		if element.ValueAvailable && element.Value != nil {
			value = *element.Value
		}
		for _, operation := range operations {
			result = append(result, goalCandidate{ID: fmt.Sprintf("w%d", len(result)), Operation: operation,
				Description: fmt.Sprintf("%s tag=%s id=%q text=%q value=%q", operation, element.Tag, element.ID, element.Text, value),
				WebSelector: selector, WebContext: view.Binding.ContextID, Portable: true})
		}
	}
	return result
}

func (p *goalProgress) advanceWeb(view contracts.WebInspection, step contracts.GoalTraceStep) error {
	if !view.Complete {
		return nil
	}
	elements := append([]contracts.WebElement(nil), view.Elements...)
	for index := range elements {
		elements[index].NodeID = ""
	}
	params := make(map[string]any, len(step.Params))
	for key, value := range step.Params {
		if key != "contextId" {
			params[key] = value
		}
	}
	encoded, err := json.Marshal(map[string]any{"url": view.Binding.URL, "rootPath": view.Binding.RootPath, "elements": elements, "operation": step.Operation, "params": params})
	if err != nil {
		return err
	}
	if _, exists := p.visited[string(encoded)]; exists {
		return errors.New("GOAL_NO_PROGRESS")
	}
	if p.visited == nil {
		p.visited = map[string]struct{}{}
	}
	p.visited[string(encoded)] = struct{}{}
	return nil
}

func (o *Orchestrator) executeGoalWeb(ctx context.Context, workspace string, a contracts.Attempt, step *contracts.GoalTraceStep) ([]contracts.NativeInput, []string, error) {
	current, release, err := o.Authority.ObserveWebContext(ctx, workspace, a.HoldID, a.AttemptID)
	if err != nil {
		return nil, nil, err
	}
	defer release()
	w, err := o.Workspace(ctx, workspace)
	if err != nil {
		return nil, nil, err
	}
	w, err = o.frozenWorkspace(ctx, a, w)
	if err != nil {
		return nil, nil, err
	}
	scope, device, err := o.webScope(ctx, w, a)
	if err != nil {
		return nil, nil, err
	}
	selector := step.Params["selector"].(contracts.WebSelector)
	view, err := o.Authority.WebViews.Inspect(ctx, scope, device, current, contracts.WebInspectRequest{ContextID: getString(step.Params, "contextId"), Selector: selector})
	refs := nonEmptyRefs(current.EvidenceRef, view.EvidenceRef)
	if err != nil {
		return nil, refs, err
	}
	if !view.Complete || view.Total != 1 || len(view.Elements) != 1 || !view.Elements[0].Visible || !view.Elements[0].Enabled || step.Operation == "web.fill" && !view.Elements[0].Editable {
		return nil, refs, errors.New("GOAL_WEB_TARGET_UNAVAILABLE")
	}
	params := map[string]any{"app": current.AppContext, "contextId": view.Binding.ContextID, "captureId": view.CaptureID, "selector": selector}
	if step.Operation == "web.fill" {
		params["text"] = step.Params["text"]
	}
	step.ObservationID = ""
	step.NativeAnchorID = current.AnchorID
	input, err := o.Authority.Input(ctx, workspace, a.HoldID, a.AttemptID, store.ID("input"), step.Operation, params, current.AnchorID)
	if input.InputID == "" {
		return nil, refs, err
	}
	return []contracts.NativeInput{input}, refs, err
}
