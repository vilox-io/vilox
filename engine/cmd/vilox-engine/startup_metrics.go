package main

import (
	"context"
	"log/slog"
	"time"
)

// Startup metrics describe local phases, without copying state paths, document
// bodies or errors (which may contain credentials) into the startup log.
type startupMetrics struct {
	logger  *slog.Logger
	now     func() time.Time
	started time.Time
	ready   bool
}

func newStartupMetrics(logger *slog.Logger, now func() time.Time) *startupMetrics {
	return &startupMetrics{logger: logger, now: now, started: now()}
}

func (s *startupMetrics) begin(phase string) func(error) {
	started := s.now()
	return func(err error) { s.record(phase, started, err == nil) }
}

func (s *startupMetrics) run(ctx context.Context, phase string, f func(context.Context) error) error {
	finish := s.begin(phase)
	err := f(ctx)
	finish(err)
	return err
}

func (s *startupMetrics) becameReady() {
	s.ready = true
	s.record("ready", s.started, true)
}

func (s *startupMetrics) finish(err error) {
	if !s.ready {
		s.record("startup", s.started, err == nil)
	}
}

func (s *startupMetrics) record(phase string, started time.Time, success bool) {
	now := s.now()
	s.logger.Info("Engine startup phase", "phase", phase, "success", success,
		"elapsedMs", float64(now.Sub(started))/float64(time.Millisecond),
		"totalMs", float64(now.Sub(s.started))/float64(time.Millisecond))
}
