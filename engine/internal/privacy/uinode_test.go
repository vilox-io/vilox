package privacy

import (
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"reflect"
	"testing"
)

func TestSensitiveNodeAttributesBecomeUnavailableFacts(t *testing.T) {
	pc, err := New(NewMemoryKeys()).ForWorkspace(harmonyPublicWorkspace())
	if err != nil {
		t.Fatal(err)
	}
	label, placeholder, hint := "private label", "private placeholder", "[masked]"
	node := unknownInput()
	node.InputProtection = "protected"
	node.Label, node.Placeholder, node.Hint = &label, &placeholder, &hint
	node.UnavailableFields = []string{"role"}
	projected := pc.RedactValue(node).(map[string]any)
	for _, field := range []string{"text", "label", "placeholder", "hint"} {
		if projected[field] != "[masked]" {
			t.Fatalf("sensitive %s escaped projection", field)
		}
	}
	if !reflect.DeepEqual(projected["unavailableFields"], []string{"hint", "label", "placeholder", "role", "text"}) || projected["nodeId"] != node.NodeID || projected["id"] != node.ID {
		t.Fatal("projection lost unknown facts or captured identity", projected)
	}
	if *node.Label != label || node.Text != "actual-ui-value" || len(node.UnavailableFields) != 1 {
		t.Fatal("projection modified the native frame")
	}
}

func TestSecretInNewNodeAttributeMasksPixelsAndPreservesKnownEmpty(t *testing.T) {
	keys := NewMemoryKeys()
	if err := keys.Set("secret/label", []byte("private-label")); err != nil {
		t.Fatal(err)
	}
	w := harmonyPublicWorkspace()
	w.Policy["secretRefs"] = []string{"keychain:vilox/label"}
	pc, err := New(keys).ForWorkspace(w)
	if err != nil {
		t.Fatal(err)
	}
	node := unknownInput()
	label := "private-label"
	node.Label = &label
	nodes, pixel := publicInputCapture(t, pc, []contracts.UINode{node}, []contracts.UINode{node}, "harmony", "dev.vilox.demo")
	r, g, b, _ := pixel.RGBA()
	if !nodes[0].Sensitive || r != 0 || g != 0 || b != 0 || nodes[0].Label == nil || *nodes[0].Label != "[masked]" {
		t.Fatal("new secret-bearing fact was not covered by existing capture masking")
	}
	empty := ""
	known := false
	public := contracts.UINode{NodeID: "capture:2", Text: "", Label: &empty, Placeholder: &empty, Editable: &known}
	raw, err := json.Marshal(pc.RedactValue(public))
	var result contracts.UINode
	if err != nil || json.Unmarshal(raw, &result) != nil || result.Label == nil || *result.Label != "" || result.Editable == nil || *result.Editable || len(result.UnavailableFields) != 0 {
		t.Fatal("known empty/false facts became unavailable", string(raw), err)
	}
}

func TestNestedNodeProjectionPreservesIndependentFactsAndSource(t *testing.T) {
	pc, err := New(NewMemoryKeys()).ForWorkspace(harmonyPublicWorkspace())
	if err != nil {
		t.Fatal(err)
	}
	empty, disabled := "", false
	node := contracts.UINode{
		NodeID: "parent", Text: "", Bounds: []int64{0, 0, 100, 100}, Label: &empty, Checked: &disabled,
		Children: []contracts.UINode{{
			NodeID: "private", Text: "private text", Sensitive: true, Bounds: []int64{1, 1, 90, 90}, Label: &empty,
			UnavailableFields: []string{"role"}, Children: []contracts.UINode{{
				NodeID: "public", Text: "public text", Bounds: []int64{2, 2, 80, 80}, Enabled: true, Editable: &disabled,
			}},
		}},
	}
	before, err := json.Marshal(node)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(pc.RedactValue(node))
	if err != nil {
		t.Fatal(err)
	}
	var projected contracts.UINode
	if err := json.Unmarshal(raw, &projected); err != nil {
		t.Fatal(err)
	}
	if projected.NodeID != "parent" || projected.Text != "" || projected.Label == nil || *projected.Label != "" || projected.Checked == nil || *projected.Checked || len(projected.Children) != 1 {
		t.Fatal("parent lost known facts or child structure", string(raw))
	}
	child := projected.Children[0]
	if child.NodeID != "private" || !child.Sensitive || child.Text != "[masked]" || child.Label == nil || *child.Label != "[masked]" || !reflect.DeepEqual(child.UnavailableFields, []string{"label", "role", "text"}) || len(child.Children) != 1 {
		t.Fatal("nested sensitive facts were not projected independently", string(raw))
	}
	grandchild := child.Children[0]
	if grandchild.NodeID != "public" || grandchild.Text != "public text" || grandchild.Sensitive || !grandchild.Enabled || grandchild.Editable == nil || *grandchild.Editable || len(grandchild.UnavailableFields) != 0 {
		t.Fatal("child sensitivity altered independent descendant facts", string(raw))
	}
	after, err := json.Marshal(node)
	if err != nil || string(before) != string(after) {
		t.Fatal("projection changed the captured source", err)
	}
}
