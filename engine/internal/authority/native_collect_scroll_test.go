package authority

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	uiselect "dev.vilox/engine/internal/selector"
	testdevice "dev.vilox/engine/internal/testsupport/device"
)

func nativeList(keys []string, start, end, target bool) []contracts.UINode {
	node := func(id, text string, y int64) contracts.UINode {
		return contracts.UINode{NodeID: id, ID: id, Text: text, Enabled: true, Visible: boolRef(true), Bounds: []int64{30, y, 300, y + 35}, Children: []contracts.UINode{}}
	}
	children := []contracts.UINode{}
	if start {
		children = append(children, node("start", "start", 50))
	}
	for i, key := range keys {
		row := node(fmt.Sprintf("row-%d", i), key, int64(100+i*60))
		row.ID = "row"
		children = append(children, row)
	}
	if end {
		children = append(children, node("end", "end", 500))
	}
	if target {
		children = append(children, node("target", "target", 550))
	}
	container := node("list", "", 20)
	container.Bounds = []int64{20, 20, 320, 610}
	container.Scrollable = boolRef(true)
	container.Children = children
	return []contracts.UINode{container}
}
func nativePages(t *testing.T, pages []func() []contracts.UINode) (*Authority, *compoundProvider, contracts.Hold, *atomic.Int32) {
	t.Helper()
	page := &atomic.Int32{}
	tree := func() []contracts.UINode {
		index := int(page.Load())
		if index >= len(pages) {
			index = len(pages) - 1
		}
		return pages[index]()
	}
	var p *compoundProvider
	var ledgerMu sync.Mutex
	results := map[string]contracts.NativeActResult{}
	payloads := map[string]string{}
	// Only this list fixture owns a scripted scrolling SDK endpoint. Its real
	// Registry/JSON/HTTP path never sends a swipe to the static six-node device.
	a, executor, h := rawActFixture(t, func(w http.ResponseWriter, r *http.Request, request contracts.NativeActRequest) {
		ledgerMu.Lock()
		defer ledgerMu.Unlock()
		payload, err := json.Marshal(request)
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		result, exists := results[request.ActionID]
		if exists {
			if payloads[request.ActionID] != string(payload) {
				result = rawActReply(request, "not_applied", "INVALID_REQUEST")
			}
		} else {
			result = scriptedListSwipe(request, tree())
			if result.Failure == "" {
				if p.actResponse != nil {
					result = p.actResponse(result)
				} else {
					page.Add(1)
					result.Effect = "applied"
				}
			}
			results[request.ActionID], payloads[request.ActionID] = result, string(payload)
		}
		if err := json.NewEncoder(w).Encode(result); err != nil {
			t.Error(err)
		}
	})
	p = &compoundProvider{Provider: executor.Provider.(*testdevice.Provider), actExecutor: executor}
	executor.query = func(w http.ResponseWriter, _ *http.Request, query contracts.NativeActQuery) {
		ledgerMu.Lock()
		defer ledgerMu.Unlock()
		response := contracts.NativeActQueryResult{ActionID: query.ActionID, Status: "unknown"}
		if result, ok := results[query.ActionID]; ok && result.SessionID == query.SessionID {
			response.Status, response.Result = "finished", result
		}
		if err := json.NewEncoder(w).Encode(response); err != nil {
			t.Error(err)
		}
	}
	a.providers[p.Platform()] = p
	d := capturedDevice(t, a, context.Background(), h.DeviceID)
	support := fullActSupport()
	support.Actions, support.TypeModes, support.Keys = []string{"swipe"}, []string{}, []string{}
	support.VerifyKinds, support.CaptureKinds = []string{"none"}, []string{"none"}
	d.Capabilities["act"] = contracts.Capability{Operation: "act", Status: "available", ProtocolVersion: contracts.NativeProtocolVersion, CertaintyMode: "native_rpc", Basis: "isolated scripted list SDK, not device acceptance", ActSupport: support}
	if err := a.Store.Put(context.Background(), "device", d.DeviceID, "", d); err != nil {
		t.Fatal(err)
	}
	p.candidate = func(_ context.Context, _ int, c *contracts.NativeCandidate) error { c.Tree = tree(); return nil }
	p.capture = func(_ int, c *providers.RawObservation) { c.Tree = tree() }
	return a, p, h, page
}

