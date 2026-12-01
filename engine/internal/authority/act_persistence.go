package authority

import "dev.vilox/engine/internal/contracts"

// Device capture bytes belong to quota-managed Evidence. SQL results retain
// only their real source; truncation describes the evidence, not this metadata.
func actResultMetadata(result contracts.NativeActResult) contracts.NativeActResult {
	result.After = contracts.NativeActAfter{CaptureSeq: result.After.CaptureSeq, AppContext: result.After.AppContext}
	return result
}

func actInputMetadata(input contracts.NativeInput) contracts.NativeInput {
	if input.Execution.Act != nil {
		result := actResultMetadata(*input.Execution.Act)
		input.Execution.Act = &result
	}
	return input
}
