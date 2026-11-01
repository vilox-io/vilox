package appsdk

import (
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"testing"
)

// Exercise the actual public projection and Go JSON implementation. Read-only
// calls have no NativeInput, while unknown writes retain their durable identity.
func TestWirePreservesReadonlyAndUnknownWriteLedgerPresence(t *testing.T) {
	for _, input := range []*contracts.NativeInput{nil, {InputID: "durable-write", Settlement: "unknown"}} {
		raw, err := json.Marshal((CallResult{SDKSessionID: "sdk", Effect: "read", Dispatched: true, Settlement: "completed", Input: input}).Wire())
		if err != nil {
			t.Fatal(err)
		}
		var value map[string]json.RawMessage
		if err = json.Unmarshal(raw, &value); err != nil {
			t.Fatal(err)
		}
		field, present := value["input"]
		if input == nil {
			if present {
				t.Fatalf("read-only call manufactured a ledger: %s", raw)
			}
		} else {
			var actual contracts.NativeInput
			if !present || json.Unmarshal(field, &actual) != nil || actual.InputID != input.InputID || actual.Settlement != "unknown" {
				t.Fatalf("unknown write identity lost: %s", raw)
			}
		}
	}
}
