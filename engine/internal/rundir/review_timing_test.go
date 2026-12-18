package rundir

import (
	"testing"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
)

func testTime(offsetMs int64) time.Time {
	return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(offsetMs) * time.Millisecond)
}

func testReview(startMs, durationMs int64, failed bool) reviewInterval {
	return reviewInterval{start: testTime(startMs), end: testTime(startMs + durationMs), failed: failed}
}

func testCell(caseID, deviceID string, startMs, durationMs int64, reviews ...reviewInterval) CellResult {
	row := CellResult{
		CaseID:    caseID,
		DeviceID:  deviceID,
		Status:    StatusPassed,
		StartedAt: testTime(startMs).UTC().Format(time.RFC3339Nano),
		AITiming:  reviewStats(reviews),
	}
	row.FinishedAt = testTime(startMs + durationMs).UTC().Format(time.RFC3339Nano)
	row.setDuration(time.Duration(durationMs) * time.Millisecond)
	return row
}

func TestReviewTimingIntervalUnion(t *testing.T) {
	tests := []struct {
		name          string
		reviews       []reviewInterval
		wantDuration  int64
		wantCumul     int64
		wantIntervals int
	}{
		{
			name:          "overlap",
			reviews:       []reviewInterval{testReview(0, 100, false), testReview(50, 100, false)},
			wantDuration:  150,
			wantCumul:     200,
			wantIntervals: 1,
		},
		{
			name:          "nested",
			reviews:       []reviewInterval{testReview(0, 100, false), testReview(20, 20, false)},
			wantDuration:  100,
			wantCumul:     120,
			wantIntervals: 1,
		},
		{
			name:          "adjacent",
			reviews:       []reviewInterval{testReview(0, 10, false), testReview(10, 5, false)},
			wantDuration:  15,
			wantCumul:     15,
			wantIntervals: 1,
		},
		{
			name:          "disjoint",
			reviews:       []reviewInterval{testReview(0, 10, false), testReview(20, 5, false)},
			wantDuration:  15,
			wantCumul:     15,
			wantIntervals: 2,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stats := reviewStats(tt.reviews)
			if stats.DurationMs != tt.wantDuration {
				t.Fatalf("durationMs = %d, want %d", stats.DurationMs, tt.wantDuration)
			}
			if stats.CumulativeMs != tt.wantCumul {
				t.Fatalf("cumulativeMs = %d, want %d", stats.CumulativeMs, tt.wantCumul)
			}
			if stats.Requests != int64(len(tt.reviews)) {
				t.Fatalf("requests = %d, want %d", stats.Requests, len(tt.reviews))
			}
			var spans []timingSpan
			for _, interval := range tt.reviews {
				spans = append(spans, timingSpan{start: interval.start, end: interval.end})
			}
			if got := len(unionTimingSpans(spans)); got != tt.wantIntervals {
				t.Fatalf("merged intervals = %d, want %d", got, tt.wantIntervals)
			}
		})
	}
}

func TestReviewTimingInvalidIntervals(t *testing.T) {
	invalid := []struct {
		name   string
		raw    []contracts.ReviewTimingInterval
		failed int64
	}{
		{name: "missing", raw: nil},
		{name: "bad timestamp", raw: []contracts.ReviewTimingInterval{{StartedAt: "not-a-time", DurationMs: 10}}},
		{name: "bad calendar date", raw: []contracts.ReviewTimingInterval{{StartedAt: "2026-02-30T00:00:00Z", DurationMs: 10}}},
		{name: "negative duration", raw: []contracts.ReviewTimingInterval{{StartedAt: "2026-01-01T00:00:00Z", DurationMs: -1}}},
		{name: "too many failures", raw: []contracts.ReviewTimingInterval{{StartedAt: "2026-01-01T00:00:00Z", DurationMs: 10}}, failed: 2},
	}
	for _, tt := range invalid {
		t.Run(tt.name, func(t *testing.T) {
			if stats, ok := summarizeReviewIntervals(tt.raw, tt.failed, 0); ok || stats != nil {
				t.Fatalf("got stats=%+v ok=%v, want rejected interval data", stats, ok)
			}
		})
	}

	cell := testCell("case", "device", 0, 100, testReview(10, 30, false))
	cell.AITiming = &contracts.ReviewTiming{
		Intervals: []contracts.ReviewTimingInterval{{StartedAt: "bad", DurationMs: 30}},
	}
	stats := DeviceStats([]string{"device"}, []CellResult{cell}, []CellResult{cell}, testTime(100))
	if stats[0].AiTiming != nil {
		t.Fatalf("invalid intervals produced AI timing: %+v", stats[0].AiTiming)
	}
	record := Record{
		RunID:      "run",
		Status:     StatusPassed,
		StartedAt:  testTime(0).UTC().Format(time.RFC3339Nano),
		FinishedAt: testTime(100).UTC().Format(time.RFC3339Nano),
	}
	invalidDevices := []contracts.DeviceRunStats{{
		DeviceID:   "device",
		DurationMs: 100,
		AiTiming:   cell.AITiming,
	}}
	if summary := TimingSummary(record, invalidDevices, testTime(100)); summary != nil {
		t.Fatalf("invalid intervals produced timing summary: %+v", summary)
	}
}

func TestCellAutomationUsesConcurrentUnion(t *testing.T) {
	cell := testCell("case", "device", 0, 1000, testReview(100, 100, false), testReview(150, 100, false))
	if cell.AITiming.DurationMs != 150 || cell.AITiming.CumulativeMs != 200 {
		t.Fatalf("AI timing = %+v, want duration=150 cumulative=200", cell.AITiming)
	}
	if cell.AutomationMs == nil || *cell.AutomationMs != 850 {
		t.Fatalf("automationMs = %v, want 850", cell.AutomationMs)
	}
}

func TestRunTimingKeepsConcurrentModelAndCumulativeWorkSeparate(t *testing.T) {
	record := Record{
		RunID:      "run",
		Status:     StatusPassed,
		StartedAt:  testTime(0).UTC().Format(time.RFC3339Nano),
		FinishedAt: testTime(3000).UTC().Format(time.RFC3339Nano),
	}
	cells := []CellResult{
		testCell("case-a", "device-a", 100, 1000, testReview(300, 400, false)),
		testCell("case-b", "device-b", 200, 1000, testReview(600, 500, false)),
	}
	devices := DeviceStats([]string{"device-a", "device-b"}, cells, cells, testTime(3000))
	devices[0].BatchDurationMs = 3000
	devices[1].BatchDurationMs = 2800

	summary := TimingSummary(record, devices, testTime(3000))
	if summary == nil {
		t.Fatal("expected timing summary")
	}
	if summary.WallMs != 3000 {
		t.Fatalf("wallMs = %d, want 3000", summary.WallMs)
	}
	if summary.AutomationMs != 4900 {
		t.Fatalf("automationMs = %d, want 4900 cumulative device work", summary.AutomationMs)
	}
	if summary.AiTiming.DurationMs != 800 {
		t.Fatalf("AI durationMs = %d, want 800 concurrent union", summary.AiTiming.DurationMs)
	}
	if summary.AiTiming.CumulativeMs != 900 {
		t.Fatalf("AI cumulativeMs = %d, want 900 cumulative calls", summary.AiTiming.CumulativeMs)
	}
	if summary.AiTiming.Requests != 2 || len(summary.AiTiming.Intervals) != 2 {
		t.Fatalf("AI timing = %+v, want 2 intervals", summary.AiTiming)
	}
}
