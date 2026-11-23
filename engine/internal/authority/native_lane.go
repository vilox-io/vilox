package authority

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/executiontrace"
)

// State changes and native work have separate lifetimes. A device has one
// native UI executor, shared by captures, readiness reads and inputs. Stop and
// reconciliation must still reach its control transport during blocked UI work.
type deviceLane struct {
	state  deviceLock
	native chan struct{}
	// Guarded by state. A read may reopen only the fence it established.
	stopVersion uint64
	readOpening *readSessionOpening
	// Guarded by state. Counts Stop calls between beginStopLocked and their
	// return. Idle preparation retirement must not race an in-flight Stop: it
	// would clear PreparationID while the Stop still drains that session. This
	// is deliberately memory-only; a crashed Stop leaves no permanent gate.
	stopsInFlight int
	// Guarded by the native token. A failed drain cannot admit another input.
	readDrain *contracts.Device
}

type readSessionOpening struct {
	from contracts.Device
	to   string
	done chan struct{}
	err  error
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
	owner := a.deviceLane(device)
	lane := owner.native
	select {
	case lane <- struct{}{}:
		if err := ctx.Err(); err != nil {
			<-lane
			return nil, err
		}
		if owner.readDrain != nil {
			var closed contracts.ResourceClosure
			_, err := a.Store.Get(ctx, "closure", sessionResourceID(device, owner.readDrain.SessionID), &closed)
			if err != nil || !nativeSessionClosed(closed, device, owner.readDrain.SessionID) {
				<-lane
				return nil, errors.Join(errors.New("NATIVE_READ_NOT_DRAINED"), err)
			}
			owner.readDrain = nil
		}
		return func() { <-lane }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
