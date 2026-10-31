package authority

import (
	"context"
	"strconv"
	"testing"
)

// BenchmarkTapEngineOverhead measures the Engine-side cost of one selector tap
// against the zero-latency fake device: scope admission, readiness capture,
// evidence hand-off, intent journal, dispatch and settlement.
func BenchmarkTapEngineOverhead(b *testing.B) {
	a, _, hold := setup(b)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		outcome, err := a.ActionNative(ctx, "w", hold.HoldID, "", tapRequest("bench-tap-"+strconv.Itoa(i)))
		if err != nil || outcome.Status != "succeeded" {
			b.Fatalf("tap %d: %+v %v", i, outcome, err)
		}
	}
}
