package orchestrator

import (
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/privacy"
	"fmt"
	"strings"
	"testing"
)

func historyPrivacy(t *testing.T) *privacy.Context {
	t.Helper()
	pc, err := privacy.New(privacy.NewMemoryKeys()).ForWorkspace(contracts.Workspace{WorkspaceID: "w", Policy: map[string]any{"modelEgress": "local-only"}})
	if err != nil {
		t.Fatal(err)
	}
	return pc
}

func TestPublicHistoryBoundsActualResultsAndKeepsDeviceContextsSeparate(t *testing.T) {
	history, other := publicActionHistory{}, publicActionHistory{}
	for i := 0; i < 10; i++ {
		history.Native(contracts.NativeInput{InputID: fmt.Sprint(i), Operation: "tap", Settlement: "settled_ok"}, fmt.Sprintf("public-%02d", i), fmt.Sprintf("tree-%d", i))
	}
	for _, outcome := range []string{"unknown_in_flight", "unknown_maybe_dispatched", "accepted", "in_flight"} {
		history.Native(contracts.NativeInput{InputID: "unknown", Operation: "type", Settlement: outcome}, "not completed", "unknown-evidence")
	}
	history.Native(contracts.NativeInput{Operation: "type", Settlement: "settled_ok"}, "missing input identity")
	goal := history.Goal("target", historyPrivacy(t))
	if len(history.records) != publicHistoryLimit || strings.Contains(goal, "public-00") || strings.Contains(goal, "public-01") ||
		!strings.Contains(goal, "public-02") || !strings.Contains(goal, "public-09") || strings.Contains(goal, "unknown") || strings.Contains(goal, "missing input") {
		t.Fatal(goal)
	}
	if strings.Index(goal, "public-02") > strings.Index(goal, "public-09") || other.Goal("other goal", historyPrivacy(t)) != "other goal" {
		t.Fatal("history was reordered or crossed a device/attempt boundary")
	}
	refs := []string{"wait-tree"}
	history.Wait("wait completed", refs...)
	refs[0] = "changed"
	if len(history.records) != publicHistoryLimit || history.records[7].Result != "completed" || history.records[7].EvidenceRefs[0] != "wait-tree" {
		t.Fatal(history.records)
	}
}

func TestPublicHistoryRedactsCurrentSecretsAndNeverIncludesNativeParams(t *testing.T) {
	keys := privacy.NewMemoryKeys()
	secret := "private-quote\"and\\slash-4826"
	if err := keys.Set("secret/token", []byte(secret)); err != nil {
		t.Fatal(err)
	}
	priv := privacy.New(keys)
	workspace := contracts.Workspace{WorkspaceID: "w", Policy: map[string]any{"modelEgress": "local-only", "secretRefs": []string{"keychain:vilox/token"}}}
	history := publicActionHistory{}
	history.Native(contracts.NativeInput{InputID: "actual-input", Operation: "type", Settlement: "settled_ok", Payload: map[string]any{
		"selector": map[string]any{"nodeId": "old-capture-handle"}, "text": "never include params",
	}}, "typed "+secret, "actual-tree")
	pc, err := priv.ForWorkspace(workspace)
	if err != nil {
		t.Fatal(err)
	}
	goal := history.Goal("goal "+secret, pc)
	if strings.Contains(goal, secret) || strings.Contains(goal, "old-capture-handle") || strings.Contains(goal, "never include params") || !strings.Contains(goal, "[redacted]") || !strings.Contains(goal, "actual-tree") {
		t.Fatal("private input or stale target escaped into model context")
	}
	rotated := "rotated-secret-9267"
	if err := keys.Set("secret/token", []byte(rotated)); err != nil {
		t.Fatal(err)
	}
	history.Wait("wait "+rotated, "new-tree")
	pc, err = priv.ForWorkspace(workspace)
	if err != nil {
		t.Fatal(err)
	}
	goal = history.Goal("goal", pc)
	if strings.Contains(goal, rotated) || strings.Contains(goal, secret) {
		t.Fatal("current history policy did not include rotation")
	}
}
