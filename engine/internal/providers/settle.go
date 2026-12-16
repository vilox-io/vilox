package providers

import (
	"context"
	"github.com/vilox-io/vilox/engine/internal/errs"
	"time"
)

func observationConflict(err error) bool {
	return errs.HasCode(err, "NATIVE_OBSERVATION_CAPTURE_CHANGED") || errs.HasCode(err, "NATIVE_OBSERVATION_BUSY")
}

// ObserveSettleWindow bounds how long a bare observe digests torn frames before
// it reads a stable one. A bare observe has no caller-supplied deadline, unlike
// wait/check. The window matches the magnitude of platform cold-start window
// churn (the splash transition that produces torn frames), not an arbitrary
// retry budget.
const ObserveSettleWindow = 3 * time.Second

// SettleObservationConflict discards a torn frame while the existing polling
// deadline remains. Other observation failures stay final.
func SettleObservationConflict(ctx context.Context, deadline time.Time, err error) error {
	if !observationConflict(err) {
		return err
	}
	if time.Now().After(deadline) {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(100 * time.Millisecond):
		return nil
	}
}
