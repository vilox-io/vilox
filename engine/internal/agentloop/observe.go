package agentloop

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/model"
)

func (s *Service) preserveObservation(ctx context.Context, workspace, method string, result any) (any, []EvidenceRef, error) {
	object, ok := result.(map[string]any)
	if s.Evidence == nil || !ok || (method != "device.observe" && method != "web.observe") {
		return result, nil, nil
	}
	refs := []EvidenceRef{}
	if method == "web.observe" {
		return s.preserveWebSnapshot(ctx, workspace, object, refs)
	}
	save := func(kind string, body []byte) error {
		item, err := s.Evidence.PutDurable(ctx, workspace, kind, body)
		if err != nil {
			return err
		}
		refs = append(refs, EvidenceRef{Kind: kind, Ref: item.EvidenceID})
		object[kind] = map[string]any{"evidenceId": item.EvidenceID, "bytes": len(body)}
		return nil
	}
	if encoded, ok := object["screenshot"].(string); ok && encoded != "" {
		body, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil || len(body) == 0 {
			return nil, nil, errors.New("AGENT_SCREENSHOT_INVALID")
		}
		if err := save("screenshot", body); err != nil {
			return nil, nil, err
		}
	}
	if tree := object["tree"]; tree != nil {
		body, err := json.Marshal(tree)
		if err != nil {
			return nil, refs, err
		}
		if err := save("tree", body); err != nil {
			return nil, refs, err
		}
	}
	return object, refs, nil
}

// preserveWebSnapshot archives the DOM snapshot web.inspect captured into the
// transient lane. The raw capture carries form values and raw URLs, so it can
// never be copied verbatim: the durable record is the de-valued projection
// built here from one read of the transient bytes. Once the archive exists,
// the transient original is destroyed; nothing in the engine reads it again.
func (s *Service) preserveWebSnapshot(ctx context.Context, workspace string, object map[string]any, refs []EvidenceRef) (any, []EvidenceRef, error) {
	id, ok := object["evidenceId"].(string)
	if !ok || id == "" {
		return object, refs, nil
	}
	body, _, err := s.Evidence.ReadOwned(ctx, id, workspace)
	if err != nil {
		return nil, nil, err
	}
	var capture contracts.WebInspection
	if err := json.Unmarshal(body, &capture); err != nil {
		s.Evidence.Delete(id)
		return nil, nil, errors.New("EVIDENCE_ARCHIVE_INVALID")
	}
	archived, err := json.Marshal(archiveWebInspection(capture))
	if err != nil {
		return nil, nil, errors.New("EVIDENCE_ARCHIVE_INVALID")
	}
	stored, err := s.Evidence.PutDurable(ctx, workspace, "dom_snapshot", archived)
	if err != nil {
		return nil, nil, err
	}
	object["evidenceId"] = stored.EvidenceID
	refs = append(refs, EvidenceRef{Kind: "evidence", Ref: stored.EvidenceID})
	// The session record now references only the de-valued durable copy, so
	// the raw transient capture must not survive the archival point. Only the
	// exact id this observe read is destroyed; durable rows and other owners'
	// transient items are never touched. A repeated observe of an unchanged
	// page dedupes into the same durable row, in which case the ids coincide
	// and the row is durable, so deletion stays a no-op by construction.
	if stored.EvidenceID != id {
		s.Evidence.Delete(id)
	}
	return object, refs, nil
}

func (s *Service) describeObservation(ctx context.Context, session Session, result any, refs []EvidenceRef, question string) error {
	if session.Screen == nil {
		return errors.New("AGENT_LIVE_OBSERVATION_REQUIRED")
	}
	if session.Screen.Protected || session.Screen.ValuesRedacted {
		return errors.New("AGENT_PROTECTED_SCREEN")
	}
	object, ok := result.(map[string]any)
	if !ok {
		return errors.New("AGENT_LIVE_OBSERVATION_REQUIRED")
	}
	for _, ref := range refs {
		if ref.Kind != "screenshot" {
			continue
		}
		raw, err := s.DescribeScreen(ctx, session.WorkspaceID, session.ID, ref.Ref, question)
		if err != nil {
			return err
		}
		grounding, err := model.ParseScreenGrounding(raw, ref.Ref)
		if err != nil {
			return err
		}
		object["description"] = grounding.Description
		structured := map[string]any{"evidenceRef": grounding.EvidenceRef}
		if len(grounding.Regions) > 0 {
			structured["regions"] = grounding.Regions
		}
		object["grounding"] = structured
		return nil
	}
	return errors.New("SCREENSHOT_UNAVAILABLE")
}

