package authority

import (
	"context"
	"fmt"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/executiontrace"
	"dev.vilox/engine/internal/providers"
	"modernc.org/sqlite"
)

// BenchmarkTapEngineOverhead measures a ready selector through the real
// Authority, SQLite/evidence stores, intent journal and input settlement. The
// HTTP device endpoint adds no simulated delay; this is Engine overhead, not device
// latency or hardware acceptance. Setup, preparation and schema warmup are
// excluded from ns/op. No durability settings or execution stages are changed.
// To log existing inclusive stages, run from engine/:
//
//	VILOX_EXECUTION_TIMINGS=1 go test ./internal/authority -run '^$' -bench '^BenchmarkTapEngineOverhead$' -benchtime=10x -count=1
//
// Each warmup and measured action has its own trace ID. Without that environment
// setting, Request leaves the context unchanged and adds no stage logs. Nested
// stages are inclusive; do not sum parent and child durations.
func BenchmarkTapEngineOverhead(b *testing.B) {
	b.StopTimer()
	started := time.Now()
	a, native, hold := rawActFixture(b, rawActApplied)
	p := &tapOverheadProvider{Provider: native}
	a.providers[native.Platform()] = p
	b.Cleanup(func() {
		if err := a.Evidence.Close(context.Background()); err != nil {
			b.Error(err)
		}
	})
	setupTime := time.Since(started)
	ctx := b.Context()

	// Warm schema compilation and the ready device path once, without counting
	// that operation as a sample or reusing its idempotency identity below.
	started = time.Now()
	warmupCtx := executiontrace.Request(ctx, "bench-warmup")
	warmup, err := a.ActionNative(warmupCtx, "w", hold.HoldID, "", tapRequest("bench-warmup"))
	if err != nil || warmup.Status != "succeeded" {
		b.Fatalf("warmup: %+v %v", warmup, err)
	}
	warmupTime := time.Since(started)
	p.reads.reset()
	p.dispatches.reset()
	p.full.Store(0)
	p.candidates.Store(0)
	commits := benchmarkCommitCounter(b, a)

	var last contracts.NativeOperationOutcome
	b.ReportAllocs()
	b.ResetTimer()
	b.StartTimer()
	for i := 0; i < b.N; i++ {
		id := "bench-tap-" + strconv.Itoa(i)
		requestCtx := executiontrace.Request(ctx, id)
		last, err = a.ActionNative(requestCtx, "w", hold.HoldID, "", tapRequest(id))
		if err != nil || last.Status != "succeeded" {
			b.Fatalf("tap %d: %+v %v", i, last, err)
		}
	}
	b.StopTimer()

	operations := float64(b.N)
	b.ReportMetric(float64(commits.Load())/operations, "commits/op")
	b.ReportMetric(float64(p.full.Load())/operations, "full-reads/op")
	b.ReportMetric(float64(p.candidates.Load())/operations, "candidate-reads/op")
	b.ReportMetric(float64(p.reads.calls.Load())/operations, "native-reads/op")
	b.ReportMetric(float64(p.reads.nanoseconds.Load())/operations, "native-read-ns/op")
	b.ReportMetric(float64(p.dispatches.calls.Load())/operations, "dispatches/op")
	b.ReportMetric(float64(p.dispatches.nanoseconds.Load())/operations, "native-dispatch-ns/op")
	b.ReportMetric(float64(setupTime.Nanoseconds()), "setup-ns")
	b.ReportMetric(float64(warmupTime.Nanoseconds()), "warmup-ns")

	// Validate outside the measured section that the last successful sample
	// actually traversed the persistent journal and settled input boundary.
	var journal contracts.NativeOperationJournal
	if _, err := a.Store.Get(ctx, "native_operation", last.OperationID, &journal); err != nil {
		b.Fatal(err)
	}
	if journal.FinishedAt == "" || journal.Outcome.Status != "succeeded" || len(last.InputRefs) != 1 || len(last.ObservationRefs) != 0 || len(last.EvidenceRefs) != 0 || last.Act == nil || last.Act.Effect != "applied" {
		b.Fatalf("incomplete measured tap: journal=%+v outcome=%+v", journal, last)
	}
	var input contracts.NativeInput
	if _, err := a.Store.Get(ctx, "input", last.InputRefs[0], &input); err != nil || !contracts.CompletedInput(input) {
		b.Fatalf("measured tap did not settle: input=%+v err=%v", input, err)
	}
	if p.dispatches.calls.Load() != int64(b.N) {
		b.Fatalf("ready selector dispatched %d times for %d samples", p.dispatches.calls.Load(), b.N)
	}
}

