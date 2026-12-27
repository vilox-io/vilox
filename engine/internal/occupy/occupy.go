package occupy

import (
	"errors"
	"sync"

	"github.com/vilox-io/vilox-device/lock"
)

var ErrBusy = lock.ErrBusy

// Kind is the class of a device hold. The table separates observation from
// control because watching a run's device is harmless while injecting input
// into it is not:
//
//   - Write holds are exclusive: case execution, preparation, recording and
//     manual operation. One write at a time, and no manual operation beside
//     an executing run — a mistimed tap must never reach a device mid-case.
//   - Live media streams are watching only: scrcpy/JPEG frames do not consume
//     the executor's native UI observation slot, so they take no occupancy hold.
//   - Native UI observation reads are the executor /observe endpoint. They
//     serialize with execution and with each other because the device-side
//     executor exposes one UI observation slot.
type Kind int

const (
	// Execute is a run or preparation writing the device. Live media beside
	// it is fine; another writer or a manual operation is not.
	Execute Kind = iota
	// Operate is manual input or app management from Studio. It conflicts
	// with every other hold: a human poking the screen owns the device for
	// the gesture's duration.
	Operate
	// NativeObserve is a device-executor UI observation. It is read-only but
	// exclusive with other native reads and all writes.
	NativeObserve
)

// Table is the Engine's in-memory device ownership. It intentionally has no
// persistence: an Engine exit releases every device it owned.
type Table struct {
	mu     sync.Mutex
	owners map[string]*deviceHolds
}

type deviceHolds struct {
	writeOwner    string
	writeKind     Kind
	writeOwnerID  string
	writeCaseID   string
	writeCasePath string
	finish        func()
	finishOwner   string
}

// WriteOwner is the structured identity of the write hold exposed in device
// inventory. Owner remains the internal hold token; Run, CasePath and
// CaseID are facts when the holder is a run cell, empty otherwise.
type WriteOwner struct {
	Owner    string
	Run      string
	CasePath string
	CaseID   string
}

func New() *Table {
	return &Table{owners: map[string]*deviceHolds{}}
}

// Native UI observation and all writers use the same exclusive slot. A read
// leaves writeOwner empty so it never appears as a run in device.list.
func (t *Table) acquire(deviceID, owner string, kind Kind, finish func()) (func(), error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if held := t.owners[deviceID]; held != nil {
		if finish != nil && held.finish == nil {
			held.finish = finish
			held.finishOwner = owner
			return nil, nil
		}
		return nil, ErrBusy
	}
	lease, err := lock.Acquire(deviceID)
	if err != nil {
		return nil, err
	}
	held := &deviceHolds{writeOwner: owner, writeKind: kind}
	t.owners[deviceID] = held
	return sync.OnceFunc(func() {
		t.mu.Lock()
		if cleanup := held.finish; cleanup != nil {
			*held = deviceHolds{writeOwner: held.finishOwner, writeKind: Operate}
			t.mu.Unlock()
			cleanup()
			t.mu.Lock()
		}
		defer t.mu.Unlock()
		delete(t.owners, deviceID)
		lease.Close()
	}), nil
}

func (t *Table) Acquire(deviceID, owner string, kind Kind) (func(), error) {
	if kind == NativeObserve {
		return nil, errors.New("OCCUPY_KIND_INVALID")
	}
	return t.acquire(deviceID, owner, kind, nil)
}

func (t *Table) AcquireNativeRead(deviceID string) (func(), error) {
	return t.acquire(deviceID, "", NativeObserve, nil)
}

// A page can disconnect in the middle of a local action. Transfer its
// teardown to the end of that action without waiting under capture locks or
// dropping the cross-process lease. A foreign hold still returns ErrBusy.
func (t *Table) AcquireCleanup(deviceID, owner string, finish func()) (func(), error) {
	return t.acquire(deviceID, owner, Operate, finish)
}

// DescribeWrite annotates the current write hold without taking a new hold.
// The annotation is in-memory-only and deliberately overwritten by the next
// acquisition; there is no cross-process ownership proof to persist.
func (t *Table) DescribeWrite(deviceID, owner, ownerID, casePath, caseID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	holds := t.owners[deviceID]
	if holds == nil || holds.writeOwner != owner {
		return
	}
	holds.writeOwnerID = ownerID
	holds.writeCasePath = casePath
	holds.writeCaseID = caseID
}

// WriteOwner returns the structured writer metadata for device.list.
func (t *Table) WriteOwner(deviceID string) WriteOwner {
	t.mu.Lock()
	defer t.mu.Unlock()
	holds := t.owners[deviceID]
	if holds == nil || holds.writeOwner == "" {
		return WriteOwner{}
	}
	return WriteOwner{Owner: holds.writeOwner, Run: holds.writeOwnerID, CasePath: holds.writeCasePath, CaseID: holds.writeCaseID}
}

// WriteOwners is the structured write holds of every device, for the
// device.list projection. Reads are intentionally absent.
func (t *Table) WriteOwners() map[string]WriteOwner {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := map[string]WriteOwner{}
	for deviceID, holds := range t.owners {
		if holds.writeOwner != "" {
			out[deviceID] = WriteOwner{Owner: holds.writeOwner, Run: holds.writeOwnerID, CasePath: holds.writeCasePath, CaseID: holds.writeCaseID}
		}
	}
	return out
}

// Owner is the writer holding the device, or the empty string. Observation
// holds never answer here: a watched device is not an occupied one.
func (t *Table) Owner(deviceID string) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if holds := t.owners[deviceID]; holds != nil {
		return holds.writeOwner
	}
	return ""
}

// WriteKind is the kind of the writer holding the device, valid only when
// Owner is non-empty.
func (t *Table) WriteKind(deviceID string) (Kind, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if holds := t.owners[deviceID]; holds != nil && holds.writeOwner != "" {
		return holds.writeKind, true
	}
	return Execute, false
}

// Snapshot is the write holds of every device, for the device.list
// projection. Reads are intentionally absent.
func (t *Table) Snapshot() map[string]string {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := map[string]string{}
	for deviceID, holds := range t.owners {
		if holds.writeOwner != "" {
			out[deviceID] = holds.writeOwner
		}
	}
	return out
}

// Held reports whether any hold — write or read — exists on the device. The
// update loop uses it as its idle fact: a device session of any shape defers
// a handover.
func (t *Table) Held() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.owners) != 0
}