// Wait on a change in the projected screen. Animation pixels and capture
// timestamps cannot advance a decision. No input is issued by this wait.
func (s *Service) waitForScreenChange(ctx context.Context, session Session) (Session, error) {
	return s.executeTool(ctx, session, "device.observe", map[string]any{
		"tree": true, "deviceId": session.Screen.DeviceID, "waitForChange": true,
	})
}

// A navigation animation can expose both page trees with the same named
// controls but different text. A second identical projection is a genuine
// repeated control, so keep it for normal scoped selector resolution.
func conflictingLabels(screen *liveScreen) bool {
	if screen == nil {
		return false
	}
	seen := make(map[string]string)
	for _, node := range screen.Nodes {
		if node.ID == "" || node.Text == "" {
			continue
		}
		if text, ok := seen[node.ID]; ok && text != node.Text {
			return true
		}
		seen[node.ID] = node.Text
	}
	return false
}

// The compact node list is only one part of the live decision state. A
// boundary or privacy class can change beyond the 120-node projection while
// the projected nodes remain byte-for-byte equal.
func sameObservedScreen(current, previous *liveScreen) bool {
	if current == nil || previous == nil {
		return false
	}
	return current.Truncated == previous.Truncated &&
		current.KeyboardVisible == previous.KeyboardVisible &&
		current.WebViewBoundary == previous.WebViewBoundary &&
		current.Protected == previous.Protected &&
		current.ValuesRedacted == previous.ValuesRedacted &&
		reflect.DeepEqual(current.Nodes, previous.Nodes)
}

type liveObservationKey struct{}

func requireLiveObservation(ctx context.Context) context.Context {
	return context.WithValue(ctx, liveObservationKey{}, true)
}

func liveObservationRequired(ctx context.Context) bool {
	required, _ := ctx.Value(liveObservationKey{}).(bool)
	return required
}

