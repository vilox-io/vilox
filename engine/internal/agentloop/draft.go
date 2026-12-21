package agentloop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/recording"
)

// WithDraftAvailability projects a full session for Studio. Summary
// listings and the stored session don't need to rebuild the action sequence.
func (session Session) WithDraftAvailability() Session {
	session = projectSession(session)
	availability := contracts.AgentDraftAvailability{}
	session.DraftAvailability = &availability
	if session.Library || !terminal(session.Status) {
		return session
	}
	if session.OutcomeBlocked {
		availability.Reason = "AGENT_OUTCOME_UNKNOWN_REVIEW_REQUIRED"
		return session
	}
	// A local input will need a project module when the author creates the
	// draft. Its value never enters this preview.
	local := make(map[string]string)
	for _, call := range session.Calls {
		if call.Status == "done" && call.Method == "agent.localInput" {
			local[stringValue(decode(call.Params)["observationId"])] = "localStep"
		}
	}
	steps, _, err := actionDraftSteps(session, nil, local)
	if err != nil {
		availability.Reason = err.Error()
		return session
	}
	for _, step := range steps {
		switch step.Operation {
		case "launch", "terminate", "waitVisible", "waitHidden":
			continue
		}
		availability.Available = true
		break
	}
	return session
}

// Draft turns successful state-changing actions into a
// reviewable case draft. Observations, failed calls, and unexecuted calls do
// not become replay steps, and no assertions are inferred from them.
func (s *Service) Draft(ctx context.Context, workspace string, params map[string]any) (map[string]any, error) {
	session, err := s.Get(ctx, workspace, params)
	if err != nil {
		return nil, err
	}
	if session.OutcomeBlocked {
		return nil, errors.New("AGENT_OUTCOME_UNKNOWN_REVIEW_REQUIRED")
	}
	if rev := intParam(params["sessionRevision"]); rev > 0 && int64(rev) != session.Revision {
		return nil, errors.New("AGENT_DRAFT_SESSION_CHANGED")
	}
	var request struct {
		Checks     []draftCheck `json:"checks"`
		LocalSteps []struct {
			ObservationID string `json:"observationId"`
			Module        string `json:"module"`
		} `json:"localSteps"`
		Network *struct {
			ProxyOptional bool `json:"proxyOptional"`
		} `json:"network"`
	}
	if err := json.Unmarshal(encode(params), &request); err != nil {
		return nil, err
	}
	var imports strings.Builder
	localSteps := make(map[string]string, len(request.LocalSteps))
	for i, local := range request.LocalSteps {
		if _, exists := localSteps[local.ObservationID]; exists {
			return nil, errors.New("AGENT_DRAFT_DUPLICATE_LOCAL_STEP")
		}
		name := fmt.Sprintf("localStep%d", i+1)
		fmt.Fprintf(&imports, "import { apply as %s } from %q;\n", name, local.Module)
		localSteps[local.ObservationID] = name
	}
	steps, provenance, err := actionDraftSteps(session, request.Checks, localSteps)
	if err != nil {
		return nil, err
	}
	fixture := stringValue(params["launchFixture"])
	if fixture != "" {
		if steps[0].Operation != "launch" {
			return nil, errors.New("AGENT_DRAFT_INITIAL_LAUNCH_REQUIRED")
		}
		for _, step := range steps[1:] {
			if step.Operation == "launch" {
				return nil, errors.New("AGENT_DRAFT_MULTIPLE_LAUNCHES")
			}
		}
		steps[0] = recording.Step{Operation: "raw", Source: "await context.use(launch)"}
	}
	var proxyOptional *bool
	if request.Network != nil {
		value := request.Network.ProxyOptional
		proxyOptional = &value
	}
	source, err := recording.ApplicationSourceNetwork(session.Title, session.Target.AppID, steps, proxyOptional, stringValue(session.Target.App))
	if err != nil {
		return nil, err
	}
	if fixture != "" {
		module, err := json.Marshal(fixture)
		if err != nil {
			return nil, err
		}
		source = "import { launch } from " + string(module) + ";\n" + source
	}
	return map[string]any{
		"source": imports.String() + source, "verified": false, "checkCount": len(request.Checks),
		"sessionRevision": session.Revision, "provenance": provenance,
	}, nil
}

