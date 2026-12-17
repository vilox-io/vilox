package rundir

import (
	"sort"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
)

// Review describes the provider work within one step. A valid negative
// verdict is a successful request and a failed assertion.
type Review struct {
	HTTPStatus int              `json:"httpStatus,omitempty"`
	StartedAt  string           `json:"startedAt"`
	DurationMs int64            `json:"durationMs"`
	Failed     bool             `json:"failed"`
	ModelCalls []map[string]any `json:"modelCalls,omitempty"`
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

// Concurrent review calls have independent latency samples, but only their
// union is subtracted from an attempt. The caller holds the run lock.
func reviewStats(intervals []reviewInterval) *contracts.ReviewTiming {
	stats := &contracts.ReviewTiming{}
	if len(intervals) == 0 {
		return stats
	}
	sort.Slice(intervals, func(i, j int) bool { return intervals[i].start.Before(intervals[j].start) })
	var elapsed time.Duration
	var until time.Time
	for _, interval := range intervals {
		stats.Requests++
		if interval.failed {
			stats.Failures++
		}
		stats.SamplesMs = append(stats.SamplesMs, interval.end.Sub(interval.start).Milliseconds())
		if interval.end.After(until) {
			start := interval.start
			if until.After(start) {
				start = until
			}
			elapsed += interval.end.Sub(start)
			until = interval.end
		}
	}
	stats.DurationMs = elapsed.Milliseconds()
	percentiles(stats)
	return stats
}

func addReviewStats(stats *contracts.ReviewTiming, other *contracts.ReviewTiming) {
	stats.DurationMs += other.DurationMs
	stats.Requests += other.Requests
	stats.Failures += other.Failures
	stats.InFlight += other.InFlight
	stats.SamplesMs = append(stats.SamplesMs, other.SamplesMs...)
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
	var ai contracts.ReviewTiming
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
		addReviewStats(&ai, cell.AITiming)
		if cell.AutomationMs != nil && (cell.Status == StatusPassed || cell.Status == StatusFailed || cell.Status == StatusUnverified) {
			ms := *cell.AutomationMs
			samples = append(samples, ms)
			if slowest == "" || ms > longest {
				longest, slowest = ms, cell.CaseID
			}
		}
	}
	if known {
		percentiles(&ai)
		row.AiTiming = &ai
	}
	if len(samples) > 0 {
		sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
		row.AutomationStats = &contracts.AutomationStats{Count: int64(len(samples)), P50Ms: percentile(samples, 50),
			P95Ms: percentile(samples, 95), MaxMs: longest, SlowestCaseID: slowest}
	}
}

// TimingSummary reports wall time separately from additive device work.
// A device's batch includes preparation and cleanup when those were measured.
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
	for _, device := range devices {
		if device.AiTiming == nil {
			return nil
		}
		addReviewStats(&summary.AiTiming, device.AiTiming)
		elapsed := device.BatchDurationMs
		if elapsed == 0 {
			elapsed = device.DurationMs
		}
		summary.AutomationMs += max(0, elapsed-device.AiTiming.DurationMs)
	}
	percentiles(&summary.AiTiming)
	return summary
}
