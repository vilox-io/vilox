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
	TimingPrepare     = "prepare"
	TimingProxy       = "proxy"
	TimingLaunch      = "launch"
	TimingObservation = "observation"
	TimingScreenshot  = "screenshot"
	TimingTree        = "tree"
	TimingCleanup     = "cleanup"
	TimingBatch       = "batch"
)

const timingsFile = "timings.json"

func validTimingPhase(phase string) bool {
	switch phase {
	case TimingPrepare, TimingProxy, TimingLaunch, TimingObservation, TimingScreenshot, TimingTree, TimingCleanup, TimingBatch:
		return true
	}
	return false
}

// RecordTiming adds one measured interval to the device's in-memory phase
// total. The total is persisted by the next existing result.json write, never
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
			return
		}
	}
	r.timings = append(r.timings, contracts.DeviceTiming{DeviceID: deviceID, Phase: phase, DurationMs: durationMs})
}

// ReadTimings reads one archived run's per-device phase totals without
// opening the execution record. Missing means the run predates timing
// collection; it is not reported as zero-duration work.
func ReadTimings(workspaceRoot, runID string) ([]contracts.DeviceTiming, error) {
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

func DecodeTimings(raw []byte) ([]contracts.DeviceTiming, error) {
	var timings []contracts.DeviceTiming
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&timings); err != nil {
		return nil, errors.New("RUN_TIMINGS_INVALID")
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, errors.New("RUN_TIMINGS_INVALID")
	}
	for _, timing := range timings {
		if timing.DeviceID == "" || !validTimingPhase(timing.Phase) || timing.DurationMs < 0 {
			return nil, errors.New("RUN_TIMINGS_INVALID")
		}
	}
	return timings, nil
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

func sortTimings(timings []contracts.DeviceTiming) {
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
	r.timings = append(r.timings, contracts.DeviceTiming{
		DeviceID: deviceID, Phase: TimingBatch,
		DurationMs: time.Since(batch.started).Round(time.Millisecond).Milliseconds(),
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
			stages = append(stages, timing)
		} else if row := rows[timing.DeviceID]; row != nil {
			row.BatchDurationMs += timing.DurationMs
		}
	}
	for id, batch := range r.batchByDevice {
		if row := rows[id]; row != nil {
			row.BatchStartedAt = batch.started.UTC().Format(time.RFC3339Nano)
			row.BatchPhase = batch.phase
			row.BatchDurationMs = time.Since(batch.started).Round(time.Millisecond).Milliseconds()
		}
	}
	return stages
}