type tapOverheadCall struct {
	calls       atomic.Int64
	nanoseconds atomic.Int64
}

func (c *tapOverheadCall) finish(started time.Time) {
	c.nanoseconds.Add(time.Since(started).Nanoseconds())
	c.calls.Add(1)
}
func (c *tapOverheadCall) reset() {
	c.calls.Store(0)
	c.nanoseconds.Store(0)
}

// Instrument provider boundaries while delegating every read and dispatch to
// the HTTP-backed Act fixture. Native reads include tree/candidate, control probes,
// App-context reads and execution-status queries; timing is provider wall time.
// Selector actionability and postconditions execute inside the device lifecycle.
// This benchmark retains no host observation or evidence when capture is none.
type tapOverheadProvider struct {
	providers.Provider
	full, candidates  atomic.Int32
	reads, dispatches tapOverheadCall
}

func (p *tapOverheadProvider) Observe(ctx context.Context, d contracts.Device, projection contracts.ObservationProjection, options providers.CaptureOptions) (providers.RawObservation, error) {
	defer p.reads.finish(time.Now())
	p.full.Add(1)
	return p.Provider.Observe(ctx, d, projection, options)
}
func (p *tapOverheadProvider) ObserveCandidate(ctx context.Context, d contracts.Device, options providers.CaptureOptions) (contracts.NativeCandidate, error) {
	defer p.reads.finish(time.Now())
	p.candidates.Add(1)
	return p.Provider.ObserveCandidate(ctx, d, options)
}
func (p *tapOverheadProvider) ProbeControl(ctx context.Context, d contracts.Device) error {
	defer p.reads.finish(time.Now())
	return p.Provider.ProbeControl(ctx, d)
}
func (p *tapOverheadProvider) AppContext(ctx context.Context, d contracts.Device) (string, error) {
	defer p.reads.finish(time.Now())
	return p.Provider.AppContext(ctx, d)
}
func (p *tapOverheadProvider) SessionStatus(ctx context.Context, d contracts.Device) (contracts.NativeExecutionStatus, error) {
	defer p.reads.finish(time.Now())
	return p.Provider.SessionStatus(ctx, d)
}
func (p *tapOverheadProvider) Execute(ctx context.Context, d contracts.Device, command contracts.NativeCommand) (contracts.NativeExecutionReply, error) {
	defer p.dispatches.finish(time.Now())
	return p.Provider.Execute(ctx, d, command)
}

// Count the isolated fixture writer's real SQLite commits. The hook changes
// no transaction outcome or durability setting and excludes schema/warmup work.
func benchmarkCommitCounter(b *testing.B, a *Authority) *atomic.Int64 {
	b.Helper()
	count := new(atomic.Int64)
	setHook := func(hook func() int32) error {
		connection, err := a.Store.DB.Conn(context.Background())
		if err != nil {
			return err
		}
		defer connection.Close()
		return connection.Raw(func(raw any) error {
			hooks, ok := raw.(sqlite.HookRegisterer)
			if !ok {
				return fmt.Errorf("SQLite connection has no transaction hooks")
			}
			hooks.RegisterCommitHook(hook)
			return nil
		})
	}
	if err := setHook(func() int32 { count.Add(1); return 0 }); err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() {
		if err := setHook(nil); err != nil {
			b.Error(err)
		}
	})
	return count
}
