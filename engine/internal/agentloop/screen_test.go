package agentloop

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/vilox-io/vilox/engine/contracts"
)

func TestSelectorPrefersUniqueSemanticID(t *testing.T) {
	screen := &liveScreen{
		ObservationID: "obs-1",
		DeviceID:      "dev-1",
		AppID:         "dev.vilox.fixture",
		Nodes: []screenNode{
			{Ref: 1, ID: "lab-home", Enabled: true},
			{Ref: 2, Parent: 1, ID: "lab-nav-dup", Text: "Duplicates", CaptionClass: "android.widget.TextView", Enabled: true, Clickable: true},
			{Ref: 3, Parent: 1, ID: "lab-dup-shuffle", Text: "Shuffle ids", CaptionClass: "android.widget.TextView", Enabled: true, Clickable: true},
		},
	}
	for ref, want := range map[int]string{
		2: "lab-nav-dup",
		3: "lab-dup-shuffle",
	} {
		selector, err := screen.selector(ref)
		if err != nil {
			t.Fatalf("selector(%d): %v", ref, err)
		}
		if expected := map[string]any{"id": want}; !reflect.DeepEqual(selector, expected) {
			t.Fatalf("selector(%d) = %#v, want %#v", ref, selector, expected)
		}
	}

	session := Session{Target: Target{App: "dev.vilox.fixture"}, Screen: screen}
	params := map[string]any{
		"action": "tap", "deviceId": "dev-1", "observationId": "obs-1", "nodeRef": float64(2),
	}
	if err := session.resolveAction(params); err != nil {
		t.Fatalf("resolveAction: %v", err)
	}
	if got := params["selector"]; !reflect.DeepEqual(got, map[string]any{"id": "lab-nav-dup"}) {
		t.Fatalf("action selector = %#v, want id lab-nav-dup", got)
	}
}

func TestCompactScreenIgnoresCaptureLocalAndUnavailableIDs(t *testing.T) {
	tree := []contracts.UINode{
		{NodeID: "59:0/0", ID: "lab-dup-shuffle", Text: "Shuffle ids", Enabled: true, Clickable: true},
		{NodeID: "59:0/1", ID: "capture-only", Text: "Fallback", Enabled: true, UnavailableFields: []string{"id"}},
	}
	screen := compactScreen(
		ToolCall{ID: "obs-1", Params: encode(map[string]any{"deviceId": "dev-1"})},
		map[string]any{"source": "live", "stale": false, "tree": tree, "appId": "dev.vilox.fixture"},
	)
	if screen == nil || len(screen.Nodes) != 2 {
		t.Fatalf("compactScreen = %#v", screen)
	}
	if screen.Nodes[0].ID != "lab-dup-shuffle" || screen.Nodes[1].ID != "" {
		t.Fatalf("compacted IDs = %q, %q", screen.Nodes[0].ID, screen.Nodes[1].ID)
	}
	selector, err := screen.selector(1)
	if err != nil || !reflect.DeepEqual(selector, map[string]any{"id": "lab-dup-shuffle"}) {
		t.Fatalf("capture-local NodeID leaked into selector: %#v, %v", selector, err)
	}
	selector, err = screen.selector(2)
	if err != nil || !reflect.DeepEqual(selector, map[string]any{"text": "Fallback"}) {
		t.Fatalf("unavailable ID selector = %#v, %v", selector, err)
	}
}