func (s *Service) callTool(ctx context.Context, session Session, method string, params map[string]any) (any, error) {
	if method == "device.act" {
		if err := expandRepeatedInput(params); err != nil {
			return nil, err
		}
	}
	wait := method == "device.observe" && params["waitForChange"] == true && session.Screen != nil
	var afterAction bool
	var launchedApp string
	if n := len(session.Calls); method == "device.observe" && n >= 2 && session.Calls[n-1].Status == "running" {
		previous := session.Calls[n-2]
		if previous.Status == "done" {
			afterAction = previous.Method == "device.act"
			if previous.Method == "app.launch" {
				launchedApp = stringValue(decode(previous.Params)["appId"])
			}
		}
	}
	targetApp := ""
	if method == "device.observe" {
		targetApp = stringValue(session.Target.App)
	}
	parent := ctx
	if wait || afterAction || launchedApp != "" || targetApp != "" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
	}
	var transition *liveScreen
	appMismatch := false
	// The last evaluated frame's foreground facts: they decide which terminal
	// verdict an exhausted budget reports and which frame is worth archiving.
	lastApp := ""
	lastSystemForeground := false
	var lastFrame map[string]any
	terminal := func(err error) (any, error) {
		if ctx.Err() != context.DeadlineExceeded || parent.Err() != nil {
			return nil, err
		}
		if appMismatch {
			return nil, s.foregroundFailure(ctx, session.WorkspaceID, lastApp, lastSystemForeground, lastFrame)
		}
		// An agent wait asks for a change, not an assertion. Keep the last
		// complete observation and report that no change was observed.
		if wait && lastFrame != nil && errors.Is(err, context.DeadlineExceeded) {
			lastFrame["waitOutcome"] = "unchanged"
			return lastFrame, nil
		}
		return nil, err
	}
	for {
		result, err := s.Call(ctx, session.WorkspaceID, method, params)
		if err != nil {
			// A read that the budget interrupts mid-flight carries no new
			// frame, so the verdict still belongs to the last evaluated one.
			return terminal(err)
		}
		value, err := jsonValue(result)
		if err != nil || method != "device.observe" {
			return value, err
		}
		view, _ := value.(map[string]any)
		if (session.liveDecision() || liveObservationRequired(ctx)) && (view["source"] != "live" || view["stale"] != false) {
			return nil, errors.New("AGENT_LIVE_OBSERVATION_REQUIRED")
		}
		// The foreground ownership fact stands on its own, ahead of every
		// convergence condition: no wrong-app frame may settle a wait, an
		// after-action readback or a plain observation. It is re-evaluated
		// per frame, so a target that returns to the foreground converges
		// normally no matter how long it was absent.
		appMismatch = targetApp != "" && stringValue(view["appId"]) != targetApp
		if appMismatch {
			lastApp = stringValue(view["appId"])
			lastSystemForeground, _ = view["systemForeground"].(bool)
			lastFrame = view
		}
		switch {
		case launchedApp != "":
			// Launch acceptance may precede the first foreground frame. A
			// targeted session never completes a launch of another app
			// (AGENT_APP_SWITCH_DENIED), so a launched app here is always the
			// session target and appMismatch already tracks its absence; this
			// case only decides which frame settles the readback.
			if view["appId"] == launchedApp && view["source"] == "live" && view["stale"] == false {
				return value, nil
			}
		case appMismatch:
			// The target app leaving the foreground is a legitimate
			// intermediate state: executor recovery, a system sheet or a
			// transient user switch all suspend it while it stays installed.
			// Nothing returns here: the loop keeps polling inside the budget,
			// and only a mismatch still standing when the budget ends becomes
			// the app change this verdict protects inputs against. Declared
			// system dialogs in front of the target are answered inside the
			// session's own read path, so a converging frame here is already
			// the settled screen; what still mismatches at the deadline is
			// either an undeclared system surface or a genuinely different
			// foreground, and both fail the input they were about to validate.
		case wait:
			next := session.observedScreen(ToolCall{Params: encode(params)}, view)
			if next == nil || next.AppID != session.Screen.AppID || !sameObservedScreen(next, session.Screen) {
				return value, nil
			}
			lastFrame = view
		case afterAction:
			current := compactScreen(ToolCall{}, view)
			if !conflictingLabels(current) || transition != nil && reflect.DeepEqual(current.Nodes, transition.Nodes) {
				return value, nil
			}
			transition = current
		default:
			return value, nil
		}
		select {
		case <-ctx.Done():
			return terminal(ctx.Err())
		case <-time.After(150 * time.Millisecond):
		}
	}
}

// foregroundFailure is the terminal verdict for a convergence budget that
// expired with the target app still out of the foreground. An undeclared
// system-owned foreground is its own failure class: the session cannot act
// there and nothing declared it answerable, so the audit must be able to tell
// it apart from the target being replaced by another application. Either way
// the last mismatched frame is archived as durable evidence — the failure
// record so far carried only a bare error code with no proof of what the
// device actually showed.
func (s *Service) foregroundFailure(ctx context.Context, workspace, foreground string, system bool, frame map[string]any) error {
	evidence := ""
	if frame != nil && s.Evidence != nil {
		if _, refs, err := s.preserveObservation(ctx, workspace, "device.observe", frame); err == nil {
			for _, ref := range refs {
				if ref.Kind == "tree" {
					evidence = ref.Ref
					break
				}
			}
			if evidence == "" && len(refs) > 0 {
				evidence = refs[0].Ref
			}
		}
	}
	detail := ""
	if foreground != "" {
		detail = fmt.Sprintf(": foreground %s", foreground)
	}
	if evidence != "" {
		detail += fmt.Sprintf(", evidence %s", evidence)
	}
	if system {
		return fmt.Errorf("AGENT_SYSTEM_DIALOG_UNHANDLED%s", detail)
	}
	return fmt.Errorf("AGENT_APP_CHANGED%s", detail)
}

