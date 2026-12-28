package rundir

import (
	"sort"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
)

// Review describes the provider work within one step. A valid negative
// verdict is a successful request and a failed assertion.
type Review struct {
	Details           *contracts.VisualReviewDetails `json:"details,omitempty"`
	ReferenceKey      string                         `json:"referenceKey,omitempty"`
	ReferenceImage    string                         `json:"referenceImage,omitempty"`
	ReferenceVersion  string                         `json:"referenceVersion,omitempty"`
	ReferencePlatform string                         `json:"referencePlatform,omitempty"`
	ReferenceCreated  bool                           `json:"referenceCreated,omitempty"`
	HTTPStatus        int                            `json:"httpStatus,omitempty"`
	StartedAt         string                         `json:"startedAt"`
	DurationMs        int64                          `json:"durationMs"`
	Failed            bool                           `json:"failed"`
	ModelCalls        []map[string]any               `json:"modelCalls,omitempty"`
}

type reviewInterval struct {
	start, end time.Time
	failed     bool
}

func (c *Cell) BeginReview() error {
	c.run.mu.Lock()
	defer c.run.mu.Unlock()
	c.reviewing++
	if err := c.run.writeAttemptsLocked(); err != nil {
		c.reviewing--
		return err
	}
	return nil
}

func (c *Cell) FinishReview(start, end time.Time, failed bool) (*Review, error) {
	c.run.mu.Lock()
	defer c.run.mu.Unlock()
	c.reviewing--
	c.reviews = append(c.reviews, reviewInterval{start, end, failed})
	return &Review{StartedAt: start.UTC().Format(time.RFC3339Nano), DurationMs: end.Sub(start).Milliseconds(), Failed: failed}, c.run.writeAttemptsLocked()
}

func (row *CellResult) setDuration(d time.Duration) {
	row.DurationMs = d.Milliseconds()
	if row.AITiming != nil && row.Status != StatusRunning {
		net := max(0, row.DurationMs-row.AITiming.DurationMs)
		row.AutomationMs = &net
	}
}

type timingSpan struct {
	start time.Time
	end   time.Time
}

func unionTimingSpans(spans []timingSpan) []timingSpan {
	if len(spans) == 0 {
		return nil
	}
	sorted := append([]timingSpan(nil), spans...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].start.Equal(sorted[j].start) {
			return sorted[i].end.Before(sorted[j].end)
		}
		return sorted[i].start.Before(sorted[j].start)
	})
	merged := []timingSpan{sorted[0]}
	for _, span := range sorted[1:] {
		last := &merged[len(merged)-1]
		if !span.start.After(last.end) {
			if span.end.After(last.end) {
				last.end = span.end
			}
			continue
		}
		merged = append(merged, span)
	}
	return merged
}

// summarizeReviewIntervals derives both cumulative call time and concurrent
// wall occupancy from the actual completed review intervals. A nil interval
// slice means intervals were not recorded, so no timing is reported.
func summarizeReviewIntervals(raw []contracts.ReviewTimingInterval, failures, inFlight int64) (*contracts.ReviewTiming, bool) {
	if raw == nil || failures < 0 || failures > int64(len(raw)) {
		return nil, false
	}
	type parsedInterval struct {
		span timingSpan
		item contracts.ReviewTimingInterval
	}
	parsed := make([]parsedInterval, 0, len(raw))
	for _, item := range raw {
		if item.DurationMs < 0 {
			return nil, false
		}
		start, err := time.Parse(time.RFC3339Nano, item.StartedAt)
		if err != nil {
			return nil, false
		}
		parsed = append(parsed, parsedInterval{
			span: timingSpan{start: start, end: start.Add(time.Duration(item.DurationMs) * time.Millisecond)},
			item: item,
		})
	}
	sort.SliceStable(parsed, func(i, j int) bool {
		if parsed[i].span.start.Equal(parsed[j].span.start) {
			return parsed[i].span.end.Before(parsed[j].span.end)
		}
		return parsed[i].span.start.Before(parsed[j].span.start)
	})
	stats := &contracts.ReviewTiming{
		InFlight:  inFlight,
		Requests:  int64(len(parsed)),
		Failures:  failures,
		SamplesMs: make([]int64, 0, len(parsed)),
		Intervals: make([]contracts.ReviewTimingInterval, 0, len(parsed)),
	}
	spans := make([]timingSpan, 0, len(parsed))
	for _, entry := range parsed {
		stats.Intervals = append(stats.Intervals, entry.item)
		stats.SamplesMs = append(stats.SamplesMs, entry.item.DurationMs)
		stats.CumulativeMs += entry.item.DurationMs
		spans = append(spans, entry.span)
	}
	var union time.Duration
	for _, span := range unionTimingSpans(spans) {
		union += span.end.Sub(span.start)
	}
	stats.DurationMs = union.Milliseconds()
	percentiles(stats)
	return stats, true
}

