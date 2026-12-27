package devicestream

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"
	"unicode/utf8"
)

const hexUpper = "0123456789ABCDEF"

// Device log archives are served as UTF-8 text. System services can emit raw
// binary inside a log record, which would make the whole file undecodable.
// Valid lines pass through without copying; invalid bytes become \xNN so the
// original byte values stay recoverable.
func sanitizeLogLine(line []byte) []byte {
	if utf8.Valid(line) {
		return line
	}
	out := make([]byte, 0, len(line)+16)
	for len(line) > 0 {
		r, width := utf8.DecodeRune(line)
		if r != utf8.RuneError || width != 1 {
			out = append(out, line[:width]...)
		} else {
			b := line[0]
			out = append(out, '\\', 'x', hexUpper[b>>4], hexUpper[b&0xF])
		}
		line = line[width:]
	}
	return out
}

type deviceLogStatus struct {
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
}

type attemptLog struct {
	path              string
	start, end        time.Time
	compressed        bool
	compressionFailed bool
	written           int64
	reason            string
}

// One process per device batch. logcat can deliver a burst after the
// originating attempt has ended. Route by timestamp and keep one open file.
type BatchLogSession struct {
	writeError              func(error)
	mu                      sync.Mutex
	cancel                  context.CancelFunc
	stdout                  io.ReadCloser
	done                    chan struct{}
	streamError             string
	hasOutput, hasTimestamp bool
	offset                  time.Duration
	attempts                []*attemptLog
}

func (l *Logs) StartBatch(ctx context.Context, deviceID string, writeError func(error)) *BatchLogSession {
	ctx, cancel := context.WithCancel(ctx)
	session := &BatchLogSession{cancel: cancel, writeError: writeError}
	if err := l.startLogReader(ctx, deviceID, session); err != nil {
		session.streamError = "DEVICE_LOG_STREAM_START_FAILED"
		if err.Error() == "DEVICE_LOGS_UNSUPPORTED" {
			session.streamError = err.Error()
		}
	}
	return session
}

func (l *Logs) startLogReader(ctx context.Context, deviceID string, session *BatchLogSession) error {
	device, err := l.resolve(ctx, deviceID)
	if err != nil {
		return err
	}
	cmd, err := l.command(ctx, device, "")
	if err != nil {
		return err
	}
	session.offset, err = l.logClockOffset(ctx, device.Platform, device.DebugTarget)
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		stdout.Close()
		return err
	}
	session.stdout = stdout
	session.done = make(chan struct{})
	go session.read(ctx, cmd, device.Platform)
	return nil
}

func (s *BatchLogSession) now() time.Time {
	return time.Now().UTC().Add(s.offset)
}

func (s *BatchLogSession) owner(stamp time.Time) *attemptLog {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.attempts) - 1; i >= 0; i-- {
		a := s.attempts[i]
		if stamp.Before(a.start) {
			continue
		}
		if a.end.IsZero() || stamp.Before(a.end) {
			return a
		}
		break
	}
	return nil
}