// A model decision can outlive the screen it addressed. Revalidate the input
// against a fresh tree before dispatch, and return the new observation
// instead of applying the stale input when its own target no longer holds.
// The validation scope is the input's target domain, never whole-screen
// equality: the device-side act-time guard already re-checks the live
// target's identity, visibility, enablement, stability and occlusion at
// dispatch, so the host asks the semantic question — does the selector still
// resolve to one target carrying the same facts the decision relied on.
// Whole-screen byte equality cannot answer that question: accessibility
// metadata like focus drifts without invalidating any input, and virtual
// WebView trees never settle into two identical projections, which used to
// cancel every input on a static page until the step budget ran out.
// Web inputs are outside this surface on purpose: web.observe is itself the
// freshest read of the page, and web.click/web.fill revalidate their target
// at dispatch against the DOM binding generation inside webOperation.
func (s *Service) checkActionScreen(ctx context.Context, session Session, params map[string]any) (any, map[string]any, error) {
	if session.Screen == nil {
		return nil, nil, errors.New("AGENT_LIVE_OBSERVATION_REQUIRED")
	}
	observe := map[string]any{"deviceId": session.Screen.DeviceID, "tree": true}
	result, err := s.callTool(ctx, session, "device.observe", observe)
	if err != nil {
		return nil, nil, err
	}
	view, _ := result.(map[string]any)
	current := compactScreen(ToolCall{Params: encode(observe)}, view)
	if current == nil {
		return nil, nil, errors.New("AGENT_LIVE_OBSERVATION_REQUIRED")
	}
	if current.AppID != session.Screen.AppID {
		return nil, nil, errors.New("AGENT_APP_CHANGED")
	}
	if change := validateActionTarget(session.Screen, current, params); change != nil {
		return result, change, nil
	}
	if change := s.overlayClearedChange(ctx, session, current, params); change != nil {
		return result, change, nil
	}
	if repeatTapFeedbackChanged(session, current, params) {
		return result, map[string]any{"reason": "tap_feedback_changed", "action": "tap"}, nil
	}
	return nil, nil, nil
}

// A submit button can remain actionable while its result arrives elsewhere
// on the page. Reuse the pre-dispatch frame to let the model see that result
// before it repeats the tap. A deliberate repeat on a stable page still runs.
func repeatTapFeedbackChanged(session Session, current *liveScreen, params map[string]any) bool {
	n := len(session.Calls)
	if n < 2 || params["action"] != "tap" || params["source"] == "demonstration" {
		return false
	}
	tap, readback := session.Calls[n-2], session.Calls[n-1]
	if tap.Method != "device.act" || tap.Outcome != OutcomeApplied || tap.Turn != session.Turn ||
		readback.Method != "device.observe" || readback.Status != "done" {
		return false
	}
	prior := decode(tap.Params)
	if prior["action"] != "tap" || params["selector"] == nil || !reflect.DeepEqual(prior["selector"], params["selector"]) {
		return false
	}
	previous := make(map[string]string)
	for _, item := range session.Screen.observedText() {
		previous[item.ID] = item.Text
	}
	for _, item := range current.observedText() {
		if item.Text != "" && previous[item.ID] != item.Text {
			return true
		}
	}
	return false
}

// projectedLayerIDs is the exact textless-leaf set the recorded observation
// reports as visibleLayers. Validation must compare the same projection the
// archive carries; inventing a second definition here would compare against
// evidence nobody can reproduce.
func projectedLayerIDs(screen *liveScreen) []string {
	if screen == nil || screen.Truncated {
		return nil
	}
	children := make(map[int]struct{}, len(screen.Nodes))
	for _, node := range screen.Nodes {
		if node.Parent != 0 {
			children[node.Parent] = struct{}{}
		}
	}
	visible := []string{}
	for _, node := range screen.Nodes {
		if node.ID != "" && node.Text == "" && !node.Editable && !node.Protected {
			if _, hasChildren := children[node.Ref]; hasChildren {
				continue
			}
			visible = append(visible, node.ID)
		}
	}
	return visible
}