func scriptedListSwipe(request contracts.NativeActRequest, tree []contracts.UINode) contracts.NativeActResult {
	result := contracts.NativeActResult{ActionID: request.ActionID, SessionID: request.SessionID, Effect: "not_applied"}
	if request.App != inputScopePrimary {
		result.Failure = "APP_NOT_FOREGROUND"
		return result
	}
	if request.Action.Kind != "swipe" || request.Target.Selector == nil || len(request.Target.Point) != 0 || request.Verify.Kind != "" && request.Verify.Kind != "none" || request.Capture != "" && request.Capture != "none" {
		result.Failure = "INVALID_REQUEST"
		return result
	}
	complete := true
	resolved, err := uiselect.Resolve(contracts.Observation{Tree: tree, TreeStructure: "hierarchical", TreeComplete: &complete}, request.Target.Selector)
	if err != nil || !resolved.Complete {
		result.Failure = "TARGET_FACT_UNAVAILABLE"
		return result
	}
	if len(resolved.Nodes) != 1 {
		result.Failure = "TARGET_NOT_FOUND"
		if len(resolved.Nodes) > 1 {
			result.Failure = "AMBIGUOUS"
		}
		return result
	}
	node := resolved.Nodes[0]
	for _, field := range []string{"scrollable", "visible", "enabled"} {
		value, known := uiselect.Attribute(node, field)
		if !known {
			result.Failure = "TARGET_FACT_UNAVAILABLE"
			return result
		}
		if !value.(bool) {
			result.Failure = map[string]string{"scrollable": "TARGET_NOT_FOUND", "visible": "TARGET_NOT_VISIBLE", "enabled": "TARGET_NOT_ENABLED"}[field]
			return result
		}
	}
	if _, known := uiselect.Attribute(node, "bounds"); !known || !uiselect.ValidBounds(node.Bounds) {
		result.Failure = "TARGET_FACT_UNAVAILABLE"
		return result
	}
	result.Target = contracts.NativeActTargetInfo{NodeRef: node.NodeID, MatchCount: 1, Bounds: node.Bounds, Point: []float64{float64(node.Bounds[0]+node.Bounds[2]) / 2, float64(node.Bounds[1]+node.Bounds[3]) / 2}}
	return result
}
func collectRequest(id string) contracts.NativeCollectRequest {
	return contracts.NativeCollectRequest{OperationID: id, RowSelector: map[string]any{"id": "row"}, Container: map[string]any{"id": "list"}, Start: map[string]any{"id": "start"}, End: map[string]any{"id": "end"}, Fields: map[string]contracts.NativeCollectField{"key": {Attribute: "text"}}, StableKey: "key", TimeoutMs: 2500}
}
func TestNativeCollectPreservesBoundariesOverlapAndOriginalRows(t *testing.T) {
	for _, backward := range []bool{false, true} {
		t.Run(fmt.Sprint(backward), func(t *testing.T) {
			first, last := []string{"a", "b"}, []string{"b", "c"}
			if backward {
				first, last = []string{"b", "c"}, []string{"a", "b"}
			}
			a, p, h, page := nativePages(t, []func() []contracts.UINode{func() []contracts.UINode { return nativeList(first, true, false, false) }, func() []contracts.UINode { return nativeList(last, false, true, false) }})
			request := collectRequest("collect")
			if backward {
				request.Direction = "down"
			}
			result, err := a.CollectNative(context.Background(), "w", h.HoldID, "", request)
			requireNativeOutcome(t, result, err, "succeeded")
			data := result.Collect
			if data.Coverage != "complete" || !data.Range.StartObserved || !data.Range.EndObserved || data.Pages != 2 || len(data.ObservationIDs) != 2 || len(data.Rows) != 3 {
				t.Fatal(result)
			}
			if !reflect.DeepEqual(rowKeys(data.Rows), []string{"a", "b", "c"}) {
				t.Fatal(data.Rows)
			}
			if len(data.Rows[1].ObservationIDs) != 2 || len(result.InputRefs) != 1 || p.candidates.Load() != 2 || p.full.Load() != 2 {
				t.Fatal(result, p.candidates.Load(), p.full.Load())
			}
			command := p.inputs()[0]
			wire := *p.actExecutor.wire.Load()
			if command.Operation != "act" || command.Params["app"] != inputScopePrimary || command.Params["action"].(map[string]any)["kind"] != "swipe" || wire["actionId"] != result.InputRefs[0] || wire["sequence"] != command.Sequence || wire["sessionId"] != command.SessionID || page.Load() != 1 || p.actExecutor.requests.Load() != 1 {
				t.Fatal("list did not advance through one admitted Act", command, wire, page.Load())
			}
			device := capturedDevice(t, a, context.Background(), h.DeviceID)
			proof, err := p.QueryAct(context.Background(), device, contracts.NativeActQuery{SessionID: command.SessionID, ActionID: command.RequestID})
			if err != nil || proof.Status != "finished" || proof.Result.Effect != "applied" || proof.Result.Target.NodeRef != "list" || !reflect.DeepEqual(proof.Result.Target.Bounds, []int64{20, 20, 320, 610}) {
				t.Fatal("list action ledger lost the actual container", proof, err)
			}
			for _, row := range data.Rows {
				if row.Values["key"] != row.Key {
					t.Fatal("original value changed", row)
				}
			}
			before := p.full.Load()
			again, err := a.CollectNative(context.Background(), "w", h.HoldID, "", request)
			requireNativeOutcome(t, again, err, "succeeded")
			if p.full.Load() != before || !reflect.DeepEqual(again, result) || page.Load() != 1 || p.actExecutor.requests.Load() != 1 {
				t.Fatal("collect resumed", again)
			}
		})
	}
}
func TestNativeCollectPartialCannotClaimComplete(t *testing.T) {
	for _, mode := range []string{"start", "overlap", "no-progress", "conflict", "duplicate", "items", "pages", "unknown", "field", "incomplete"} {
		t.Run(mode, func(t *testing.T) {
			firstKeys, secondKeys := []string{"a", "b"}, []string{"b", "c"}
			firstStart := mode != "start"
			switch mode {
			case "overlap":
				secondKeys = []string{"x", "y"}
			case "no-progress":
				secondKeys = []string{"a", "b"}
			case "duplicate":
				firstKeys = []string{"a", "a"}
			}
			a, p, h, page := nativePages(t, []func() []contracts.UINode{func() []contracts.UINode { return nativeList(firstKeys, firstStart, false, false) }, func() []contracts.UINode { return nativeList(secondKeys, false, mode != "no-progress", false) }})
			request := collectRequest("partial")
			expected := "partial"
			reason := map[string]string{"start": "start_unconfirmed", "overlap": "ordered_overlap_unconfirmed", "no-progress": "no_progress", "conflict": "stable_key_conflict", "duplicate": "stable_key_not_unique", "items": "max_items", "pages": "max_pages", "unknown": "interrupted", "field": "interrupted", "incomplete": "interrupted"}[mode]
			switch mode {
			case "items":
				request.MaxItems = 1
			case "pages":
				request.MaxPages = 1
			case "unknown":
				expected = "interrupted"
				p.actResponse = func(result contracts.NativeActResult) contracts.NativeActResult {
					result.Effect, result.Failure = "unknown", "INJECTION_UNCONFIRMED"
					return result
				}
			case "field":
				request.Fields["key"] = contracts.NativeCollectField{Attribute: "role"}
			case "incomplete":
				p.fullRead = func(_ context.Context, _ int, c *providers.RawObservation) error {
					c.Tree = nativeList(firstKeys, true, false, false)
					c.TreeComplete = boolRef(false)
					return nil
				}
			}
			if mode == "conflict" {
				request.Fields["key"] = contracts.NativeCollectField{Attribute: "text"}
				request.Fields["label"] = contracts.NativeCollectField{Attribute: "label"}
				decorate := func(tree []contracts.UINode, page int) {
					for i := range tree[0].Children {
						v := "original"
						if tree[0].Children[i].Text == "b" && page > 0 {
							v = "changed"
						}
						tree[0].Children[i].Label = &v
					}
				}
				p.candidate = func(_ context.Context, _ int, c *contracts.NativeCandidate) error {
					page := len(p.inputs())
					c.Tree = nativeList(firstKeys, true, false, false)
					if page > 0 {
						c.Tree = nativeList(secondKeys, false, true, false)
					}
					decorate(c.Tree, page)
					return nil
				}
				p.capture = func(_ int, c *providers.RawObservation) {
					page := len(p.inputs())
					c.Tree = nativeList(firstKeys, true, false, false)
					if page > 0 {
						c.Tree = nativeList(secondKeys, false, true, false)
					}
					decorate(c.Tree, page)
				}
			}
			result, err := a.CollectNative(context.Background(), "w", h.HoldID, "", request)
			requireNativeOutcome(t, result, err, expected)
			if result.Collect.Coverage != "partial" || result.Collect.Reason != reason {
				t.Fatal(result)
			}
			if mode == "unknown" {
				if len(p.inputs()) != 1 || len(result.InputRefs) != 1 || p.candidates.Load() != 1 || p.full.Load() != 1 || len(result.Collect.Rows) != 2 || page.Load() != 0 || p.actExecutor.requests.Load() != 1 {
					t.Fatal("UNKNOWN continued or lost partial", result)
				}
				device := capturedDevice(t, a, context.Background(), h.DeviceID)
				proof, err := p.QueryAct(context.Background(), device, contracts.NativeActQuery{SessionID: device.SessionID, ActionID: result.InputRefs[0]})
				if err != nil || proof.Status != "finished" || proof.Result.Effect != "unknown" || proof.Result.Failure != "INJECTION_UNCONFIRMED" {
					t.Fatal("unknown became a fabricated no-op", proof, err)
				}
				again, err := a.CollectNative(context.Background(), "w", h.HoldID, "", request)
				if err != nil || !reflect.DeepEqual(again, result) || page.Load() != 0 || len(p.inputs()) != 1 || p.actExecutor.requests.Load() != 1 || p.candidates.Load() != 1 || p.full.Load() != 1 {
					t.Fatal("unknown query replayed or resumed collection", again, err)
				}
			}
			if mode == "field" || mode == "incomplete" {
				if len(p.inputs()) != 0 || (mode == "field" && p.full.Load() != 0) || (mode == "incomplete" && p.full.Load() != 1) {
					t.Fatal("unavailable candidate dispatched", result)
				}
			}
		})
	}
}
func TestNativeCollectStabilityIncludesValuesNotCaptureLocalIDs(t *testing.T) {
	a, p, h, _ := nativePages(t, []func() []contracts.UINode{func() []contracts.UINode { return nativeList([]string{"final"}, true, true, false) }})
	original := p.capture
	p.fullRead = func(ctx context.Context, call int, c *providers.RawObservation) error {
		original(call, c)
		c.Tree[0].NodeID = fmt.Sprintf("capture-local-%d", call)
		if call == 1 {
			c.Tree[0].Children[1].Text = "moving"
		}
		return nil
	}
	result, err := a.CollectNative(context.Background(), "w", h.HoldID, "", collectRequest("stable-values"))
	requireNativeOutcome(t, result, err, "succeeded")
	if p.candidates.Load() != 1 || p.full.Load() != 3 || result.Collect.Rows[0].Key != "final" {
		t.Fatal(result, p.candidates.Load(), p.full.Load())
	}
}

