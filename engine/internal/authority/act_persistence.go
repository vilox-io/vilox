package authority

import (
	"encoding/json"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
)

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

func actOriginalHash(input contracts.NativeInput) (string, error) {
	raw, err := json.Marshal(input)
	if err != nil {
		return "", err
	}
	return digest.Hash(raw), nil
}

func actHasCapture(result contracts.NativeActResult) bool {
	return result.After.CaptureSeq != "" || result.After.Screenshot != "" || result.After.TreeDiff != nil
}