// overlayClearedChange recognizes the one stale-decision case target facts
// cannot see: the control the input addresses is unchanged, but a covering
// candidate the deciding frame carried over it has disappeared while the
// model waited. Layer membership and geometry cannot prove z-order, so this
// never claims an actual occlusion existed; it proves a covering candidate
// changed, and a changed covering candidate is enough to distrust a tap
// decided against the earlier frame. The input is cancelled and the fresh
// frame becomes the decision basis — the same path target invalidation
// already takes. The proof is deliberately narrow: exactly one projected
// layer disappears with every other layer unchanged in order, and the
// deciding frame's archived tree shows that layer as a visible,
// textless node fully containing the tap target outside both subtrees.
// Geometry stays inside validation and the draft gate; neither the model
// projection nor the change record carries bounds.
func (s *Service) overlayClearedChange(ctx context.Context, session Session, fresh *liveScreen, params map[string]any) map[string]any {
	if stringValue(params["action"]) != "tap" {
		return nil
	}
	selector, resolvable := actionTargetLocator(params)
	if !resolvable || stringValue(selector["kind"]) == "descendant" {
		return nil
	}
	targetID := stringValue(selector["id"])
	if targetID == "" || s.Evidence == nil {
		return nil
	}
	deciding := decidingObservation(session)
	if deciding == nil || deciding.Method != "device.observe" || deciding.Status != "done" {
		return nil
	}
	layer := disappearedLayerIDs(projectedLayerIDs(session.Screen), projectedLayerIDs(fresh))
	if layer == "" || layer == targetID {
		return nil
	}
	var treeRef string
	for _, ref := range deciding.Evidence {
		if ref.Kind == "tree" && ref.Ref != "" {
			treeRef = ref.Ref
			break
		}
	}
	if treeRef == "" {
		return nil
	}
	body, _, err := s.Evidence.ReadOwned(ctx, treeRef, session.WorkspaceID)
	if err != nil {
		return nil
	}
	var roots []contracts.UINode
	if json.Unmarshal(body, &roots) != nil {
		return nil
	}
	if !overlayCoversTarget(roots, layer, targetID) {
		return nil
	}
	node := baselineTargetNode(session.Screen, params)
	change := map[string]any{
		"action":  stringValue(params["action"]),
		"nodeRef": params["nodeRef"],
		"target":  targetFactsSummary(node),
		"reason":  "overlay_cleared",
		"layer":   layer,
	}
	return change
}

// decidingObservation names the call whose frame the input was decided
// against. A chain of beforeInput revalidations always revalidates against
// the latest recorded observation, which is exactly the last device.observe
// in the session record.
func decidingObservation(session Session) *ToolCall {
	if session.Screen == nil || session.Screen.ObservationID == "" {
		return nil
	}
	for index := len(session.Calls) - 1; index >= 0; index-- {
		call := &session.Calls[index]
		if call.ID == session.Screen.ObservationID {
			return call
		}
	}
	return nil
}

// baselineTargetNode resolves the control an input actually dispatches
// against: the selector may address a caption node through its parent
// control, so the comparison walks to that control while the original
// nodeRef stays available for diagnosis.
func baselineTargetNode(baseline *liveScreen, params map[string]any) screenNode {
	ref, ok := contracts.JSONInteger(params["nodeRef"])
	if !ok || ref < 1 || ref > int64(len(baseline.Nodes)) {
		return screenNode{}
	}
	dispatchRef := int(ref)
	for {
		parentRef := baseline.sameTextControlParent(dispatchRef)
		if parentRef == dispatchRef {
			break
		}
		dispatchRef = parentRef
	}
	return baseline.Nodes[dispatchRef-1]
}