type draftCheck struct {
	ObservationID string `json:"observationId"`
	NodeRef       int    `json:"nodeRef"`
	Condition     string `json:"condition,omitempty"`
	Expected      any    `json:"expected"`
}

type draftProvenance struct {
	SessionID    string                       `json:"sessionId"`
	Actions      []draftActionProvenance      `json:"actions"`
	Observations []draftObservationProvenance `json:"observations"`
	Checks       []draftCheckProvenance       `json:"checks"`
}

type draftActionProvenance struct {
	Step          int    `json:"step"`
	Operation     string `json:"operation"`
	CallID        string `json:"callId"`
	ObservationID string `json:"observationId,omitempty"`
	NodeRef       int    `json:"nodeRef,omitempty"`
}

type draftObservationProvenance struct {
	ObservationID string   `json:"observationId"`
	Method        string   `json:"method"`
	EvidenceRefs  []string `json:"evidenceRefs"`
}

type draftCheckProvenance struct {
	Step          int                         `json:"step"`
	ObligationID  string                      `json:"obligationId"`
	Condition     string                      `json:"condition"`
	ObservationID string                      `json:"observationId"`
	NodeRef       int                         `json:"nodeRef,omitempty"`
	AuthorSource  string                      `json:"authorSource"`
	EvidenceRefs  []string                    `json:"evidenceRefs"`
	Scroll        *draftCheckScrollProvenance `json:"scroll,omitempty"`
}

type draftCheckScrollProvenance struct {
	Step                 int    `json:"step"`
	ContainerNodeRef     int    `json:"containerNodeRef"`
	HistoryCallID        string `json:"historyCallId"`
	HistoryObservationID string `json:"historyObservationId"`
}

type draftScrollSource struct {
	Container            screenNode
	HistoryCallID        string
	HistoryObservationID string
}

func normalizeDraftCheck(check draftCheck) (draftCheck, error) {
	if check.Condition == "" {
		check.Condition = "text"
	}
	switch check.Condition {
	case "text", "inputValue":
		if _, ok := check.Expected.(string); !ok {
			return draftCheck{}, errors.New("AGENT_DRAFT_CHECK_EXPECTED_INVALID")
		}
	case "checked":
		if _, ok := check.Expected.(bool); !ok {
			return draftCheck{}, errors.New("AGENT_DRAFT_CHECK_EXPECTED_INVALID")
		}
	case "visual":
		expected, ok := check.Expected.(string)
		if !ok || strings.TrimSpace(expected) == "" {
			return draftCheck{}, errors.New("AGENT_DRAFT_CHECK_EXPECTED_INVALID")
		}
	default:
		return draftCheck{}, errors.New("AGENT_DRAFT_CHECK_CONDITION_UNSUPPORTED")
	}
	return check, nil
}

func draftEvidenceRefs(refs []EvidenceRef) []string {
	out := make([]string, 0, len(refs))
	seen := make(map[string]bool, len(refs))
	for _, ref := range refs {
		if ref.Ref == "" || seen[ref.Ref] {
			continue
		}
		seen[ref.Ref] = true
		out = append(out, ref.Ref)
	}
	return out
}

