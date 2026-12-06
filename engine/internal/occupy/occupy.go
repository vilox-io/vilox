package occupy

import (
	"errors"
	"sync"
)

var ErrBusy = errors.New("DEVICE_BUSY")

// Kind is the class of a device hold. The table separates observation from
// control because watching a run's device is harmless while injecting input
// into it is not:
//
//   - Write holds are exclusive: case execution, preparation, recording and
//     manual operation. One write at a time, and no manual operation beside
//     an executing run — a mistimed tap must never reach a device mid-case.
//   - Read holds are observation: looking at the screen, one-off observe.
//     They coexist with the executing write hold and with each other. They
//     conflict only with operating and preparing writes, which change what
//     the screen means under the viewer.
type Kind int

const (
	// Execute is a run or preparation writing the device. Observation beside
	// it is fine; another writer or a manual operation is not.
	Execute Kind = iota
	// Operate is manual input or app management from Studio. It conflicts
	// with every other hold: a human poking the screen owns the device for
	// the gesture's duration.
	Operate
	// Observe is watching only: the live screen, a screenshot. It conflicts
	// with Operate (the screen is being driven) but never with Execute.
	Observe
)

// Table is the Engine's in-memory device ownership. It intentionally has no
// persistence: an Engine exit releases every device it owned.
type Table struct {
	mu     sync.Mutex
	owners map[string]*deviceHolds
}

type deviceHolds struct {
	writeOwner string
	writeKind  Kind
	reads      map[*hold]string
}

type hold struct {
	owner string
	kind  Kind
	read  bool
}

func New() *Table {
	return &Table{owners: map[string]*deviceHolds{}}
}

// Acquire takes a write hold of the given kind. It returns DEVICE_BUSY while
// any conflicting hold exists: another writer always conflicts, manual
// operation conflicts with everything, and execution or preparation conflicts
// with every other write. Observation reads never block a write — except an
// Operate write, which the observers would watch mid-gesture. The returned
// release is idempotent and only removes this acquisition.
func (t *Table) Acquire(deviceID, owner string, kind Kind) (func(), error) {
	if kind == Observe {
		return nil, errors.New("OCCUPY_KIND_INVALID")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	holds := t.owners[deviceID]
	if holds != nil {
		if holds.writeOwner != "" {
			return nil, ErrBusy
		}
		if kind == Operate && len(holds.reads) != 0 {
			return nil, ErrBusy
		}
	}
	if holds == nil {
		holds = &deviceHolds{reads: map[*hold]string{}}
		t.owners[deviceID] = holds
	}
	holds.writeOwner = owner
	holds.writeKind = kind
	var once sync.Once
	return func() {
		once.Do(func() {
			t.mu.Lock()
			defer t.mu.Unlock()
			current := t.owners[deviceID]
			if current != nil && current.writeOwner == owner && current.writeKind == kind {
				current.writeOwner = ""
				if len(current.reads) == 0 {
					delete(t.owners, deviceID)
				}
			}
		})
	}, nil
}

// AcquireRead takes an observation hold. It coexists with execution (watching
// a run's device is the point) and with other observers; it returns
// DEVICE_BUSY while the device is manually operated.
func (t *Table) AcquireRead(deviceID, owner string) (func(), error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	holds := t.owners[deviceID]
	if holds != nil && holds.writeOwner != "" && holds.writeKind == Operate {
		return nil, ErrBusy
	}
	if holds == nil {
		holds = &deviceHolds{reads: map[*hold]string{}}
		t.owners[deviceID] = holds
	}
	acquired := &hold{owner: owner, kind: Observe, read: true}
	holds.reads[acquired] = owner
	var once sync.Once
	return func() {
		once.Do(func() {
			t.mu.Lock()
			defer t.mu.Unlock()
			current := t.owners[deviceID]
			if current == nil {
				return
			}
			delete(current.reads, acquired)
			if len(current.reads) == 0 && current.writeOwner == "" {
				delete(t.owners, deviceID)
			}
		})
	}, nil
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