// overlayCoversTarget checks the covering-candidate facts inside one archived
// frame in a single walk: the layer node is visible, textless and childless,
// the tap target's bounds are non-empty, valid and fully contained in the
// layer's, and neither node sits inside the other's subtree. Sibling order
// is never consulted — containment plus the layer set is the entire proof,
// and it says nothing about actual z-order.
func overlayCoversTarget(roots []contracts.UINode, layerID, targetID string) bool {
	type located struct {
		node   contracts.UINode
		inside bool
	}
	var layer, target located
	layerCount, targetCount := 0, 0
	var walk func(nodes []contracts.UINode, insideLayer, insideTarget bool)
	walk = func(nodes []contracts.UINode, insideLayer, insideTarget bool) {
		for _, node := range nodes {
			nowInLayer := insideLayer || node.ID == layerID
			nowInTarget := insideTarget || node.ID == targetID
			if node.ID == layerID {
				layerCount++
				layer = located{node: node, inside: insideTarget}
			}
			if node.ID == targetID {
				targetCount++
				target = located{node: node, inside: insideLayer}
			}
			walk(node.Children, nowInLayer, nowInTarget)
		}
	}
	walk(roots, false, false)
	if layerCount != 1 || targetCount != 1 {
		return false
	}
	// A layer inside the target's own subtree cannot occlude it, and a layer
	// that contains the target as its descendant is a page structure, not a
	// sibling overlay.
	if layer.inside || target.inside {
		return false
	}
	// A pointer interceptor need not expose an accessibility click action.
	// Revalidate on disappearance without assuming that the layer took a tap.
	if layer.node.Visible == nil || !*layer.node.Visible || layer.node.Text != "" {
		return false
	}
	if len(layer.node.Children) != 0 {
		return false
	}
	if len(layer.node.Bounds) != 4 || len(target.node.Bounds) != 4 {
		return false
	}
	lb, tb := layer.node.Bounds, target.node.Bounds
	if tb[2] <= tb[0] || tb[3] <= tb[1] || lb[2] <= lb[0] || lb[3] <= lb[1] {
		return false
	}
	return lb[0] <= tb[0] && lb[1] <= tb[1] && lb[2] >= tb[2] && lb[3] >= tb[3]
}

// validateActionTarget compares the input's own target between the deciding
// observation and a fresh one. A nil result validates the input. The change
// record names the exact target and the diverged fact, so the model's
// feedback and the archived observation carry the reason the input was
// discarded instead of a bare "screen changed" claim — and an empty or
// contradictory record exposes a bug in this comparison rather than hiding
// behind noise. Position in the projection is never compared: a rearranged
// screen does not invalidate an input the target still answers, only the
// target's own facts do. Focus is excluded from those facts because it
// drifts without invalidating the input, while checked and selected state
// flips invert what the same input would do.
func validateActionTarget(baseline, fresh *liveScreen, params map[string]any) map[string]any {
	ref, ok := contracts.JSONInteger(params["nodeRef"])
	if !ok || ref < 1 || ref > int64(len(baseline.Nodes)) {
		// Inputs without a node target (back, key) have no target domain to
		// revalidate; the app identity check in checkActionScreen is their
		// whole validation surface.
		return nil
	}
	target, resolvable := actionTargetLocator(params)
	if !resolvable {
		// A selector form this projection cannot interpret still reaches the
		// device, whose resolver is authoritative for the dispatch encoding.
		return nil
	}
	node := baselineTargetNode(baseline, params)
	matches := resolveScreenTarget(fresh, target)
	change := map[string]any{
		"action":  stringValue(params["action"]),
		"nodeRef": ref,
		"target":  targetFactsSummary(node),
	}
	switch len(matches) {
	case 1:
	case 0:
		change["reason"] = "target_absent"
		if fresh.Truncated {
			change["truncated"] = true
		}
		return change
	default:
		change["reason"] = "target_ambiguous"
		change["matches"] = len(matches)
		return change
	}
	if fact, before, after, diverged := firstFactChange(node, matches[0]); diverged {
		change["reason"] = "fact_changed"
		change["fact"] = fact
		change["before"] = before
		change["after"] = after
		return change
	}
	return nil
}

// actionTargetLocator reads the exact selector the dispatch will carry. The
// boolean reports whether the form is interpretable at projection level at
// all; anything else still reaches the device, whose resolver is
// authoritative for the dispatch encoding.
func actionTargetLocator(params map[string]any) (map[string]any, bool) {
	if selector, ok := params["selector"].(map[string]any); ok && len(selector) > 0 {
		if stringValue(selector["kind"]) == "descendant" {
			ancestor, _ := selector["ancestor"].(map[string]any)
			locator, _ := selector["locator"].(map[string]any)
			return selector, stringValue(ancestor["id"]) != "" && len(locator) > 0
		}
		return selector, selector["id"] != nil || selector["text"] != nil || selector["label"] != nil
	}
	return nil, false
}