func actionDraftSteps(session Session, checks []draftCheck, localSteps map[string]string) ([]recording.Step, draftProvenance, error) {
	byObservation := make(map[string][]draftCheck)
	for _, check := range checks {
		normalized, err := normalizeDraftCheck(check)
		if err != nil {
			return nil, draftProvenance{}, err
		}
		if normalized.ObservationID == "" {
			switch {
			case session.Screen != nil:
				normalized.ObservationID = session.Screen.ObservationID
			case session.Web != nil:
				normalized.ObservationID = session.Web.ObservationID
			}
		}
		byObservation[normalized.ObservationID] = append(byObservation[normalized.ObservationID], normalized)
	}
	provenance := draftProvenance{
		SessionID:    session.ID,
		Actions:      []draftActionProvenance{},
		Observations: []draftObservationProvenance{},
		Checks:       []draftCheckProvenance{},
	}
	observations := make(map[string]draftObservationProvenance)
	for _, call := range session.Calls {
		if call.Status != "done" || call.Method != "device.observe" && call.Method != "web.observe" {
			continue
		}
		observations[call.ID] = draftObservationProvenance{
			ObservationID: call.ID,
			Method:        call.Method,
			EvidenceRefs:  draftEvidenceRefs(call.Evidence),
		}
	}
	seenObservations := make(map[string]bool)
	addObservation := func(id string) []string {
		item, ok := observations[id]
		if id == "" || !ok {
			return []string{}
		}
		if !seenObservations[id] {
			seenObservations[id] = true
			provenance.Observations = append(provenance.Observations, item)
		}
		return item.EvidenceRefs
	}
	actions, assertions := 0, 0
	steps := make([]recording.Step, 0, len(session.Calls))
	appendAction := func(step recording.Step, callID, observationID string, nodeRef int) {
		stepIndex := len(steps)
		steps = append(steps, step)
		addObservation(observationID)
		provenance.Actions = append(provenance.Actions, draftActionProvenance{
			Step: stepIndex, Operation: step.Operation, CallID: callID,
			ObservationID: observationID, NodeRef: nodeRef,
		})
	}
	appendCheck := func(step recording.Step, check draftCheck, obligationID string, evidenceRefs []string, scroll *draftCheckScrollProvenance) {
		stepIndex := len(steps)
		steps = append(steps, step)
		provenance.Checks = append(provenance.Checks, draftCheckProvenance{
			Step: stepIndex, ObligationID: obligationID, Condition: check.Condition,
			ObservationID: check.ObservationID, NodeRef: check.NodeRef,
			AuthorSource: "author", EvidenceRefs: evidenceRefs, Scroll: scroll,
		})
	}
	localInputObservations := make(map[string]int)
	for _, call := range session.Calls {
		if call.Method != "agent.localInput" || call.Status != "done" {
			continue
		}
		observationID := stringValue(decode(call.Params)["observationId"])
		if observationID == "" {
			return nil, draftProvenance{}, errors.New("AGENT_DRAFT_LOCAL_INPUT_UNRESOLVED")
		}
		localInputObservations[observationID]++
		if localInputObservations[observationID] > 1 {
			return nil, draftProvenance{}, errors.New("AGENT_DRAFT_LOCAL_INPUT_AMBIGUOUS")
		}
	}
	for observationID := range localInputObservations {
		if _, ok := localSteps[observationID]; !ok {
			return nil, draftProvenance{}, errors.New("AGENT_DRAFT_LOCAL_INPUT_UNRESOLVED")
		}
	}
	for index, call := range session.Calls {
		if call.Status != "done" {
			continue
		}
		var (
			step recording.Step
			err  error
		)
		switch call.Method {
		case "device.observe", "web.observe":
			if index > 0 && call.Method == "device.observe" {
				if layer := replayableWaitLayer(session.Calls[index-1], call); layer != "" {
					if selector := confirmedTransition(session.Calls, index, byObservation); selector != nil {
						appendAction(recording.Step{Operation: "waitVisible", Params: map[string]any{"selector": selector}}, call.ID, call.ID, 0)
					}
					appendAction(recording.Step{Operation: "waitHidden", Params: map[string]any{
						"selector": map[string]any{"id": layer},
					}}, call.ID, call.ID, 0)
				}
			}
			for _, check := range byObservation[call.ID] {
				if check.Condition == "visual" {
					assertions++
					obligationID := fmt.Sprintf("check%d", assertions)
					evidenceRefs := addObservation(call.ID)
					appendCheck(recording.Step{Operation: "agent.check", Params: map[string]any{
						"expectation": check.Expected, "obligationId": obligationID,
					}}, draftCheck{
						ObservationID: call.ID, Condition: "visual", Expected: check.Expected,
					}, obligationID, evidenceRefs, nil)
					continue
				}
				var target *observedText
				for index := range call.Observed {
					if call.Observed[index].Ref == check.NodeRef {
						target = &call.Observed[index]
						break
					}
				}
				if target == nil || target.ID == "" {
					return nil, draftProvenance{}, errors.New("AGENT_DRAFT_CHECK_TARGET_INVALID")
				}
				if call.Method == "web.observe" && check.Condition != "text" {
					return nil, draftProvenance{}, errors.New("AGENT_DRAFT_CHECK_CONDITION_UNSUPPORTED")
				}
				switch check.Condition {
				case "text":
					if target.Editable || target.Text == "" {
						return nil, draftProvenance{}, errors.New("AGENT_DRAFT_CHECK_CONDITION_UNSUPPORTED")
					}
				case "inputValue":
					if !target.Editable {
						return nil, draftProvenance{}, errors.New("AGENT_DRAFT_CHECK_CONDITION_UNSUPPORTED")
					}
				case "checked":
					if target.Checked == nil {
						return nil, draftProvenance{}, errors.New("AGENT_DRAFT_CHECK_CONDITION_UNSUPPORTED")
					}
				}
				assertions++
				obligationID := fmt.Sprintf("check%d", assertions)
				evidenceRefs := addObservation(call.ID)
				var scroll *draftCheckScrollProvenance
				if positiveNativeTextCheck(check) {
					if source, ok := draftScrollSourceForCheck(session, index, call, *target); ok {
						stepIndex := len(steps)
						steps = append(steps, recording.Step{Operation: "scrollIntoViewIfNeeded", Params: map[string]any{
							"selector":  map[string]any{"id": target.ID},
							"container": map[string]any{"id": source.Container.ID},
						}})
						scroll = &draftCheckScrollProvenance{
							Step: stepIndex, ContainerNodeRef: source.Container.Ref,
							HistoryCallID: source.HistoryCallID, HistoryObservationID: source.HistoryObservationID,
						}
						addObservation(source.HistoryObservationID)
					}
				}
				if call.Method == "web.observe" {
					web := decode(call.Params)
					appendCheck(recording.Step{Operation: "web.assert", Params: map[string]any{
						"url": web["url"], "fragment": web["fragment"], "rootPath": web["rootPath"], "title": web["title"],
						"selector": map[string]any{"steps": []any{map[string]any{"kind": "css", "value": "#" + escapeCSSIdentifier(target.ID)}}},
						"expected": check.Expected, "obligationId": obligationID,
					}}, check, obligationID, evidenceRefs, nil)
					continue
				}
				selector := map[string]any{"id": target.ID}
				if check.Condition == "text" {
					selector = target.textSelector("")
				}
				appendCheck(recording.Step{Operation: "assert", Params: map[string]any{
					"selector": selector, "condition": check.Condition,
					"expected": check.Expected, "obligationId": obligationID,
				}}, check, obligationID, evidenceRefs, scroll)
			}
			delete(byObservation, call.ID)
			if localInputObservations[call.ID] == 0 {
				if name, ok := localSteps[call.ID]; ok {
					appendAction(recording.Step{Operation: "raw", Source: "await " + name + "(context)"}, call.ID, call.ID, 0)
					delete(localSteps, call.ID)
				}
			}
			continue
		case "agent.localInput":
			params := decode(call.Params)
			observationID := stringValue(params["observationId"])
			name, ok := localSteps[observationID]
			if !ok || observationID == "" {
				return nil, draftProvenance{}, errors.New("AGENT_DRAFT_LOCAL_INPUT_UNRESOLVED")
			}
			appendAction(recording.Step{Operation: "raw", Source: "await " + name + "(context)"}, call.ID, observationID, intParam(params["nodeRef"]))
			delete(localSteps, observationID)
			actions++
			continue
		case "web.click", "web.fill", "web.scroll":
			web, decodeErr := draftParams(call.Params)
			if decodeErr != nil {
				return nil, draftProvenance{}, decodeErr
			}
			if draftSensitive(web) {
				return nil, draftProvenance{}, errors.New("AGENT_DRAFT_SENSITIVE_INPUT")
			}
			step = recording.Step{Operation: call.Method, Params: web}
		case "device.act":
			step, err = draftActionStep(call.Params)
		case "app.launch", "app.stop":
			step, err = draftLaunchStep(call.Params)
			if call.Method == "app.stop" {
				step.Operation = "terminate"
			}
		default:
			continue
		}
		if err != nil {
			return nil, draftProvenance{}, err
		}
		params := decode(call.Params)
		appendAction(step, call.ID, stringValue(params["observationId"]), intParam(params["nodeRef"]))
		actions++
	}
	if len(byObservation) > 0 || len(localSteps) > 0 {
		return nil, draftProvenance{}, errors.New("AGENT_DRAFT_OBSERVATION_UNKNOWN")
	}
	if actions == 0 {
		return nil, draftProvenance{}, errors.New("AGENT_DRAFT_NO_ACTIONS")
	}
	return steps, provenance, nil
}

