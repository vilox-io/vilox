package testdevice

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	uiselect "dev.vilox/engine/internal/selector"
)

// Results belong to this fixture execution session. Session replacement drops
// its ledger; neither an absent entry nor an idle session proves an effect.
type actEntry struct {
	payload string
	done    chan struct{}
	result  *contracts.NativeActResult
}

func isolatedActSupport() *contracts.NativeActSupport {
	return &contracts.NativeActSupport{
		Actions:           []string{"tap", "longPress", "doubleTap", "type", "key", "scrollUntil"},
		SelectorFields:    []string{"id", "class", "package", "role", "text", "label", "placeholder", "hint", "enabled", "visible", "clickable", "checked", "focused", "scrollable", "selected", "editable"},
		SelectorOperators: []string{"identity", "and", "or", "nth", "descendant", "filter"},
		TextMatches:       []string{"exact", "contains", "regex"}, RegexDialect: "re2-linear", RegexFlags: []string{"i", "m", "s"},
		TypeModes: []string{"replace", "append"}, Keys: []string{"Enter", "Backspace", "Escape", "Back", "Home", "Tab"},
		VerifyKinds: []string{"none", "valueEquals", "gone", "appears"}, CaptureKinds: []string{"none", "afterScreenshot", "afterTreeDiff"},
	}
}

// Callers hold p.mu. Observe and Act materialize the same isolated UI state.
func (p *Provider) nodes() []contracts.UINode {
	texts := map[string]string{"login": "登录", "username": p.state.Values["username"], "password": "", "greeting": "你好，林同学", "badge": "普通会员", "save": "保存"}
	nodes := []contracts.UINode{}
	for i, id := range []string{"login", "username", "password", "greeting", "badge", "save"} {
		editable, visible, focused, scrollable := id == "username" || id == "password", true, p.state.Focused == id, false
		node := contracts.UINode{Editable: &editable, Visible: &visible, Focused: &focused, Scrollable: &scrollable, NodeID: id, ID: id, Text: texts[id], Package: "dev.vilox.fixture", Bounds: []int64{20, int64(40 + i*60), 300, int64(90 + i*60)}, Enabled: true, Clickable: true, Children: []contracts.UINode{}}
		node.InputProtection = "public"
		if id == "password" {
			node.InputProtection, node.UnavailableFields = "protected", []string{"text"}
		}
		nodes = append(nodes, node)
	}
	return nodes
}

func fixtureResolve(nodes []contracts.UINode, selector any) (uiselect.Resolution, string) {
	complete := true
	r, err := uiselect.Resolve(contracts.Observation{Tree: nodes, TreeStructure: "hierarchical", TreeComplete: &complete}, selector)
	if err != nil || !r.Complete {
		return r, "TARGET_FACT_UNAVAILABLE"
	}
	return r, ""
}

func fixtureTarget(nodes []contracts.UINode, target contracts.NativeActTarget) (contracts.UINode, contracts.NativeActTargetInfo, string) {
	if target.Selector == nil {
		return contracts.UINode{}, contracts.NativeActTargetInfo{}, "TARGET_REQUIRED"
	}
	r, failure := fixtureResolve(nodes, target.Selector)
	if failure != "" {
		return contracts.UINode{}, contracts.NativeActTargetInfo{}, failure
	}
	info := contracts.NativeActTargetInfo{Bounds: []int64{0, 0, 0, 0}, MatchCount: int64(len(r.Nodes))}
	if len(r.Nodes) == 0 {
		return contracts.UINode{}, info, "TARGET_NOT_FOUND"
	}
	if len(r.Nodes) != 1 {
		return contracts.UINode{}, info, "AMBIGUOUS"
	}
	node := r.Nodes[0]
	info.NodeRef, info.Bounds = node.NodeID, node.Bounds
	return node, info, ""
}

func fixtureActionable(node contracts.UINode) string {
	for _, field := range []string{"enabled", "visible", "bounds"} {
		value, known := uiselect.Attribute(node, field)
		if !known {
			return "TARGET_FACT_UNAVAILABLE"
		}
		if field == "enabled" && !value.(bool) {
			return "TARGET_NOT_ENABLED"
		}
		if field == "visible" && !value.(bool) {
			return "TARGET_NOT_VISIBLE"
		}
	}
	if node.Bounds[0] < 0 || node.Bounds[1] < 0 || node.Bounds[2] > 360 || node.Bounds[3] > 640 || node.Bounds[0] >= node.Bounds[2] || node.Bounds[1] >= node.Bounds[3] {
		return "TARGET_NOT_VISIBLE"
	}
	return ""
}

