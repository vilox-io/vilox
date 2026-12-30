package authority

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	DefaultFailureReplayWindowSeconds = 12
	MinFailureReplayWindowSeconds     = 3
	MaxFailureReplayWindowSeconds     = 60
	replayMaxBufferBytes              = 32 << 20
)

// NormalizeFailureReplayWindowSeconds clamps a configured replay window to the
// supported [3, 60] range, defaulting to 12 seconds when unset or non-positive.
func NormalizeFailureReplayWindowSeconds(seconds int) int {
	if seconds <= 0 {
		return DefaultFailureReplayWindowSeconds
	}
	if seconds < MinFailureReplayWindowSeconds {
		return MinFailureReplayWindowSeconds
	}
	if seconds > MaxFailureReplayWindowSeconds {
		return MaxFailureReplayWindowSeconds
	}
	return seconds
}

// ReplayMetadata is persisted alongside replay.mp4 in replay.json so Studio can
// map step timestamps into the video timeline.
type ReplayMetadata struct {
	StartedAt     string `json:"startedAt"`
	EndedAt       string `json:"endedAt"`
	DurationMs    int64  `json:"durationMs"`
	Frames        int    `json:"frames"`
	Width         int    `json:"width"`
	Height        int    `json:"height"`
	WindowSeconds int    `json:"windowSeconds"`
}

type replayGOP struct {
	width   int
	height  int
	sps     []byte
	pps     []byte
	samples []mp4H264Sample
	bytes   int
}

// ReplayRecorder buffers a rolling H.264 GOP window for one device batch and
// writes a zero-transcode Fast-Start MP4 when an attempt fails.
type ReplayRecorder struct {
	media         *Media
	source        *screenSource
	windowSeconds int
	window        time.Duration

	mu        sync.Mutex
	closed    bool
	width     int
	height    int
	sps       []byte
	pps       []byte
	gops      []*replayGOP
	totalSize int
}

// StartBatchReplay attaches a rolling H.264 replay buffer to a live H.264
// device. JPEG-only devices return nil so no stream is opened for them.
func (m *Media) StartBatchReplay(ctx context.Context, deviceID string, windowSeconds int) (*ReplayRecorder, error) {
	if m == nil || m.Authority == nil {
		return nil, nil
	}
	device, err := m.Authority.LiveDevice(ctx, deviceID)
	if err != nil {
		return nil, err
	}
	if !m.usesH264(device) {
		return nil, nil
	}
	if device.Platform == "android" && m.ScrcpyArtifact == "" {
		return nil, nil
	}
	seconds := NormalizeFailureReplayWindowSeconds(windowSeconds)
	return m.attachReplay(ctx, device, seconds)
}

func (r *ReplayRecorder) onConfig(width, height int, sps, pps []byte) {
	if len(sps) < 4 || len(pps) == 0 || width <= 0 || height <= 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	r.width = width
	r.height = height
	r.sps = append([]byte(nil), sps...)
	r.pps = append([]byte(nil), pps...)
}

func (r *ReplayRecorder) onSessionReset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	r.width = 0
	r.height = 0
	r.sps = nil
	r.pps = nil
	r.gops = nil
	r.totalSize = 0
}

