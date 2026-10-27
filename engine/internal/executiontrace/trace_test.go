package executiontrace

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
)

func TestDiagnosticCorrelationSurvivesBindingWithoutChangingAuthority(t *testing.T) {
	previous, logger := enabled, slog.Default()
	enabled = true
	var output bytes.Buffer
	slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
	t.Cleanup(func() { enabled = previous; slog.SetDefault(logger) })
	// Caller IDs are not constrained to HTTP-header syntax. Native correlation
	// must be bounded and separate, so enabling timings cannot reject the call.
	ctx := Request(context.Background(), strings.Repeat("untrusted\n", 100))
	ctx = Bind(ctx, "attempt", "device")
	bound := Copy(context.Background(), ctx)
	if TraceID(bound) == "" || strings.ContainsAny(TraceID(bound), "\r\n ") || len(TraceID(bound)) > 80 {
		t.Fatal("unsafe or unbounded native correlation", TraceID(bound))
	}
	outer := Stage(bound, "outer")
	Stage(bound, "inner")()
	outer()
	for _, line := range strings.Split(strings.TrimSpace(output.String()), "\n") {
		var row map[string]any
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatal(err)
		}
		if row["traceId"] != TraceID(bound) || row["attemptId"] != "attempt" || row["deviceId"] != "device" ||
			row["durationNs"].(float64) < 0 || row["endNs"].(float64) < row["startNs"].(float64) {
			t.Fatal("invalid correlated monotonic stage", row)
		}
	}
	if TraceID(Bind(context.Background(), "attempt", "device")) != "" {
		t.Fatal("binding created an unsolicited background trace")
	}
}

func TestDisabledDiagnosticsDoNotAddContextOrOutput(t *testing.T) {
	previous := enabled
	enabled = false
	t.Cleanup(func() { enabled = previous })
	ctx := context.Background()
	if Request(ctx, "request") != ctx || Bind(ctx, "attempt", "device") != ctx || TraceID(ctx) != "" {
		t.Fatal("disabled diagnostics altered context")
	}
	Stage(ctx, "ignored")()
}
