// Package executiontrace records monotonic execution-stage costs for controlled
// performance investigations. It carries correlation, never execution authority.
package executiontrace

import (
	"context"
	"log/slog"
	"os"
	"strconv"
	"sync/atomic"
	"time"
)

var enabled = os.Getenv("VILOX_EXECUTION_TIMINGS") == "1"
var sequence atomic.Uint64

type key struct{}
type identity struct {
	request, attempt, device string
	trace                    string
	started                  time.Time
}

func Request(ctx context.Context, request string) context.Context {
	if !enabled {
		return ctx
	}
	trace := strconv.Itoa(os.Getpid()) + "-" + strconv.FormatUint(sequence.Add(1), 16)
	return context.WithValue(ctx, key{}, identity{request: request, trace: trace, started: time.Now()})
}

func Bind(ctx context.Context, attempt, device string) context.Context {
	if !enabled {
		return ctx
	}
	i, ok := ctx.Value(key{}).(identity)
	if !ok {
		return ctx
	}
	if attempt != "" {
		i.attempt = attempt
	}
	if device != "" {
		i.device = device
	}
	return context.WithValue(ctx, key{}, i)
}

func Copy(to, from context.Context) context.Context {
	if i, ok := from.Value(key{}).(identity); ok {
		return context.WithValue(to, key{}, i)
	}
	return to
}

func TraceID(ctx context.Context) string {
	i, _ := ctx.Value(key{}).(identity)
	return i.trace
}

// Stage is cheap when diagnostics are disabled. Callers close each stage once;
// nested stages are inclusive, so analysis must not sum parent and child spans.
func Stage(ctx context.Context, stage string) func() {
	i, ok := ctx.Value(key{}).(identity)
	if !ok {
		return func() {}
	}
	started := time.Now()
	return func() {
		finished := time.Now()
		slog.InfoContext(ctx, "execution_timing", "traceId", i.trace, "requestId", i.request, "attemptId", i.attempt,
			"deviceId", i.device, "stage", stage, "startNs", started.Sub(i.started).Nanoseconds(),
			"endNs", finished.Sub(i.started).Nanoseconds(), "durationNs", finished.Sub(started).Nanoseconds())
	}
}
