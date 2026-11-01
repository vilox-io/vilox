package mcpserver

import (
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
)

// NativeFailed marks a negative or unresolved effect as a tool failure without
// changing the original input/action IDs, evidence or effect certainty.
func NativeFailed(method string, raw json.RawMessage) bool {
	switch method {
	case "manual.action", "manual.scroll", "manual.wait", "manual.collect":
		var outcome contracts.NativeOperationOutcome
		if json.Unmarshal(raw, &outcome) != nil {
			return true
		}
		return outcome.Status != "succeeded" && outcome.Status != "noop" || outcome.Act != nil && outcome.Act.Effect != "applied"
	case "input.reconcile":
		var result contracts.InputReconciliation
		if json.Unmarshal(raw, &result) != nil {
			return true
		}
		return result.Status != "resolved" || result.Result == nil || result.Result.Effect != "applied"
	}
	return false
}
