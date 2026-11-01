package orchestrator

import (
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestPublicHistoryBoundsActualResultsAndKeepsDeviceContextsSeparate(t *testing.T) {
	history, other := publicActionHistory{}, publicActionHistory{}
	for i := 0; i < 10; i++ {
		history.Native(contracts.NativeInput{InputID: fmt.Sprint(i), Operation: "act", Settlement: "settled_ok"}, "tap", fmt.Sprintf("public-%02d", i), fmt.Sprintf("tree-%d", i))
	}
	for _, outcome := range []string{"interrupted", "running", "accepted", "in_flight"} {
		history.Native(contracts.NativeInput{InputID: "unknown", Operation: "act", Settlement: outcome}, "type", "not completed", "unknown-evidence")
	}
	history.Native(contracts.NativeInput{Operation: "act", Settlement: "settled_ok"}, "type", "missing input identity")
	context := history.Context()
	if len(context) != publicHistoryLimit {
		t.Fatal(context)
	}
	for i, record := range context {
		if record.PublicExplanation != fmt.Sprintf("public-%02d", i+2) || record.Result != "settled_ok" {
			t.Fatal("history includes unconfirmed results or changed ordering", context)
		}
	}
	if len(other.Context()) != 0 {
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
	history.Native(contracts.NativeInput{InputID: "actual-input", Operation: "act", Settlement: "settled_ok", Payload: map[string]any{"selector": map[string]any{"nodeId": "old-capture-handle"}, "text": "never include params"}}, "type", "typed "+value, "actual-tree")
	context := history.Context()
	raw, err := json.Marshal(context)
	if err != nil || context[0].Operation != "type" || context[0].PublicExplanation != "typed "+value || strings.Contains(string(raw), "old-capture-handle") || strings.Contains(string(raw), "never include params") || !strings.Contains(string(raw), "actual-tree") {
		t.Fatal("history lost original context or reused a native target", context, err)
	}
	context[0].PublicExplanation, context[0].EvidenceRefs[0] = "changed", "changed"
	if history.Context()[0].PublicExplanation != "typed "+value || history.Context()[0].EvidenceRefs[0] != "actual-tree" {
		t.Fatal("a consumer mutated the original history", history.records)
	}
}

func TestPublicHistoryBoundsUnicodeWithoutChangingOriginalRecord(t *testing.T) {
	history := publicActionHistory{}
	description := strings.Repeat("页面", 200)
	history.Wait(description)
	if got := history.Context()[0].PublicExplanation; got != strings.Repeat("页面", 150) || history.records[0].PublicExplanation != description {
		t.Fatal("bounded context split a code point or changed original evidence", got)
	}
}
