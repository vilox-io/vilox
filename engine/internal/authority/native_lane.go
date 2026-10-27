package authority

import (
	"context"
	"dev.vilox/engine/internal/executiontrace"
)

// State changes and native work have separate lifetimes. A device has one
// native UI executor, shared by captures, readiness reads and inputs. Stop and
// reconciliation must still reach its control transport during blocked UI work.
type deviceLane struct {
	state  deviceLock
	native chan struct{}
}

// The state lane supports both opportunistic background facts and cancellable
// foreground publication. It remains the single lock for device ownership.
type deviceLock struct{ token chan struct{} }

func (m *deviceLock) Lock() { m.token <- struct{}{} }
func (m *deviceLock) TryLock() bool {
	select {
	case m.token <- struct{}{}:
		return true
	default:
		return false
	}
}
func (m *deviceLock) LockContext(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case m.token <- struct{}{}:
		if err := ctx.Err(); err != nil {
			m.Unlock()
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (m *deviceLock) Unlock() {
	select {
	case <-m.token:
	default:
		panic("unlock of unlocked device state")
	}
}

func (a *Authority) nativeTurn(ctx context.Context, device string) (func(), error) {
	defer executiontrace.Stage(executiontrace.Bind(ctx, "", device), "native.queue")()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	lane := a.deviceLane(device).native
	select {
	case lane <- struct{}{}:
		if err := ctx.Err(); err != nil {
			<-lane
			return nil, err
		}
		return func() { <-lane }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