func (r *ReplayRecorder) onFrame(header screenHeader, annexB []byte, now time.Time) {
	if header.Codec != "h264" || header.Config || header.Session {
		return
	}
	if sps, pps := extractRawParameterSets(annexB); sps != nil || pps != nil {
		r.mu.Lock()
		if !r.closed {
			if header.Width > 0 && header.Height > 0 {
				r.width = header.Width
				r.height = header.Height
			}
			if sps != nil {
				r.sps = sps
			}
			if pps != nil {
				r.pps = pps
			}
		}
		r.mu.Unlock()
	}

	avcc := annexBToAVCC(annexB)
	if len(avcc) == 0 {
		return
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || len(r.sps) < 4 || len(r.pps) == 0 || r.width <= 0 || r.height <= 0 {
		return
	}

	sample := mp4H264Sample{
		avcc:       avcc,
		capturedAt: now,
		key:        header.Key,
	}

	if header.Key {
		gop := &replayGOP{
			width:   r.width,
			height:  r.height,
			sps:     r.sps,
			pps:     r.pps,
			samples: []mp4H264Sample{sample},
			bytes:   len(avcc),
		}
		r.gops = append(r.gops, gop)
		r.totalSize += len(avcc)
	} else {
		if len(r.gops) == 0 {
			return
		}
		current := r.gops[len(r.gops)-1]
		if current.width != r.width || current.height != r.height {
			return
		}
		current.samples = append(current.samples, sample)
		current.bytes += len(avcc)
		r.totalSize += len(avcc)
	}
	r.evictLocked(now)
}

func (r *ReplayRecorder) evictLocked(now time.Time) {
	cutoff := now.Add(-r.window)
	// Always keep at least the latest GOP, and keep the GOP that spans cutoff
	// so every saved window starts cleanly on a keyframe.
	for len(r.gops) > 1 {
		if r.totalSize > replayMaxBufferBytes {
			r.totalSize -= r.gops[0].bytes
			r.gops = r.gops[1:]
			continue
		}
		next := r.gops[1]
		if len(next.samples) > 0 && !next.samples[0].capturedAt.After(cutoff) {
			r.totalSize -= r.gops[0].bytes
			r.gops = r.gops[1:]
			continue
		}
		break
	}
}

// SaveFailure writes the rolling H.264 buffer bounded by [max(since, now-window), now]
// to mp4Path and writes timing metadata to metaPath. Returns (false, nil) when no
// decodable H.264 keyframes were captured in this window.
func (r *ReplayRecorder) SaveFailure(since time.Time, mp4Path, metaPath string) (bool, error) {
	if r == nil {
		return false, nil
	}
	now := time.Now()
	cutoff := now.Add(-r.window)
	if !since.IsZero() && since.After(cutoff) {
		cutoff = since
	}

	r.mu.Lock()
	if len(r.gops) == 0 {
		r.mu.Unlock()
		return false, nil
	}
	// Use the resolution and parameter sets of the final GOP so the resulting
	// single-track MP4 never mixes incompatible dimensions after a rotation.
	tail := r.gops[len(r.gops)-1]
	width, height := tail.width, tail.height
	sps := append([]byte(nil), tail.sps...)
	pps := append([]byte(nil), tail.pps...)

	// Walk backwards from tail while dimensions and parameter sets match.
	compatibleStart := len(r.gops) - 1
	for compatibleStart > 0 {
		prev := r.gops[compatibleStart-1]
		if prev.width != width || prev.height != height ||
			!bytes.Equal(prev.sps, sps) || !bytes.Equal(prev.pps, pps) {
			break
		}
		compatibleStart--
	}
	eligible := r.gops[compatibleStart:]

	// Find the first GOP whose last frame is at or after cutoff.
	startIdx := len(eligible) - 1
	for i := len(eligible) - 1; i >= 0; i-- {
		samples := eligible[i].samples
		if len(samples) == 0 {
			continue
		}
		if samples[len(samples)-1].capturedAt.Before(cutoff) {
			break
		}
		startIdx = i
		if !samples[0].capturedAt.After(cutoff) {
			break
		}
	}

	var samples []mp4H264Sample
	for _, gop := range eligible[startIdx:] {
		samples = append(samples, gop.samples...)
	}
	windowSeconds := r.windowSeconds
	r.mu.Unlock()

	if len(samples) == 0 {
		return false, nil
	}
	if !since.IsZero() && samples[len(samples)-1].capturedAt.Before(since) {
		return false, nil
	}

	mp4Bytes, duration, err := muxH264MP4(width, height, sps, pps, samples)
	if err != nil {
		return false, err
	}
	if err := writeAtomicFile(mp4Path, mp4Bytes); err != nil {
		return false, err
	}

	startedAt := samples[0].capturedAt.UTC()
	endedAt := samples[len(samples)-1].capturedAt.UTC()
	meta := ReplayMetadata{
		StartedAt:     startedAt.Format(time.RFC3339Nano),
		EndedAt:       endedAt.Format(time.RFC3339Nano),
		DurationMs:    duration.Milliseconds(),
		Frames:        len(samples),
		Width:         width,
		Height:        height,
		WindowSeconds: windowSeconds,
	}
	metaBytes, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return false, err
	}
	if err := writeAtomicFile(metaPath, metaBytes); err != nil {
		return false, err
	}
	return true, nil
}

// Close detaches this replay recorder from the device's shared screen source.
func (r *ReplayRecorder) Close() {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.closed = true
	r.gops = nil
	r.totalSize = 0
	r.mu.Unlock()
	r.media.detachReplay(r)
}

func writeAtomicFile(dst string, data []byte) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".replay-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}