func TestNativeCollectFieldProjectionPreservesDescendantAndCompleteness(t *testing.T) {
	for _, mode := range []string{"siblings", "nested", "root", "missing", "ambiguous", "incomplete", "flat"} {
		t.Run(mode, func(t *testing.T) {
			tree := nativeList([]string{"first", "second"}, true, true, false)
			for i := range tree[0].Children {
				row := &tree[0].Children[i]
				if row.ID != "row" {
					continue
				}
				child := contracts.UINode{NodeID: row.NodeID + "-field", ID: "field", Text: row.Text + "-value", Enabled: true, Visible: boolRef(true), Bounds: row.Bounds, Children: []contracts.UINode{}}
				row.Children = []contracts.UINode{child}
				if mode == "nested" {
					wrapper := child
					wrapper.NodeID += "-wrapper"
					wrapper.ID = "wrapper"
					wrapper.Children = []contracts.UINode{child}
					row.Children = []contracts.UINode{wrapper}
				}
				if mode == "ambiguous" {
					second := child
					second.NodeID += "-duplicate"
					row.Children = append(row.Children, second)
				}
			}
			complete := true
			obs := contracts.Observation{Tree: tree, TreeStructure: "hierarchical", TreeComplete: &complete, KeyboardVisible: boolRef(false), Viewport: map[string]any{"physicalSize": []int64{360, 640}}, Projection: "combined"}
			request := collectRequest("fields")
			request.Fields["value"] = contracts.NativeCollectField{Selector: map[string]any{"id": "field"}, Attribute: "text"}
			if mode == "root" {
				request.Fields["value"] = contracts.NativeCollectField{Selector: map[string]any{"id": "row"}, Attribute: "text"}
			}
			if mode == "missing" {
				request.Fields["value"] = contracts.NativeCollectField{Selector: map[string]any{"id": "absent"}, Attribute: "text"}
			}
			if mode == "incomplete" {
				complete = false
			}
			if mode == "flat" {
				obs.TreeStructure = "flat"
			}
			page, err := collectPage(obs, request)
			if mode == "siblings" || mode == "nested" {
				if err != nil || len(page.rows) != 2 || page.rows[0].Values["value"] != "first-value" || page.rows[1].Values["value"] != "second-value" {
					t.Fatal(page, err)
				}
			} else if err == nil {
				t.Fatal("projection invented a complete unique descendant", mode, page)
			}
		})
	}
}
func TestNativeCollectByteBudgetPreservesWholeOriginalRows(t *testing.T) {
	for _, single := range []bool{false, true} {
		t.Run(fmt.Sprint(single), func(t *testing.T) {
			values := make([]string, 4)
			for i := range values {
				values[i] = fmt.Sprint(i) + strings.Repeat("字", 200000)
			}
			if single {
				values = []string{strings.Repeat("x", 2500000)}
			}
			tree := func() []contracts.UINode {
				nodes := nativeList(values, true, true, false)
				index := 0
				for i := range nodes[0].Children {
					row := &nodes[0].Children[i]
					if row.ID == "row" {
						key := fmt.Sprint("key-", index)
						row.Label = &key
						index++
					}
				}
				return nodes
			}
			a, p, h, _ := nativePages(t, []func() []contracts.UINode{tree})
			request := collectRequest("byte-bound")
			request.TimeoutMs = 15000
			request.Fields["key"] = contracts.NativeCollectField{Attribute: "label"}
			names := []string{"first", "second", "third", "fourth"}
			if single {
				names = []string{}
				for i := 0; i < 31; i++ {
					names = append(names, fmt.Sprint("alias-", i))
				}
			}
			for _, name := range names {
				request.Fields[name] = contracts.NativeCollectField{Attribute: "text"}
			}
			result, err := a.CollectNative(context.Background(), "w", h.HoldID, "", request)
			if err != nil || result.Status != "partial" {
				t.Fatal(result.Status, err)
			}
			if err = contracts.Validate("NativeOperationOutcome", result); err != nil {
				t.Fatal(err)
			}
			if result.Collect.Reason != "max_bytes" || result.Collect.Coverage != "partial" || len(p.inputs()) != 0 {
				t.Fatal(result.Collect.Reason, result.Status)
			}
			raw, err := json.Marshal(result)
			if err != nil || len(raw) > nativeCollectMaxBytes {
				t.Fatal("result exceeds protocol budget", len(raw), err)
			}
			if single {
				if len(result.Collect.Rows) != 0 {
					t.Fatal("oversized row was truncated")
				}
			} else {
				if len(result.Collect.Rows) == 0 || len(result.Collect.Rows) >= len(values) {
					t.Fatal("budget did not retain bounded partial rows", len(result.Collect.Rows))
				}
				for i, row := range result.Collect.Rows {
					for _, field := range []string{"first", "second", "third", "fourth"} {
						if row.Key != fmt.Sprint("key-", i) || row.Values[field] != values[i] {
							t.Fatal("row original changed", i)
						}
					}
				}
			}
		})
	}
}
func TestNativeCollectStableKeyContractRejectsOversizedValue(t *testing.T) {
	a, p, h, _ := nativePages(t, []func() []contracts.UINode{func() []contracts.UINode { return nativeList([]string{strings.Repeat("字", 201)}, true, true, false) }})
	outcome, err := a.CollectNative(context.Background(), "w", h.HoldID, "", collectRequest("oversized-key"))
	requireNativeOutcome(t, outcome, err, "partial")
	if outcome.Code != "COLLECT_STABLE_KEY_INVALID" || p.full.Load() != 0 || len(p.inputs()) != 0 {
		t.Fatal(outcome.Code, p.full.Load())
	}
}

func TestNativeCollectRowByteCountMatchesStandardJSONEscaping(t *testing.T) {
	tree := nativeList([]string{"original \"value\"\n<>&\u2028\u2029"}, true, true, false)
	row := &tree[0].Children[1]
	key := "stable"
	row.Label = &key
	request := collectRequest("escaped-row")
	request.Fields = map[string]contracts.NativeCollectField{"key": {Attribute: "label"}, "text-one": {Attribute: "text"}, "text-two": {Attribute: "text"}, "enabled": {Attribute: "enabled"}}
	complete := true
	page, err := collectPage(contracts.Observation{ObsID: "obs-original", Tree: tree, TreeStructure: "hierarchical", TreeComplete: &complete, KeyboardVisible: boolRef(false), Viewport: map[string]any{"physicalSize": []int64{360, 640}}, Projection: "combined"}, request)
	if err != nil || len(page.rows) != 1 {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(page.rows[0])
	if err != nil || len(encoded) != page.rowSizes[0] {
		t.Fatal("incremental budget differs from canonical JSON", len(encoded), page.rowSizes, err)
	}
	if page.rows[0].Values["text-one"] != row.Text || page.rows[0].Values["text-two"] != row.Text {
		t.Fatal("byte counting transformed original")
	}
}