func fixtureReply(result contracts.NativeActResult) contracts.NativeExecutionReply {
	reply := contracts.NativeExecutionReply{RequestID: result.ActionID, SessionID: result.SessionID, Status: "completed", Act: &result, Code: result.Failure}
	if result.Effect == "unknown" {
		reply.Status, reply.Partial = "interrupted", true
	} else if result.Failure != "" {
		reply.Status = "rejected"
		if result.Effect == "applied" {
			reply.Status, reply.Partial = "failed", true
		}
	}
	return reply
}

func cloneAct(result contracts.NativeActResult) contracts.NativeActResult {
	// A caller must not be able to mutate the retained result through its slices.
	result.Target.Bounds = slices.Clone(result.Target.Bounds)
	result.Target.Point = slices.Clone(result.Target.Point)
	result.Candidates = slices.Clone(result.Candidates)
	for i := range result.Candidates {
		result.Candidates[i].Bounds = slices.Clone(result.Candidates[i].Bounds)
	}
	result.After.TreeDiff = slices.Clone(result.After.TreeDiff)
	for i := range result.After.TreeDiff {
		result.After.TreeDiff[i].Bounds = slices.Clone(result.After.TreeDiff[i].Bounds)
	}
	return result
}

func (p *Provider) executeAct(ctx context.Context, device contracts.Device, command contracts.NativeCommand) (contracts.NativeExecutionReply, error) {
	start := time.Now()
	params := map[string]any{}
	for key, value := range command.Params {
		params[key] = value
	}
	params["protocolVersion"], params["actionId"] = command.ProtocolVersion, command.RequestID
	params["sessionId"], params["sequence"] = command.SessionID, command.Sequence
	raw, err := json.Marshal(params)
	var request contracts.NativeActRequest
	if err != nil || contracts.Validate("NativeActRequest", params) != nil || contracts.DecodeJSON(raw, &request) != nil {
		return contracts.NativeExecutionReply{}, &providers.TransportError{Cause: errors.New("NATIVE_ACT_REQUEST_INVALID")}
	}
	support := isolatedActSupport()
	if !slices.Contains(support.Actions, request.Action.Kind) || request.Action.Kind == "type" && !slices.Contains(support.TypeModes, request.Action.Mode) {
		return contracts.NativeExecutionReply{}, &providers.TransportError{Cause: errors.New("ISOLATED_ACT_UNSUPPORTED")}
	}
	if err := ctx.Err(); err != nil {
		return contracts.NativeExecutionReply{}, &providers.TransportError{Cause: err}
	}
	p.mu.Lock()
	result := contracts.NativeActResult{ActionID: request.ActionID, SessionID: request.SessionID, Effect: "not_applied"}
	reject := func(code string) (contracts.NativeExecutionReply, error) {
		p.mu.Unlock()
		result.Failure = code
		return fixtureReply(result), nil
	}
	if request.SessionID != p.session || device.SessionID != p.session {
		return reject("SESSION_CHANGED")
	}
	if entry := p.acts[request.ActionID]; entry != nil {
		if entry.payload != string(raw) {
			p.mu.Unlock()
			return contracts.NativeExecutionReply{}, &providers.TransportError{Cause: errors.New("NATIVE_ACT_ACTION_ID_CONFLICT")}
		}
		p.mu.Unlock()
		return p.awaitAct(ctx, entry)
	}
	seq, _ := strconv.ParseUint(request.Sequence, 10, 64)
	if seq <= p.sequence {
		return reject("SEQUENCE_CONSUMED")
	}
	if p.status != "idle" {
		if p.status == "stopped" || p.status == "stopping" || p.status == "restart_required" {
			return reject("SESSION_STOPPING")
		}
		return reject("SESSION_BUSY")
	}
	entry := &actEntry{payload: string(raw), done: make(chan struct{})}
	p.acts[request.ActionID] = entry
	p.active, p.status, p.sequence = request.ActionID, "running", seq
	p.commands = append(p.commands, command)
	p.taskDone = entry.done
	if p.inputFaults[request.ActionID] == "disconnect" {
		// Deliberate ambiguous injection fault, not a fabricated completed input.
		result.Effect, result.Failure = "unknown", "INJECTION_UNCONFIRMED"
		entry.result, p.status = &result, "restart_required"
		close(entry.done)
		p.mu.Unlock()
		return contracts.NativeExecutionReply{}, &providers.TransportError{Written: true, Cause: errors.New("isolated response lost")}
	}
	delay := p.defaultDelay
	if value, ok := p.inputDelays[request.ActionID]; ok {
		delay = value
	}
	p.mu.Unlock()
	go p.runAct(ctx, request, entry, delay, start)
	return p.awaitAct(ctx, entry)
}

