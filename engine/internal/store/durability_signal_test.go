package store

import (
	"context"
	"errors"
	"sync"
	"testing"
)

func TestDurabilityDoneClosesOnceForConcurrentQuarantine(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	done := s.DurabilityDone()
	select {
	case <-done:
		t.Fatal("healthy store reports a durability failure")
	default:
	}
	for _, err := range []error{nil, ErrConflict, ErrEvidenceQuota, context.Canceled, context.DeadlineExceeded} {
		s.recordWriteError(err)
	}
	select {
	case <-done:
		t.Fatal("normal rejection fenced durable state")
	default:
	}
	var group sync.WaitGroup
	for i := 0; i < 64; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			s.QuarantineWrites()
			s.recordWriteError(errors.New("concurrent durable failure"))
		}()
	}
	group.Wait()
	select {
	case <-done:
	default:
		t.Fatal("quarantine did not notify blocked producers")
	}
	if s.DispatchError() == nil || done != s.DurabilityDone() {
		t.Fatal("durability state and stable notification disagree")
	}
}

func TestDurabilityDoneSignalsActualIndependentSQLFailure(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.DB.Exec(`CREATE TRIGGER fail_durability_signal BEFORE INSERT ON events WHEN NEW.kind='signal.failure' BEGIN SELECT RAISE(ABORT,'injected durable write failure'); END;`); err != nil {
		t.Fatal(err)
	}
	if err := s.Append(context.Background(), "w", "signal.failure", "test", nil); err == nil || s.DispatchError() == nil {
		t.Fatal("independent database failure was not fenced", err)
	}
	select {
	case <-s.DurabilityDone():
	default:
		t.Fatal("real SQL failure left blocked admission asleep")
	}
}
