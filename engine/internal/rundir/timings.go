package rundir

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
)

const (
	TimingPrepare        = "prepare"
	TimingProxy          = "proxy"
	TimingLaunch         = "launch"
	TimingObservation    = "observation"
	TimingScreenshot     = "screenshot"
	TimingTree           = "tree"
	TimingScreenRead     = "screenRead"
	TimingScreenEncode   = "screenEncode"
	TimingResponseRead   = "responseRead"
	TimingResponseDecode = "responseDecode"
	TimingArchiveImage   = "archiveImage"
	TimingCleanup        = "cleanup"
	TimingBatch          = "batch"
)

const timingsFile = "timings.json"

// timingFileRow keeps the existing cumulative device timing fields and adds
// individual samples for phases whose distributions are part of acceptance.
type timingFileRow struct {
	contracts.DeviceTiming
	SamplesMs []int64 `json:"samplesMs,omitempty"`
}

func validTimingPhase(phase string) bool {
	switch phase {
	case TimingPrepare, TimingProxy, TimingLaunch, TimingObservation, TimingScreenshot, TimingTree, TimingScreenRead, TimingScreenEncode, TimingResponseRead, TimingResponseDecode, TimingArchiveImage, TimingCleanup, TimingBatch:
		return true
	}
	return false
}

func collectTimingSamples(phase string) bool {
	return phase != TimingBatch && validTimingPhase(phase)
}

