package authority

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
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
	a, p, h := compoundFixture(t)
	page := &atomic.Int32{}
	tree := func() []contracts.UINode {
		index := int(page.Load())
		if index >= len(pages) {
			index = len(pages) - 1
		}
		return pages[index]()
	}
	p.candidate = func(_ context.Context, _ int, c *contracts.NativeCandidate) error { c.Tree = tree(); return nil }
	p.capture = func(_ int, c *providers.RawObservation) { c.Tree = tree() }
	p.input = func(c contracts.NativeCommand) error {
		if c.Operation == "swipe" {
			page.Add(1)
		}
		return nil
	}
	return a, p, h, page
}
func collectRequest(id string) contracts.NativeCollectRequest {
	return contracts.NativeCollectRequest{OperationID: id, RowSelector: map[string]any{"id": "row"}, Container: map[string]any{"id": "list"}, Start: map[string]any{"id": "start"}, End: map[string]any{"id": "end"}, Fields: map[string]contracts.NativeCollectField{"key": {Attribute: "text"}}, StableKey: "key", TimeoutMs: 2500}
}
func TestNativeScrollUsesSettledChildrenAndNoopIsAQuery(t *testing.T) {
	for _, mode := range []string{"visible", "revealed", "zero", "unknown"} {
		t.Run(mode, func(t *testing.T) {
			a, p, h, _ := nativePages(t, []func() []contracts.UINode{func() []contracts.UINode { return nativeList(nil, false, false, mode == "visible") }, func() []contracts.UINode { return nativeList(nil, false, false, true) }})
			request := contracts.NativeScrollRequest{OperationID: "scroll", Selector: map[string]any{"id": "target"}, Container: map[string]any{"id": "list"}, TimeoutMs: 2000}
			expected := "succeeded"
			if mode == "visible" {
				expected = "noop"
			}
			if mode == "zero" {
				zero := int64(0)
				request.MaxSwipes = &zero
				expected = "partial"
			}
			if mode == "unknown" {
				expected = "interrupted"
				p.input = func(c contracts.NativeCommand) error { return p.SetInputFault(c.RequestID, "disconnect") }
			}
			result, err := a.ScrollNative(context.Background(), "w", h.HoldID, "", request)
			requireNativeOutcome(t, result, err, expected)
			inputs := p.inputs()
			if mode == "revealed" || mode == "unknown" {
				if len(inputs) != 1 || len(result.InputRefs) != 1 {
					t.Fatal(inputs, result)
				}
				if inputs[0].Operation != "swipe" {
					t.Fatal(inputs)
				}
				from := inputs[0].Params["from"].([]int64)
				if from[0] != 170 {
					t.Fatal("swipe left explicit pane", inputs[0])
				}
			} else if len(inputs) != 0 {
				t.Fatal(inputs)
			}
			if mode == "zero" && result.Code != "LOCATOR_SCROLL_LIMIT" {
				t.Fatal(result)
			}
			before := p.candidates.Load()
			again, err := a.ScrollNative(context.Background(), "w", h.HoldID, "", request)
			requireNativeOutcome(t, again, err, expected)
			if !reflect.DeepEqual(result, again) || p.candidates.Load() != before {
				t.Fatal("scroll query resumed", again)
			}
		})
	}
}
func TestNativeCollectPreservesBoundariesOverlapAndOriginalRows(t *testing.T) {
	for _, backward := range []bool{false, true} {
		t.Run(fmt.Sprint(backward), func(t *testing.T) {
			first, last := []string{"a", "b"}, []string{"b", "c"}
			if backward {
				first, last = []string{"b", "c"}, []string{"a", "b"}
			}
			a, p, h, _ := nativePages(t, []func() []contracts.UINode{func() []contracts.UINode { return nativeList(first, true, false, false) }, func() []contracts.UINode { return nativeList(last, false, true, false) }})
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
			if len(data.Rows[1].ObservationIDs) != 2 || len(result.InputRefs) != 1 || p.candidates.Load() != 4 || p.full.Load() != 2 {
				t.Fatal(result, p.candidates.Load(), p.full.Load())
			}
			for _, row := range data.Rows {
				if row.Values["key"] != row.Key {
					t.Fatal("original value changed", row)
				}
			}
			before := p.candidates.Load()
			again, err := a.CollectNative(context.Background(), "w", h.HoldID, "", request)
			requireNativeOutcome(t, again, err, "succeeded")
			if p.candidates.Load() != before || !reflect.DeepEqual(again, result) {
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
			a, p, h, _ := nativePages(t, []func() []contracts.UINode{func() []contracts.UINode { return nativeList(firstKeys, firstStart, false, false) }, func() []contracts.UINode { return nativeList(secondKeys, false, mode != "no-progress", false) }})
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
				p.input = func(c contracts.NativeCommand) error { return p.SetInputFault(c.RequestID, "disconnect") }
			case "field":
				request.Fields["key"] = contracts.NativeCollectField{Attribute: "role"}
			case "incomplete":
				p.candidate = func(_ context.Context, _ int, c *contracts.NativeCandidate) error {
					c.Tree = nativeList(firstKeys, true, false, false)
					c.TreeComplete = false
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
				if len(p.inputs()) != 1 || len(result.InputRefs) != 1 || p.candidates.Load() != 2 || p.full.Load() != 1 || len(result.Collect.Rows) != 2 {
					t.Fatal("UNKNOWN continued or lost partial", result)
				}
			}
			if mode == "field" || mode == "incomplete" {
				if len(p.inputs()) != 0 || p.full.Load() != 0 {
					t.Fatal("unavailable candidate dispatched", result)
				}
			}
		})
	}
}
func TestNativeCollectStabilityIncludesValuesNotCaptureLocalIDs(t *testing.T) {
	a, p, h, _ := nativePages(t, []func() []contracts.UINode{func() []contracts.UINode { return nativeList([]string{"final"}, true, true, false) }})
	original := p.candidate
	p.candidate = func(ctx context.Context, call int, c *contracts.NativeCandidate) error {
		if err := original(ctx, call, c); err != nil {
			return err
		}
		c.Tree[0].NodeID = fmt.Sprintf("capture-local-%d", call)
		if call == 1 {
			c.Tree[0].Children[1].Text = "moving"
		}
		return nil
	}
	result, err := a.CollectNative(context.Background(), "w", h.HoldID, "", collectRequest("stable-values"))
	requireNativeOutcome(t, result, err, "succeeded")
	if p.candidates.Load() != 3 || p.full.Load() != 1 || result.Collect.Rows[0].Key != "final" {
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