func positiveNativeTextCheck(check draftCheck) bool {
	expected, ok := check.Expected.(string)
	return check.Condition == "text" && ok && strings.TrimSpace(expected) != ""
}

func draftScrollSourceForCheck(session Session, callIndex int, call ToolCall, target observedText) (draftScrollSource, bool) {
	if call.Method != "device.observe" || call.ID == "" || session.Screen == nil ||
		session.Screen.ObservationID != call.ID || session.Screen.Truncated ||
		target.Ref < 1 || target.Ref > len(session.Screen.Nodes) || target.ID == "" {
		return draftScrollSource{}, false
	}

	screen := session.Screen
	targetNode := screen.Nodes[target.Ref-1]
	if targetNode.Ref != target.Ref || targetNode.ID != target.ID || screen.countIDs(target.ID) != 1 ||
		targetNode.Parent <= 0 {
		return draftScrollSource{}, false
	}

	parentRef := targetNode.Parent
	childRef := targetNode.Ref
	for parentRef != 0 {
		if parentRef < 0 || parentRef >= childRef || parentRef > len(screen.Nodes) {
			return draftScrollSource{}, false
		}
		parent := screen.Nodes[parentRef-1]
		if parent.Ref != parentRef {
			return draftScrollSource{}, false
		}
		if parent.Scrollable {
			if parent.ID == "" || screen.countIDs(parent.ID) != 1 {
				return draftScrollSource{}, false
			}
			source, ok := recordedScrollForContainer(session.Calls, callIndex, parent)
			if !ok {
				return draftScrollSource{}, false
			}
			return source, true
		}
		childRef = parentRef
		parentRef = parent.Parent
	}
	return draftScrollSource{}, false
}