func (p *Provider) awaitAct(ctx context.Context, entry *actEntry) (contracts.NativeExecutionReply, error) {
	select {
	case <-entry.done:
		p.mu.Lock()
		result := cloneAct(*entry.result)
		p.mu.Unlock()
		return fixtureReply(result), nil
	case <-ctx.Done():
		return contracts.NativeExecutionReply{}, &providers.TransportError{Written: true, Cause: ctx.Err()}
	}
}

func (p *Provider) runAct(ctx context.Context, request contracts.NativeActRequest, entry *actEntry, delay time.Duration, start time.Time) {
	waitStart := time.Now()
	// The fixture delay represents pre-effect waiting. Cancellation there is a
	// known non-effect; a caller that lost its response can read that ledger.
	budget := delay
	remainingMs := request.TimeoutMs - time.Since(start).Milliseconds()
	timedOut := remainingMs <= delay.Milliseconds()
	if timedOut {
		budget = time.Duration(max(int64(0), remainingMs)) * time.Millisecond
	}
	timer := time.NewTimer(budget)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	result := contracts.NativeActResult{ActionID: request.ActionID, SessionID: request.SessionID, Effect: "not_applied", Timing: contracts.NativeActTiming{Wait: time.Since(waitStart).Milliseconds()}}
	switch {
	case ctx.Err() != nil:
		result.Failure = "CANCELLED"
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			result.Failure = "TIMEOUT"
		}
	case timedOut || time.Since(start).Milliseconds() >= request.TimeoutMs:
		result.Failure = "TIMEOUT"
	case p.session != request.SessionID:
		result.Failure = "SESSION_CHANGED"
	case p.status != "running":
		result.Failure = "CANCELLED"
	case request.App != "dev.vilox.fixture":
		result.Failure = "APP_NOT_FOREGROUND"
	default:
		p.applyAct(request, &result)
		if result.Failure == "" {
			if ctx.Err() != nil {
				result.Failure = "CANCELLED"
				if errors.Is(ctx.Err(), context.DeadlineExceeded) {
					result.Failure = "TIMEOUT"
				}
			} else if time.Since(start).Milliseconds() >= request.TimeoutMs {
				result.Failure = "TIMEOUT"
			}
		}
	}
	entry.result = &result
	// A replacement session owns its own slot and ledger.
	if p.session == request.SessionID && p.active == request.ActionID {
		p.active = ""
		if p.status == "stopping" {
			p.status = "stopped"
		} else if p.status == "running" {
			p.status = "idle"
		}
	}
	close(entry.done)
}