func combineReviewTimings(parts []*contracts.ReviewTiming) (*contracts.ReviewTiming, bool) {
	intervals := make([]contracts.ReviewTimingInterval, 0)
	var failures, inFlight int64
	for _, part := range parts {
		if part == nil || part.Intervals == nil {
			return nil, false
		}
		intervals = append(intervals, part.Intervals...)
		failures += part.Failures
		inFlight += part.InFlight
	}
	return summarizeReviewIntervals(intervals, failures, inFlight)
}

// Concurrent review calls have independent latency samples, while durationMs
// is their wall-clock union. cumulativeMs is the sum of individual reviews.
// The caller holds the run lock.
func reviewStats(intervals []reviewInterval) *contracts.ReviewTiming {
	raw := make([]contracts.ReviewTimingInterval, 0, len(intervals))
	var failures int64
	for _, interval := range intervals {
		if interval.failed {
			failures++
		}
		duration := interval.end.Sub(interval.start)
		if duration < 0 {
			duration = 0
		}
		raw = append(raw, contracts.ReviewTimingInterval{
			StartedAt:  interval.start.UTC().Format(time.RFC3339Nano),
			DurationMs: duration.Milliseconds(),
		})
	}
	stats, ok := summarizeReviewIntervals(raw, failures, 0)
	if !ok {
		return &contracts.ReviewTiming{Intervals: []contracts.ReviewTimingInterval{}}
	}
	return stats
}

func percentile(sorted []int64, p int) int64 {
	return sorted[(len(sorted)*p-1)/100]
}

func percentiles(stats *contracts.ReviewTiming) {
	if len(stats.SamplesMs) == 0 {
		return
	}
	values := stats.SamplesMs
	sort.Slice(values, func(i, j int) bool { return values[i] < values[j] })
	stats.P50Ms = percentile(values, 50)
	stats.P95Ms = percentile(values, 95)
	stats.MaxMs = values[len(values)-1]
}

func deviceAttemptStats(row *contracts.DeviceRunStats, cells []CellResult) {
	var parts []*contracts.ReviewTiming
	var samples []int64
	var slowest string
	var longest int64
	known := false
	for _, cell := range cells {
		if cell.DeviceID != row.DeviceID || cell.Status == StatusQueued {
			continue
		}
		if cell.AITiming == nil {
			return // Old archives do not distinguish zero from unmeasured.
		}
		known = true
		parts = append(parts, cell.AITiming)
		if cell.AutomationMs != nil && (cell.Status == StatusPassed || cell.Status == StatusFailed || cell.Status == StatusUnverified) {
			ms := *cell.AutomationMs
			samples = append(samples, ms)
			if slowest == "" || ms > longest {
				longest, slowest = ms, cell.CaseID
			}
		}
	}
	if known {
		if ai, ok := combineReviewTimings(parts); ok {
			row.AiTiming = ai
		}
	}
	if len(samples) > 0 {
		sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
		row.AutomationStats = &contracts.AutomationStats{Count: int64(len(samples)), P50Ms: percentile(samples, 50),
			P95Ms: percentile(samples, 95), MaxMs: longest, SlowestCaseID: slowest}
	}
}

// TimingSummary reports end-to-end wall time separately from cumulative device
// automation work. Model timing keeps cumulative completed call duration and
// concurrent wall-clock occupancy distinct across devices.
func TimingSummary(record Record, devices []contracts.DeviceRunStats, now time.Time) *contracts.RunTimingSummary {
	start, err := time.Parse(time.RFC3339Nano, record.StartedAt)
	if err != nil || len(devices) == 0 || !Terminal(record.Status) {
		return nil
	}
	if record.FinishedAt != "" {
		now, err = time.Parse(time.RFC3339Nano, record.FinishedAt)
		if err != nil {
			return nil
		}
	}
	summary := &contracts.RunTimingSummary{WallMs: now.Sub(start).Round(time.Millisecond).Milliseconds()}
	intervals := make([]contracts.ReviewTimingInterval, 0)
	var failures, inFlight int64
	for _, device := range devices {
		if device.AiTiming == nil {
			return nil
		}
		deviceTiming, ok := summarizeReviewIntervals(device.AiTiming.Intervals, device.AiTiming.Failures, device.AiTiming.InFlight)
		if !ok {
			return nil
		}
		intervals = append(intervals, deviceTiming.Intervals...)
		failures += deviceTiming.Failures
		inFlight += deviceTiming.InFlight
		elapsed := device.BatchDurationMs
		if elapsed == 0 {
			elapsed = device.DurationMs
		}
		summary.AutomationMs += max(0, elapsed-deviceTiming.DurationMs)
	}
	aiTiming, ok := summarizeReviewIntervals(intervals, failures, inFlight)
	if !ok {
		return nil
	}
	summary.AiTiming = *aiTiming
	return summary
}