func recordedScrollForContainer(calls []ToolCall, beforeIndex int, container screenNode) (draftScrollSource, bool) {
	for index := beforeIndex - 1; index >= 0; index-- {
		call := calls[index]
		if call.Method != "device.act" || call.Status != "done" {
			continue
		}
		params := decode(call.Params)
		if stringValue(params["action"]) != "scroll" || intParam(params["nodeRef"]) < 1 {
			continue
		}
		selector, _ := params["selector"].(map[string]any)
		observationID := stringValue(params["observationId"])
		if stringValue(selector["id"]) != container.ID || observationID == "" ||
			!hasCompletedObservationBefore(calls, index, observationID) {
			continue
		}
		return draftScrollSource{
			Container: container, HistoryCallID: call.ID, HistoryObservationID: observationID,
		}, true
	}
	return draftScrollSource{}, false
}

func hasCompletedObservationBefore(calls []ToolCall, beforeIndex int, observationID string) bool {
	for index := 0; index < beforeIndex; index++ {
		call := calls[index]
		if call.ID == observationID && call.Method == "device.observe" && call.Status == "done" {
			return true
		}
	}
	return false
}

// A caption shown on an action container in the compact view still belongs
// to its child in the native tree. Only waits include the text predicate.
func (node observedText) textSelector(text string) map[string]any {
	predicate := make(map[string]any)
	if text != "" {
		predicate["text"] = text
	}
	if node.CaptionClass == "" {
		predicate["id"] = node.ID
		return predicate
	}
	predicate["class"] = node.CaptionClass
	return map[string]any{"kind": "descendant", "ancestor": map[string]any{"id": node.ID}, "locator": predicate}
}

// A transient layer can be absent both before it appears and after it closes.
// Preserve the positive state observed before the tap only if the author also
// checks that same state on the immediate readback. Keep the check in place.
func confirmedTransition(calls []ToolCall, index int, checks map[string][]draftCheck) map[string]any {
	if index+2 >= len(calls) {
		return nil
	}
	action, readback := calls[index+1], calls[index+2]
	if action.Method != "device.act" || action.Status != "done" || decode(action.Params)["action"] != "tap" ||
		readback.Method != "device.observe" || readback.Status != "done" {
		return nil
	}
	if len(checks[readback.ID]) == 0 {
		return nil
	}
	before := make(map[string]string)
	for _, node := range calls[index-1].Observed {
		before[node.ID] = node.Text
	}
	changed := make(map[string]string)
	for _, node := range calls[index].Observed {
		if old := before[node.ID]; old != "" && node.Text != old {
			changed[node.ID] = node.Text
		}
	}
	for _, node := range readback.Observed {
		if node.Text == "" || sensitiveText(node.Text) || changed[node.ID] != node.Text {
			continue
		}
		for _, check := range checks[readback.ID] {
			if check.NodeRef == node.Ref && check.Condition == "text" && check.Expected == node.Text {
				return node.textSelector(node.Text)
			}
		}
	}
	return nil
}