// This fixture has six static nodes and no scrolling surface. scrollUntil can
// prove an already-visible target; it cannot invent a swipe or list progress.
func (p *Provider) applyAct(request contracts.NativeActRequest, result *contracts.NativeActResult) {
	if (request.Verify.Kind == "gone" || request.Verify.Kind == "valueEquals") && request.Target.Selector == nil {
		result.Failure = "INVALID_REQUEST"
		return
	}
	before := p.nodes()
	resolveStart := time.Now()
	var node contracts.UINode
	if request.Action.Kind == "scrollUntil" {
		until := request.Action.Until
		if request.Target.Selector != nil {
			until = map[string]any{"kind": "descendant", "ancestor": request.Target.Selector, "locator": until}
		}
		node, result.Target, result.Failure = fixtureTarget(before, contracts.NativeActTarget{Selector: until})
	} else if request.Action.Kind != "key" {
		node, result.Target, result.Failure = fixtureTarget(before, request.Target)
	}
	if result.Failure == "" && node.NodeID != "" {
		result.Failure = fixtureActionable(node)
	}
	if result.Failure == "" && request.Action.Kind == "type" {
		editable, known := uiselect.Attribute(node, "editable")
		if !known {
			result.Failure = "TARGET_FACT_UNAVAILABLE"
		} else if !editable.(bool) {
			result.Failure = "TARGET_NOT_EDITABLE"
		}
	}
	result.Timing.Resolve = time.Since(resolveStart).Milliseconds()
	if result.Failure != "" {
		return
	}
	actStart := time.Now()
	if request.Action.Kind != "scrollUntil" {
		result.Effect = "applied"
		if node.NodeID != "" {
			result.Target.Point = []float64{float64(node.Bounds[0]+node.Bounds[2]) / 2, float64(node.Bounds[1]+node.Bounds[3]) / 2}
		}
		switch request.Action.Kind {
		case "type":
			p.state.Focused = node.NodeID
			if request.Action.Mode == "replace" {
				p.state.Values[node.NodeID] = request.Action.Text
			} else {
				p.state.Values[node.NodeID] += request.Action.Text
			}
		case "tap", "longPress", "doubleTap":
			if node.Editable != nil && *node.Editable {
				p.state.Focused = node.NodeID
			}
		case "key":
			switch request.Action.Key {
			case "Backspace":
				value := []rune(p.state.Values[p.state.Focused])
				if len(value) > 0 {
					p.state.Values[p.state.Focused] = string(value[:len(value)-1])
				}
			case "Tab":
				p.state.Focused = "username"
			case "Back", "Home", "Escape":
				p.state.Focused = ""
			}
		}
	}
	result.Timing.Act = time.Since(actStart).Milliseconds()
	verifyStart := time.Now()
	after := p.nodes()
	result.Failure = fixtureVerify(request, node.NodeID, after)
	result.Timing.Verify = time.Since(verifyStart).Milliseconds()
	if request.Capture == "" || request.Capture == "none" {
		return
	}
	p.state.Seq++
	result.After = contracts.NativeActAfter{CaptureSeq: strconv.FormatUint(p.state.Seq, 10), AppContext: "dev.vilox.fixture"}
	if request.Capture == "afterScreenshot" {
		result.After.Screenshot = base64.StdEncoding.EncodeToString(fixtureScreenshot())
	} else {
		result.After.TreeDiff = []contracts.NativeActDiffEntry{}
		for i, node := range after {
			if node.Text != before[i].Text || *node.Focused != *before[i].Focused {
				result.After.TreeDiff = append(result.After.TreeDiff, contracts.NativeActDiffEntry{Change: "changed", NodeRef: node.NodeID, ID: node.ID, Text: node.Text, Bounds: node.Bounds})
			}
		}
	}
}

func fixtureVerify(request contracts.NativeActRequest, nodeID string, nodes []contracts.UINode) string {
	switch request.Verify.Kind {
	case "", "none":
		return ""
	case "valueEquals":
		for _, node := range nodes {
			if node.NodeID != nodeID {
				continue
			}
			text, known := uiselect.Attribute(node, "text")
			if !known || node.InputProtection == "protected" {
				return "TARGET_FACT_UNAVAILABLE"
			}
			if text == request.Verify.Value {
				return ""
			}
			return "VERIFY_FAILED"
		}
		return "TARGET_FACT_UNAVAILABLE"
	default:
		locator := request.Verify.Selector
		if request.Verify.Kind == "gone" {
			locator = request.Target.Selector
		}
		r, failure := fixtureResolve(nodes, locator)
		if failure != "" {
			return failure
		}
		if request.Verify.Kind == "appears" && len(r.Nodes) > 1 {
			return "AMBIGUOUS"
		}
		visible := false
		for _, node := range r.Nodes {
			value, known := uiselect.Attribute(node, "visible")
			if !known {
				return "TARGET_FACT_UNAVAILABLE"
			}
			visible = visible || value.(bool)
		}
		if request.Verify.Kind == "gone" && !visible || request.Verify.Kind == "appears" && visible {
			return ""
		}
		return "VERIFY_FAILED"
	}
}

func (p *Provider) QueryAct(ctx context.Context, device contracts.Device, query contracts.NativeActQuery) (contracts.NativeActQueryResult, error) {
	result := contracts.NativeActQueryResult{ActionID: query.ActionID, Status: "unknown"}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if query.SessionID != device.SessionID || contracts.Validate("NativeActQuery", query) != nil {
		return result, errors.New("NATIVE_ACT_QUERY_INVALID")
	}
	p.mu.Lock()
	if device.SessionID != p.session {
		p.mu.Unlock()
		return result, providers.ErrNativeControlIdentityChanged
	}
	entry := p.acts[query.ActionID]
	p.mu.Unlock()
	if entry == nil {
		return result, nil
	}
	if query.WaitMs > 0 {
		timer := time.NewTimer(time.Duration(query.WaitMs) * time.Millisecond)
		defer timer.Stop()
		select {
		case <-entry.done:
		case <-timer.C:
		case <-ctx.Done():
			return result, ctx.Err()
		}
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if device.SessionID != p.session {
		return result, providers.ErrNativeControlIdentityChanged
	}
	if entry.result == nil {
		result.Status = "running"
	} else {
		result.Status, result.Result = "finished", cloneAct(*entry.result)
	}
	return result, nil
}