func (s *BatchLogSession) read(ctx context.Context, cmd *exec.Cmd, platform string) {
	defer close(s.done)
	scanner := bufio.NewScanner(s.stdout)
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	var current *attemptLog
	var file *os.File
	var late []byte
	flushLate := func() error {
		if len(late) == 0 {
			return nil
		}
		err := appendMember(file, late)
		late = late[:0]
		return err
	}
	closeFile := func(final bool) {
		if file == nil {
			return
		}
		err := errors.Join(flushLate(), file.Close())
		file = nil
		if err != nil {
			s.writeError(err)
			if current.reason == "" {
				current.reason = "DEVICE_LOG_CLOSE_FAILED"
			}
			return
		}
		s.mu.Lock()
		finished := !current.end.IsZero()
		s.mu.Unlock()
		if final || finished {
			s.compact(current)
		}
	}
	var stamp time.Time
	for scanner.Scan() {
		s.hasOutput = true
		line := scanner.Text()
		if platform == "ios" {
			if len(line) >= 23 {
				if at, err := time.ParseInLocation("2006-01-02 15:04:05.000", line[:23], time.Local); err == nil {
					stamp = at
				}
			}
		} else if at, ok := deviceLogTime(line, s.now()); ok {
			stamp = at
		}
		// Continuation lines inherit the timestamp of the preceding record.
		if stamp.IsZero() {
			continue
		}
		s.hasTimestamp = true
		owner := s.owner(stamp)
		if owner != current {
			closeFile(false)
			current = owner
			if current != nil && current.reason == "" {
				var err error
				if current.compressed {
					file, err = os.OpenFile(current.path+".gz", os.O_WRONLY|os.O_APPEND, 0600)
				} else {
					file, err = os.OpenFile(current.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
				}
				if err != nil {
					s.writeError(err)
					current.reason = "DEVICE_LOG_OPEN_FAILED"
				}
			}
		}
		if file != nil {
			record := append(sanitizeLogLine(scanner.Bytes()), '\n')
			var err error
			if current.compressed {
				late = append(late, record...)
				if len(late) >= logCompressionThreshold {
					err = flushLate()
				}
			} else {
				var n int
				n, err = file.Write(record)
				current.written += int64(n)
			}
			if err != nil {
				s.writeError(err)
				current.reason = "DEVICE_LOG_WRITE_FAILED"
				slog.Warn("write device log", "error", err)
				closeFile(false)
			}
		}
	}
	closeFile(true)
	if ctx.Err() == nil {
		s.mu.Lock()
		s.streamError = "DEVICE_LOG_STREAM_EXITED"
		if scanner.Err() != nil {
			s.streamError = "DEVICE_LOG_READ_FAILED"
		}
		if len(s.attempts) > 0 {
			last := s.attempts[len(s.attempts)-1]
			if last.end.IsZero() && last.reason == "" {
				last.reason = s.streamError
			}
		}
		s.mu.Unlock()
	}
	s.cancel()
	_ = cmd.Wait()
}

func (s *BatchLogSession) BeginAttempt(path string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.attempts) > 0 && s.attempts[len(s.attempts)-1].end.IsZero() {
		return errors.New("DEVICE_LOG_ATTEMPT_ACTIVE")
	}
	s.attempts = append(s.attempts, &attemptLog{path: path, start: s.now(), reason: s.streamError})
	return nil
}

func (s *BatchLogSession) FinishAttempt(path string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.attempts) == 0 || s.attempts[len(s.attempts)-1].path != path {
		return errors.New("DEVICE_LOG_ATTEMPT_NOT_OPEN")
	}
	s.attempts[len(s.attempts)-1].end = s.now()
	return nil
}

func (s *BatchLogSession) compact(a *attemptLog) {
	if a.compressed || a.compressionFailed || a.written < logCompressionThreshold || a.reason != "" {
		return
	}
	if err := compressLog(a.path); err != nil {
		a.compressionFailed = true
		s.writeError(err)
		slog.Warn("compress device log", "error", err)
		return
	}
	a.compressed = true
}

func (s *BatchLogSession) archive(a *attemptLog) (deviceLogStatus, error) {
	result := deviceLogStatus{Status: "recorded", Reason: a.reason}
	switch {
	case a.reason == "DEVICE_LOGS_UNSUPPORTED":
		result.Status = "unsupported"
	case a.reason != "":
		result.Status = "failed"
	case a.written == 0:
		result.Status = "empty"
		switch {
		case !s.hasOutput:
			result.Reason = "DEVICE_LOG_STREAM_NO_OUTPUT"
		case !s.hasTimestamp:
			result.Reason = "DEVICE_LOG_TIMESTAMP_MISSING"
		default:
			result.Reason = "DEVICE_LOG_NO_RECORDS_IN_WINDOW"
		}
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return result, err
	}
	return result, os.WriteFile(filepath.Join(filepath.Dir(a.path), "device-log-status.json"), append(raw, '\n'), 0600)
}

// Close drains late records and returns the log paths whose evidence is incomplete.
func (s *BatchLogSession) Close() map[string]bool {
	s.cancel()
	if s.done != nil {
		// launchd_sim can retain the pipe writer even after simctl exits.
		_ = s.stdout.Close()
		<-s.done
	}
	incomplete := make(map[string]bool)
	for _, a := range s.attempts {
		status, err := s.archive(a)
		if err != nil {
			s.writeError(err)
			slog.Warn("archive device log status", "error", err)
		}
		if err != nil || status.Status == "failed" {
			incomplete[a.path] = true
		}
	}
	return incomplete
}
