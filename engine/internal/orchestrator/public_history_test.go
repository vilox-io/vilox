package orchestrator

import (
	"dev.vilox/engine/internal/contracts"
	"fmt"
	"strings"
	"testing"
)

func TestPublicHistoryBoundsActualResultsAndKeepsDeviceContextsSeparate(t *testing.T) {
	history, other := publicActionHistory{}, publicActionHistory{}
	for i := 0; i < 10; i++ {
		history.Native(contracts.NativeInput{InputID: fmt.Sprint(i), Operation: "tap", Settlement: "settled_ok"}, fmt.Sprintf("public-%02d", i), fmt.Sprintf("tree-%d", i))
	}
	for _, outcome := range []string{"unknown_in_flight", "unknown_maybe_dispatched", "accepted", "in_flight"} {
		history.Native(contracts.NativeInput{InputID: "unknown", Operation: "type", Settlement: outcome}, "not completed", "unknown-evidence")
	}
	history.Native(contracts.NativeInput{Operation: "type", Settlement: "settled_ok"}, "missing input identity")
	goal := history.Goal("target")
	if len(history.records) != publicHistoryLimit || strings.Contains(goal, "public-00") || strings.Contains(goal, "public-01") ||
		!strings.Contains(goal, "public-02") || !strings.Contains(goal, "public-09") || strings.Contains(goal, "unknown") || strings.Contains(goal, "missing input") {
		t.Fatal(goal)
	}
	if strings.Index(goal, "public-02") > strings.Index(goal, "public-09") || other.Goal("other goal") != "other goal" {
		t.Fatal("history was reordered or crossed a device/attempt boundary")
	}
	refs := []string{"wait-tree"}
	history.Wait("wait completed", refs...)
	refs[0] = "changed"
	if len(history.records) != publicHistoryLimit || history.records[7].Result != "completed" || history.records[7].EvidenceRefs[0] != "wait-tree" {
		t.Fatal(history.records)
	}
}

func TestPublicHistoryPreservesOriginalDescriptionsWithoutReusingNativeTargets(t *testing.T) {
	value := "private-quote\"and\\slash-4826"
	history := publicActionHistory{}
	history.Native(contracts.NativeInput{InputID: "actual-input", Operation: "type", Settlement: "settled_ok", Payload: map[string]any{"selector": map[string]any{"nodeId": "old-capture-handle"}, "text": "never include params"}}, "typed "+value, "actual-tree")
	goal := history.Goal("goal " + value)
	if !strings.Contains(goal, value) || strings.Contains(goal, "old-capture-handle") || strings.Contains(goal, "never include params") || !strings.Contains(goal, "actual-tree") {
		t.Fatal("history lost original context or reused a native target", goal)
	}
}