func TestSelectorKeepsRepeatedRowControlsScoped(t *testing.T) {
	for _, tc := range []struct {
		name         string
		captionClass string
	}{
		{name: "caption lifted from child", captionClass: "android.widget.TextView"},
		{name: "direct button text", captionClass: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nodes := []screenNode{
				{Ref: 1, ID: "android:id/content", Enabled: true},
				{Ref: 2, Parent: 1, ID: "lab-dup-shuffle", Text: "Shuffle ids", CaptionClass: tc.captionClass, Enabled: true, Clickable: true},
			}
			rowRefs := make([]int, 0, 10)
			deleteRefs := make([]int, 0, 10)
			for index := 0; index < 10; index++ {
				rowRef := len(nodes) + 1
				nodes = append(nodes, screenNode{Ref: rowRef, Parent: 1, ID: fmt.Sprintf("lab-dup-row-%d", index), Enabled: true})
				deleteRef := len(nodes) + 1
				nodes = append(nodes, screenNode{
					Ref: deleteRef, Parent: rowRef, ID: fmt.Sprintf("lab-dup-delete-%02x", index),
					Text: "删除", CaptionClass: tc.captionClass, Enabled: true, Clickable: true,
				})
				rowRefs = append(rowRefs, rowRef)
				deleteRefs = append(deleteRefs, deleteRef)
			}
			screen := &liveScreen{Nodes: nodes}
			selector, err := screen.selector(2)
			if err != nil || !reflect.DeepEqual(selector, map[string]any{"id": "lab-dup-shuffle"}) {
				t.Fatalf("unique caption selector = %#v, %v", selector, err)
			}
			for _, row := range []int{0, 7} {
				selector, err := screen.selector(deleteRefs[row])
				if err != nil {
					t.Fatalf("row %d selector: %v", row, err)
				}
				want := map[string]any{
					"kind":     "descendant",
					"ancestor": map[string]any{"id": fmt.Sprintf("lab-dup-row-%d", row)},
					"locator":  map[string]any{"text": "删除"},
				}
				if !reflect.DeepEqual(selector, want) {
					t.Fatalf("row %d selector = %#v, want %#v", row, selector, want)
				}
			}
			if rowRefs[0] == rowRefs[7] || deleteRefs[0] == deleteRefs[7] {
				t.Fatal("same-text targets must resolve to distinct row scopes")
			}
		})
	}

	t.Run("duplicate caption child keeps button ID", func(t *testing.T) {
		screen := &liveScreen{Nodes: []screenNode{
			{Ref: 1, ID: "content", Enabled: true},
			{Ref: 2, Parent: 1, ID: "submit", Text: "Submit", Enabled: true, Clickable: true},
			{Ref: 3, Parent: 2, Text: "Submit", Enabled: true},
		}}
		selector, err := screen.selector(2)
		if err != nil || !reflect.DeepEqual(selector, map[string]any{"id": "submit"}) {
			t.Fatalf("button with caption child selector = %#v, %v", selector, err)
		}
	})

	t.Run("shared parent cannot disambiguate repeated text", func(t *testing.T) {
		screen := &liveScreen{Nodes: []screenNode{
			{Ref: 1, ID: "form", Enabled: true},
			{Ref: 2, Parent: 1, ID: "save-a", Text: "Save", Enabled: true},
			{Ref: 3, Parent: 1, ID: "save-b", Text: "Save", Enabled: true},
		}}
		for ref, want := range map[int]string{2: "save-a", 3: "save-b"} {
			selector, err := screen.selector(ref)
			if err != nil || !reflect.DeepEqual(selector, map[string]any{"id": want}) {
				t.Fatalf("selector(%d) = %#v, %v; want id %s", ref, selector, err, want)
			}
		}
	})

	t.Run("editable control keeps unique ID with repeated label", func(t *testing.T) {
		screen := &liveScreen{Nodes: []screenNode{
			{Ref: 1, ID: "row-a", Enabled: true},
			{Ref: 2, Parent: 1, ID: "name-a", Label: "Name", Editable: true, Enabled: true},
			{Ref: 3, ID: "row-b", Enabled: true},
			{Ref: 4, Parent: 3, ID: "name-b", Label: "Name", Editable: true, Enabled: true},
		}}
		for ref, want := range map[int]string{2: "name-a", 4: "name-b"} {
			selector, err := screen.selector(ref)
			if err != nil || !reflect.DeepEqual(selector, map[string]any{"id": want}) {
				t.Fatalf("selector(%d) = %#v, %v; want id %s", ref, selector, err, want)
			}
		}
	})
}

