package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

func TestNativeInputProjectsCaptureReferenceIndependentOfHostTree(t *testing.T) {
	for _, depth := range []int{21, 60} {
		a, base, hold := setup(t)
		provider := &selectorInputProvider{Provider: base}
		a.providers[base.Platform()] = provider
		ctx := context.Background()
		observation, err := a.Observe(ctx, "w", hold.HoldID, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
		if err != nil {
			t.Fatal(err)
		}
		leaf := contracts.UINode{NodeID: "target", ID: "login", Text: strings.Repeat("host-only-tree", 10000), Class: "Button", Enabled: true, Visible: selectorBool(true), Bounds: []int64{0, 0, 10, 10}}
		for index := 0; index < depth; index++ {
			leaf = contracts.UINode{NodeID: "parent:" + strconv.Itoa(index), Text: "", Class: "View", Enabled: true, Children: []contracts.UINode{leaf}}
		}
		observation.Tree = []contracts.UINode{leaf}
		if err := a.Store.Put(ctx, "observation", observation.ObsID, "w", observation); err != nil {
			t.Fatal(err)
		}
		input, err := a.Input(ctx, "w", hold.HoldID, "", "capture-projection", "tap", map[string]any{"app": observation.AppContext, "selector": map[string]any{"nodeId": "target"}}, observation.ObsID)
		if err != nil || input.Settlement != "settled_ok" || len(provider.commands) != 1 {
			t.Fatal(input, err, len(provider.commands))
		}
		command := provider.commands[0]
		wire, err := json.Marshal(command)
		if err != nil || len(wire) > 2048 || strings.Contains(string(wire), "host-only") {
			t.Fatalf("host capture leaked into native input: bytes=%d err=%v", len(wire), err)
		}
		var object map[string]any
		if json.Unmarshal(wire, &object) != nil {
			t.Fatal("invalid command JSON")
		}
		capture := object["observation"].(map[string]any)
		if len(capture) != 4 || capture["captureSeq"] != observation.CaptureSeq || capture["sessionId"] != observation.SessionID || capture["appContext"] != observation.AppContext {
			t.Fatal("capture reference lost execution session", capture)
		}
		if err := contracts.Validate("NativeCommand", object); err != nil {
			t.Fatal(err)
		}
	}
}