// Preserve a recorded wait only when the rest of the named layer set
// stayed the same. A navigation to another page supplies no such evidence.
func disappearedLayer(before, after ToolCall) string {
	if before.Method != "device.observe" || before.Status != "done" {
		return ""
	}
	type observation struct {
		AppID  string   `json:"appId"`
		Source string   `json:"source"`
		Layers []string `json:"visibleLayers"`
	}
	var old, next observation
	if json.Unmarshal(before.Result, &old) != nil || json.Unmarshal(after.Result, &next) != nil ||
		old.AppID == "" || old.AppID != next.AppID || old.Source != "live" || next.Source != "live" {
		return ""
	}
	return disappearedLayerIDs(old.Layers, next.Layers)
}

// replayableWaitLayer names the one layer a replay must wait out before the
// steps that follow this observation. Two evidenced sources qualify. A model
// wait (waitForChange) accepts the disappeared layer the model itself waited
// for. A validation discard (beforeInput) is not a model wait and must never
// be reported as one: the frame instead carries the covering-candidate layer
// the pre-dispatch check proved over the cancelled input's target, and only
// when the frame pair evidences exactly that layer as disappeared does the
// wait the discarded input silently needed become replayable.
func replayableWaitLayer(before, after ToolCall) string {
	params := decode(after.Params)
	layer := disappearedLayer(before, after)
	if layer == "" {
		return ""
	}
	if params["waitForChange"] == true {
		return layer
	}
	if params["beforeInput"] != true {
		return ""
	}
	change, ok := params["change"].(map[string]any)
	if !ok || stringValue(change["reason"]) != "overlay_cleared" || stringValue(change["layer"]) != layer {
		return ""
	}
	return layer
}

// disappearedLayerIDs accepts exactly one layer leaving the projection while
// every other layer stays in place and in order. Anything more — navigation,
// rearrangement, simultaneous appearance — is not a layer closing and must
// not be mistaken for one.
func disappearedLayerIDs(previous, current []string) string {
	if current == nil || len(previous) > arrayBudget || len(previous) != len(current)+1 {
		return ""
	}
	for index, id := range previous {
		if id != "" && !slices.Contains(current, id) && slices.Equal(previous[:index], current[:index]) &&
			slices.Equal(previous[index+1:], current[index:]) {
			return id
		}
	}
	return ""
}

func draftParams(raw json.RawMessage) (map[string]any, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return map[string]any{}, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var params map[string]any
	if decoder.Decode(&params) != nil || params == nil || decoder.Decode(new(any)) != io.EOF {
		return nil, errors.New("AGENT_DRAFT_PARAMS_INVALID")
	}
	return params, nil
}