// resolveScreenTarget applies a dispatch locator to the fresh projection.
// Repeats are matches like any other: the input was decided against one
// unique resolution, so a rearranged screen that makes it ambiguous no
// longer carries the decided meaning.
func resolveScreenTarget(screen *liveScreen, target map[string]any) []screenNode {
	if stringValue(target["kind"]) == "descendant" {
		ancestor, _ := target["ancestor"].(map[string]any)
		locator, _ := target["locator"].(map[string]any)
		ancestorID := stringValue(ancestor["id"])
		var matches []screenNode
		seen := map[int]bool{}
		for ref := 1; ref <= len(screen.Nodes); ref++ {
			if screen.Nodes[ref-1].ID != ancestorID {
				continue
			}
			for descendant := 1; descendant <= len(screen.Nodes); descendant++ {
				if !seen[descendant] && screen.isDescendant(descendant, ref) && matchTarget(locator, screen.Nodes[descendant-1]) {
					seen[descendant] = true
					matches = append(matches, screen.Nodes[descendant-1])
				}
			}
		}
		return matches
	}
	var matches []screenNode
	for _, node := range screen.Nodes {
		if matchTarget(target, node) {
			matches = append(matches, node)
		}
	}
	return matches
}

// The target facts an input's meaning depends on: what the control is, what
// it says, and whether the action can still be applied to it. Focus is not
// among them — it is volatile accessibility metadata, not input semantics.
func firstFactChange(before, after screenNode) (string, any, any, bool) {
	if before.ID != after.ID {
		return "id", before.ID, after.ID, true
	}
	if before.Text != after.Text {
		return "text", before.Text, after.Text, true
	}
	if before.Label != after.Label {
		return "label", before.Label, after.Label, true
	}
	if before.Role != after.Role {
		return "role", before.Role, after.Role, true
	}
	if before.Enabled != after.Enabled {
		return "enabled", before.Enabled, after.Enabled, true
	}
	if before.Clickable != after.Clickable {
		return "clickable", before.Clickable, after.Clickable, true
	}
	if before.CoveredByKeyboard != after.CoveredByKeyboard {
		return "coveredByKeyboard", before.CoveredByKeyboard, after.CoveredByKeyboard, true
	}
	if before.Editable != after.Editable {
		return "editable", before.Editable, after.Editable, true
	}
	if before.Scrollable != after.Scrollable {
		return "scrollable", before.Scrollable, after.Scrollable, true
	}
	if before.InputProtection != after.InputProtection {
		return "inputProtection", before.InputProtection, after.InputProtection, true
	}
	if !sameBoolState(before.Checked, after.Checked) {
		return "checked", boolStateValue(before.Checked), boolStateValue(after.Checked), true
	}
	if !sameBoolState(before.Selected, after.Selected) {
		return "selected", boolStateValue(before.Selected), boolStateValue(after.Selected), true
	}
	return "", nil, nil, false
}

func sameBoolState(left, right *bool) bool {
	if left == nil || right == nil {
		return left == right
	}
	return *left == *right
}

func boolStateValue(value *bool) any {
	if value == nil {
		return nil
	}
	return *value
}

// targetFactsSummary is the privacy-safe identity the change record carries:
// projected text is empty for protected and unknown editors by construction,
// so these fields never expose what the model was not allowed to see.
func targetFactsSummary(node screenNode) map[string]any {
	summary := map[string]any{}
	if node.ID != "" {
		summary["id"] = node.ID
	}
	if node.Text != "" {
		summary["text"] = node.Text
	}
	if node.Label != "" {
		summary["label"] = node.Label
	}
	return summary
}

// screenChangedMessage describes why the pending input was discarded in
// terms of its own target, so the model can tell a real navigation or state
// change from an unrelated rearrangement elsewhere on the screen.
func screenChangedMessage(change map[string]any) string {
	switch stringValue(change["reason"]) {
	case "target_absent":
		return "操作目标已不在当前页面上，已取消上一步操作并重新观察。"
	case "target_ambiguous":
		return "操作目标在当前页面不再唯一，已取消上一步操作并重新观察。"
	case "fact_changed":
		return fmt.Sprintf("操作目标的 %s 已变化，已取消上一步操作并重新观察。", stringValue(change["fact"]))
	case "overlay_cleared":
		return "操作目标上的覆盖层已消失，画面状态与决策时不同，已取消上一步操作并重新观察。"
	case "tap_feedback_changed":
		return "上次点击后页面出现了新内容，本次重复点击已取消。请先核对最新结果。"
	}
	return "页面已变化，已取消上一步操作并重新观察。"
}
