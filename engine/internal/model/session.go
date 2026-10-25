package model

import (
	"sync"
	"time"
)

// Session records calls and duration for runtime diagnostics.
type Session struct {
	mu         sync.Mutex
	Started    time.Time
	Calls      int
	DurationMs int64
}

func (s *Session) beginCall() time.Time {
	s.mu.Lock()
	s.Calls++
	s.mu.Unlock()
	return time.Now()
}

func (s *Session) recordDuration(duration time.Duration) {
	s.mu.Lock()
	s.DurationMs += duration.Milliseconds()
	s.mu.Unlock()
}