func draftActionStep(raw json.RawMessage) (recording.Step, error) {
	params, err := draftParams(raw)
	if err != nil {
		return recording.Step{}, err
	}
	if draftSensitive(params) {
		return recording.Step{}, errors.New("AGENT_DRAFT_SENSITIVE_INPUT")
	}
	if err := expandRepeatedInput(params); err != nil {
		return recording.Step{}, err
	}
	action, _ := params["action"].(string)
	if strings.TrimSpace(action) == "" {
		return recording.Step{}, errors.New("AGENT_DRAFT_ACTION_REQUIRED")
	}
	selector, hasSelector := params["selector"].(map[string]any)
	coordinate := params["x"] != nil || params["y"] != nil
	switch action {
	case "tap", "click":
		if !hasSelector || len(selector) == 0 {
			if coordinate {
				return recording.Step{}, errors.New("AGENT_DRAFT_COORDINATES_UNSUPPORTED")
			}
			return recording.Step{}, errors.New("RECORDED_SELECTOR_REQUIRED")
		}
		step := recording.Step{Operation: "tap", Params: map[string]any{"selector": selector}}
		if app := draftApp(params); app != nil {
			step.Params["app"] = app
		}
		return step, nil
	case "longPress":
		if !hasSelector || len(selector) == 0 {
			if coordinate {
				return recording.Step{}, errors.New("AGENT_DRAFT_COORDINATES_UNSUPPORTED")
			}
			return recording.Step{}, errors.New("RECORDED_SELECTOR_REQUIRED")
		}
		step := recording.Step{Operation: "longPress", Params: map[string]any{"selector": selector}}
		if app := draftApp(params); app != nil {
			step.Params["app"] = app
		}
		if duration, ok := params["durationMs"]; ok {
			step.Params["durationMs"] = duration
		}
		return step, nil
	case "type":
		if !hasSelector || len(selector) == 0 {
			return recording.Step{}, errors.New("RECORDED_SELECTOR_REQUIRED")
		}
		if draftSensitiveSelector(selector) {
			return recording.Step{}, errors.New("AGENT_DRAFT_SENSITIVE_INPUT")
		}
		text, ok := params["text"].(string)
		if !ok {
			return recording.Step{}, errors.New("RECORDED_TEXT_REQUIRED")
		}
		if text == redactedValue {
			return recording.Step{}, errors.New("AGENT_DRAFT_SENSITIVE_INPUT")
		}
		step := recording.Step{Operation: "type", Params: map[string]any{
			"selector": selector,
			"text":     text,
			"replace":  params["replace"] == true,
		}}
		if app := draftApp(params); app != nil {
			step.Params["app"] = app
		}
		return step, nil
	case "scroll":
		if !hasSelector || len(selector) == 0 {
			if coordinate {
				return recording.Step{}, errors.New("AGENT_DRAFT_COORDINATES_UNSUPPORTED")
			}
			return recording.Step{}, errors.New("RECORDED_SELECTOR_REQUIRED")
		}
		direction, _ := params["direction"].(string)
		return recording.ScrollStep(selector, direction, draftApp(params))
	case "key":
		key, ok := params["key"].(string)
		if !ok || key == "" {
			return recording.Step{}, errors.New("RECORDED_KEY_REQUIRED")
		}
		return recording.Step{Operation: "key", Params: map[string]any{"key": key}}, nil
	case "back", "home":
		return recording.Step{Operation: "key", Params: map[string]any{"key": action}}, nil
	case "swipe", "tapPoint":
		return recording.Step{}, errors.New("AGENT_DRAFT_COORDINATES_UNSUPPORTED")
	case "launch", "terminate", "stop":
		step, err := draftLaunchStep(raw)
		if action == "stop" {
			step.Operation = "terminate"
		}
		return step, err
	default:
		return recording.Step{}, errors.New("RECORDED_OPERATION_UNSUPPORTED")
	}
}

func draftLaunchStep(raw json.RawMessage) (recording.Step, error) {
	params, err := draftParams(raw)
	if err != nil {
		return recording.Step{}, err
	}
	if SensitiveLaunchParams(params) {
		return recording.Step{}, errors.New("AGENT_DRAFT_SENSITIVE_INPUT")
	}
	app, _ := params["appId"].(string)
	if strings.TrimSpace(app) == "" {
		app, _ = params["app"].(string)
	}
	if strings.TrimSpace(app) == "" {
		return recording.Step{}, errors.New("AGENT_DRAFT_APP_REQUIRED")
	}
	step := recording.Step{Operation: "launch", Params: map[string]any{"app": app}}
	for _, key := range []string{"arguments", "abilityName"} {
		if value, ok := params[key]; ok {
			step.Params[key] = value
		}
	}
	return step, nil
}

func draftApp(params map[string]any) any {
	if value := params["app"]; value != nil {
		return value
	}
	return params["expectedApp"]
}

func draftSensitiveSelector(selector map[string]any) bool {
	var text strings.Builder
	var visit func(any)
	visit = func(value any) {
		switch typed := value.(type) {
		case map[string]any:
			for _, item := range typed {
				visit(item)
			}
		case []any:
			for _, item := range typed {
				visit(item)
			}
		case string:
			text.WriteString(" ")
			text.WriteString(strings.ToLower(typed))
		}
	}
	visit(selector)
	joined := text.String()
	for _, marker := range []string{"password", "passwd", "passcode", "密码", "口令", "验证码", "otp", "secret", "token"} {
		if strings.Contains(joined, marker) {
			return true
		}
	}
	return false
}
