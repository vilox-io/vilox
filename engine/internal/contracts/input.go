package contracts

// CompletedInput checks the actual completion channel used by an Engine step.
// A native RPC and a platform installer have different producers and replies.
func CompletedInput(input NativeInput) bool {
	if input.Settlement != "settled_ok" {
		return false
	}
	switch input.CertaintyMode {
	case "native_rpc":
		return input.Execution.RequestID == input.InputID && input.Execution.SessionID == input.SessionID && input.Execution.Status == "completed"
	case "verified_tool_receipt":
		return input.Receipt.InputID == input.InputID && input.Receipt.SessionID == input.SessionID && input.Receipt.PayloadHash == input.PayloadHash && input.Receipt.Source == "verified_tool_receipt" && input.Receipt.Outcome == "native_settled_ok"
	default:
		return false
	}
}