// RecordTiming adds one measured interval to the device's in-memory phase
// total and optionally retains the interval for distribution analysis. The
// archive is written by the next existing result.json write, never
// synchronously on the measurement path.
func (r *Run) RecordTiming(deviceID, phase string, durationMs int64) {
	if r == nil || deviceID == "" || !validTimingPhase(phase) {
		return
	}
	if durationMs < 0 {
		durationMs = 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.timings {
		if r.timings[i].DeviceID == deviceID && r.timings[i].Phase == phase {
			r.timings[i].DurationMs += durationMs
			if collectTimingSamples(phase) {
				r.timings[i].SamplesMs = append(r.timings[i].SamplesMs, durationMs)
			}
			return
		}
	}
	row := timingFileRow{
		DeviceTiming: contracts.DeviceTiming{DeviceID: deviceID, Phase: phase, DurationMs: durationMs},
	}
	if collectTimingSamples(phase) {
		row.SamplesMs = []int64{durationMs}
	}
	r.timings = append(r.timings, row)
}

// ReadTimings reads one archived run's per-device phase totals and optional
// samples without opening the execution record. Missing means the run predates
// timing collection; it is not reported as zero-duration work.
func ReadTimings(workspaceRoot, runID string) ([]timingFileRow, error) {
	if err := validRunID(runID); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(filepath.Join(workspaceRoot, "runs", runID, timingsFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return DecodeTimings(raw)
}

func DecodeTimings(raw []byte) ([]timingFileRow, error) {
	var rows []timingFileRow
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&rows); err != nil {
		return nil, errors.New("RUN_TIMINGS_INVALID")
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, errors.New("RUN_TIMINGS_INVALID")
	}
	for _, row := range rows {
		if row.DeviceID == "" || !validTimingPhase(row.Phase) || row.DurationMs < 0 {
			return nil, errors.New("RUN_TIMINGS_INVALID")
		}
	}
	return rows, nil
}

func (r *Run) writeTimingsLocked() error {
	if len(r.timings) == 0 {
		return nil
	}
	raw, err := json.MarshalIndent(r.timings, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(r.dir, timingsFile), append(raw, '\n'))
}

func sortTimings(timings []timingFileRow) {
	sort.Slice(timings, func(i, j int) bool {
		if timings[i].DeviceID == timings[j].DeviceID {
			return timings[i].Phase < timings[j].Phase
		}
		return timings[i].DeviceID < timings[j].DeviceID
	})
}

// DeviceStats aggregates matrix-cell counts per device and the execution wall
// clock across all raw attempts. Counts use aggregate matrix cells, so each
// planned case-and-device slot counts once; the interval spans every actual
// attempt, so a retry's earlier start is included. Queued cells that never
// started contribute no start, no finish and no duration.
func DeviceStats(devices []string, matrix, cells []CellResult, now time.Time) []contracts.DeviceRunStats {
	ids := devices
	if len(ids) == 0 {
		seen := map[string]bool{}
		for _, cell := range matrix {
			if !seen[cell.DeviceID] {
				seen[cell.DeviceID] = true
				ids = append(ids, cell.DeviceID)
			}
		}
	}
	stats := make([]contracts.DeviceRunStats, 0, len(ids))
	for _, deviceID := range ids {
		row := contracts.DeviceRunStats{DeviceID: deviceID}
		deviceAttemptStats(&row, cells)
		for _, cell := range matrix {
			if cell.DeviceID != deviceID {
				continue
			}
			row.Total++
			switch cell.Status {
			case StatusPassed:
				row.Passed++
			case StatusFailed:
				row.Failed++
			case StatusUnverified:
				row.Unverified++
			case StatusRunning:
				row.Running++
			case StatusQueued:
				row.Queued++
			case StatusUnstable:
				row.Unstable++
			case StatusBlocked:
				row.Blocked++
			case StatusInterrupted:
				row.Interrupted++
			case StatusSkipped:
				row.Skipped++
			case StatusCancelled:
				row.Cancelled++
			}
			if cell.Status != StatusQueued && cell.Status != StatusRunning {
				row.Finished++
			}
		}

		var firstStart, lastEnd time.Time
		running := false
		for _, cell := range cells {
			if cell.DeviceID != deviceID || cell.Status == StatusQueued {
				continue
			}
			start, err := time.Parse(time.RFC3339Nano, cell.StartedAt)
			if err != nil {
				continue
			}
			if firstStart.IsZero() || start.Before(firstStart) {
				firstStart = start
			}
			if cell.Status == StatusRunning {
				running = true
				continue
			}
			end, err := time.Parse(time.RFC3339Nano, cell.FinishedAt)
			if err != nil {
				continue
			}
			if end.After(lastEnd) {
				lastEnd = end
			}
		}
		if !firstStart.IsZero() {
			row.StartedAt = firstStart.UTC().Format(time.RFC3339Nano)
			end := lastEnd
			if running {
				end = now
			} else if !lastEnd.IsZero() {
				row.FinishedAt = lastEnd.UTC().Format(time.RFC3339Nano)
			}
			if !end.IsZero() && !end.Before(firstStart) {
				row.DurationMs = end.Sub(firstStart).Round(time.Millisecond).Milliseconds()
			}
		}
		stats = append(stats, row)
	}
	return stats
}

// AdvanceDeviceBatch starts the clock after queueing and stops it after cleanup.
// Publish the terminal measurement and retire the live clock under the same lock.
func (r *Run) AdvanceDeviceBatch(deviceID, phase string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if phase == PhasePreparing {
		if r.batchByDevice == nil {
			r.batchByDevice = make(map[string]*deviceBatch)
		}
		r.batchByDevice[deviceID] = &deviceBatch{started: time.Now(), phase: phase}
		return
	}
	batch := r.batchByDevice[deviceID]
	if batch == nil {
		return
	}
	if phase != "" {
		batch.phase = phase
		return
	}
	delete(r.batchByDevice, deviceID)
	r.timings = append(r.timings, timingFileRow{
		DeviceTiming: contracts.DeviceTiming{
			DeviceID: deviceID, Phase: TimingBatch,
			DurationMs: time.Since(batch.started).Round(time.Millisecond).Milliseconds(),
		},
	})
}

// TimingSnapshot returns stage totals and attaches batch clocks to the matching
// device rows. A batch spans multiple stages, so it is excluded from the bars.
func (r *Run) TimingSnapshot(stats []contracts.DeviceRunStats) []contracts.DeviceTiming {
	r.mu.Lock()
	defer r.mu.Unlock()
	rows := make(map[string]*contracts.DeviceRunStats, len(stats))
	for i := range stats {
		rows[stats[i].DeviceID] = &stats[i]
	}
	stages := make([]contracts.DeviceTiming, 0, len(r.timings))
	for _, timing := range r.timings {
		if timing.Phase != TimingBatch {
			stage := timing.DeviceTiming
			if len(timing.SamplesMs) > 0 {
				samples := append([]int64(nil), timing.SamplesMs...)
				sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
				stage.Distribution = map[string]any{"count": len(samples), "p50Ms": percentile(samples, 50),
					"p95Ms": percentile(samples, 95), "maxMs": samples[len(samples)-1]}
			}
			stages = append(stages, stage)
		} else if row := rows[timing.DeviceID]; row != nil {
			row.BatchDurationMs += timing.DurationMs
		}
	}
	for id, batch := range r.batchByDevice {
		if row := rows[id]; row != nil {
			row.BatchStartedAt = batch.started.UTC().Format(time.RFC3339Nano)
			row.BatchPhase = batch.phase
			row.BatchDurationMs += time.Since(batch.started).Round(time.Millisecond).Milliseconds()
		}
	}
	return stages
}
