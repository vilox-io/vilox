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
	input                    string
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

// BindInput scopes diagnostics to the final native input ID. A child input
// keeps its request trace without changing the caller or sibling inputs.
func BindInput(ctx context.Context, input string) context.Context {
	if !enabled {
		return ctx
	}
	i, ok := ctx.Value(key{}).(identity)
	if !ok {
		return ctx
	}
	i.input = input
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
			"deviceId", i.device, "inputId", i.input, "stage", stage, "startNs", started.Sub(i.started).Nanoseconds(),
			"endNs", finished.Sub(i.started).Nanoseconds(), "durationNs", finished.Sub(started).Nanoseconds())
	}
}

// Enabled is used only to pass this process's diagnostic switch through the
// existing internal worker frame. No inherited environment grants authority.
func Enabled() bool { return enabled }

// WorkerRPCSpan is an optional internal worker-result diagnostic, never an API
// result or proof of a native effect. Its clock is local to one worker attempt.
type WorkerRPCSpan struct {
	Sequence         int64    `json:"sequence"`
	Operation        string   `json:"operation"`
	RequestID        string   `json:"requestId"`
	StartNS          int64    `json:"startNs"`
	EndNS            int64    `json:"endNs"`
	DurationNS       int64    `json:"durationNs"`
	RoundTripNS      *int64   `json:"roundTripNs"`
	Outcome          string   `json:"outcome"`
	InputRefs        []string `json:"inputRefs"`
	OmittedInputRefs int64    `json:"omittedInputRefs"`
}

// WorkerRPC writes the existing timing log channel after the owned worker
// result has arrived. Join to the Engine request by requestId; neither clock
// offsets nor absent Engine trace/step IDs can be inferred from these spans.
func WorkerRPC(ctx context.Context, attempt, device string, span WorkerRPCSpan) {
	if !enabled {
		return
	}
	stage := "worker.rpc.elapsed_until_failure"
	var roundTrip any
	if span.RoundTripNS != nil {
		stage = "worker.rpc.round_trip"
		roundTrip = *span.RoundTripNS
	}
	input := ""
	if len(span.InputRefs) == 1 {
		input = span.InputRefs[0]
	}
	slog.InfoContext(ctx, "execution_timing", "traceId", "", "requestId", span.RequestID,
		"attemptId", attempt, "deviceId", device, "inputId", input, "inputRefs", span.InputRefs,
		"omittedInputRefs", span.OmittedInputRefs, "stage", stage, "clock", "worker_monotonic",
		"sequence", span.Sequence, "operation", span.Operation, "outcome", span.Outcome,
		"startNs", span.StartNS, "endNs", span.EndNS, "durationNs", span.DurationNS, "roundTripNs", roundTrip)
}

// A lost/invalid result and a deliberately bounded diagnostic buffer remain
// visible as missing measurements. They never alter the attempt's verdict.
func WorkerRPCSummary(ctx context.Context, attempt, device, state string, started, finished, dropped, operationCount *int64) {
	if !enabled {
		return
	}
	value := func(number *int64) any {
		if number == nil {
			return nil
		}
		return *number
	}
	slog.InfoContext(ctx, "execution_timing_summary", "source", "worker_rpc", "attemptId", attempt,
		"deviceId", device, "state", state, "started", value(started), "finished", value(finished),
		"dropped", value(dropped), "operationCount", value(operationCount))
}