func TestSelectorDuplicateIDFallsBackToTextLabelOrScope(t *testing.T) {
	t.Run("unique text", func(t *testing.T) {
		screen := &liveScreen{Nodes: []screenNode{
			{Ref: 1, ID: "shared", Text: "First", Enabled: true},
			{Ref: 2, ID: "shared", Text: "Second", Enabled: true},
		}}
		for ref, want := range map[int]string{1: "First", 2: "Second"} {
			selector, err := screen.selector(ref)
			if err != nil || !reflect.DeepEqual(selector, map[string]any{"text": want}) {
				t.Fatalf("selector(%d) = %#v, %v; want text %s", ref, selector, err, want)
			}
		}
	})

	t.Run("unique label", func(t *testing.T) {
		screen := &liveScreen{Nodes: []screenNode{
			{Ref: 1, ID: "shared", Label: "Search", Enabled: true},
			{Ref: 2, ID: "shared", Label: "Settings", Enabled: true},
		}}
		for ref, want := range map[int]string{1: "Search", 2: "Settings"} {
			selector, err := screen.selector(ref)
			if err != nil || !reflect.DeepEqual(selector, map[string]any{"label": want}) {
				t.Fatalf("selector(%d) = %#v, %v; want label %s", ref, selector, err, want)
			}
		}
	})

	t.Run("same text scoped by row", func(t *testing.T) {
		screen := &liveScreen{Nodes: []screenNode{
			{Ref: 1, ID: "row-a", Enabled: true},
			{Ref: 2, Parent: 1, ID: "shared", Text: "Delete", Enabled: true},
			{Ref: 3, ID: "row-b", Enabled: true},
			{Ref: 4, Parent: 3, ID: "shared", Text: "Delete", Enabled: true},
		}}
		for ref, row := range map[int]string{2: "row-a", 4: "row-b"} {
			selector, err := screen.selector(ref)
			if err != nil {
				t.Fatalf("selector(%d): %v", ref, err)
			}
			want := map[string]any{
				"kind":     "descendant",
				"ancestor": map[string]any{"id": row},
				"locator":  map[string]any{"text": "Delete"},
			}
			if !reflect.DeepEqual(selector, want) {
				t.Fatalf("selector(%d) = %#v, want %#v", ref, selector, want)
			}
		}
	})

	t.Run("unscoped duplicate remains ambiguous", func(t *testing.T) {
		screen := &liveScreen{Nodes: []screenNode{
			{Ref: 1, ID: "shared", Text: "Delete", Enabled: true},
			{Ref: 2, ID: "shared", Text: "Delete", Enabled: true},
		}}
		if _, err := screen.selector(1); err == nil || err.Error() != "AGENT_NODE_AMBIGUOUS" {
			t.Fatalf("selector error = %v, want AGENT_NODE_AMBIGUOUS", err)
		}
	})
}

func TestSelectorPreservesProtectedDisabledAndTruncatedBehavior(t *testing.T) {
	guarded := &liveScreen{Nodes: []screenNode{
		{Ref: 1, ID: "protected-field", Text: "Account", Enabled: true, Protected: true},
		{Ref: 2, ID: "disabled-action", Text: "Submit", Enabled: false},
	}}
	if _, err := guarded.selector(1); err == nil || err.Error() != "AGENT_PROTECTED_INPUT" {
		t.Fatalf("protected selector error = %v, want AGENT_PROTECTED_INPUT", err)
	}
	if _, err := guarded.selector(2); err == nil || err.Error() != "AGENT_NODE_DISABLED" {
		t.Fatalf("disabled selector error = %v, want AGENT_NODE_DISABLED", err)
	}

	truncated := &liveScreen{Truncated: true, Nodes: []screenNode{
		{Ref: 1, ID: "root", Enabled: true},
		{Ref: 2, Parent: 1, ID: "submit", Text: "Submit", Enabled: true},
	}}
	selector, err := truncated.selector(2)
	want := map[string]any{
		"kind":     "descendant",
		"ancestor": map[string]any{"id": "root"},
		"locator":  map[string]any{"text": "Submit"},
	}
	if err != nil || !reflect.DeepEqual(selector, want) {
		t.Fatalf("truncated scoped selector = %#v, %v; want %#v", selector, err, want)
	}

	truncatedRoot := &liveScreen{Truncated: true, Nodes: []screenNode{
		{Ref: 1, ID: "submit", Text: "Submit", Enabled: true},
	}}
	if _, err := truncatedRoot.selector(1); err == nil || err.Error() != "AGENT_NODE_AMBIGUOUS" {
		t.Fatalf("truncated unique ID error = %v, want AGENT_NODE_AMBIGUOUS", err)
	}

	truncatedIDOnly := &liveScreen{Truncated: true, Nodes: []screenNode{
		{Ref: 1, ID: "root", Enabled: true},
		{Ref: 2, Parent: 1, ID: "submit", Enabled: true},
	}}
	selector, err = truncatedIDOnly.selector(2)
	want = map[string]any{
		"kind":     "descendant",
		"ancestor": map[string]any{"id": "root"},
		"locator":  map[string]any{"id": "submit"},
	}
	if err != nil || !reflect.DeepEqual(selector, want) {
		t.Fatalf("truncated ID-only selector = %#v, %v; want %#v", selector, err, want)
	}
}
