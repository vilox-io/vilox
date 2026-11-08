package mcpserver

import (
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
)

// NativeFailed marks a negative or unresolved effect as a tool failure without
// changing the original input/action IDs, evidence or effect certainty.
func NativeFailed(method string, raw json.RawMessage) bool {
	switch method {
	case "manual.wait":
		var result contracts.NativeWaitResult
		if json.Unmarshal(raw, &result) != nil || contracts.Validate("NativeWaitResult", raw) != nil {
			return true
		}
		return result.Status != "matched"
	case "manual.action", "manual.scroll", "manual.collect":
		var outcome contracts.NativeOperationOutcome
		if json.Unmarshal(raw, &outcome) != nil {
			return true
		}
		return outcome.Status != "succeeded" && outcome.Status != "noop" || outcome.Act != nil && outcome.Act.Effect != "applied"
	case "recording.input":
		var result contracts.RecordingInputResult
		if json.Unmarshal(raw, &result) != nil || result.Recording.ErrorCode != "" {
			return true
		}
		if result.Input.InputID != "" {
			return result.Input.Settlement != "settled_ok" || result.Input.Execution.Act != nil && result.Input.Execution.Act.Effect != "applied"
		}
		return result.Assertion.Status != "matched"
	case "recording.stop":
		var result contracts.RecordingSession
		return json.Unmarshal(raw, &result) != nil || result.State != "stopped" || result.ErrorCode != "" || result.Draft.CaseID == ""
	case "recording.status":
		var result contracts.RecordingSession
		return json.Unmarshal(raw, &result) != nil || result.State == "incomplete" || result.ErrorCode != ""
	case "input.reconcile":
		var result contracts.InputReconciliation
		if json.Unmarshal(raw, &result) != nil {
			return true
		}
		return result.Status != "resolved" || result.Result == nil || result.Result.Effect != "applied"
	}
	return false
}
