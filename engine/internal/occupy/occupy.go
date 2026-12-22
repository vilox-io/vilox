package occupy

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"

	"github.com/vilox-io/vilox/engine/internal/localipc"
)

var ErrBusy = errors.New("DEVICE_BUSY")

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
	// Execute is a run or preparation writing the device. Observation beside
	// it is fine; another writer or a manual operation is not.
	Execute Kind = iota
	// Operate is manual input or app management from Studio. It conflicts
	// with every other hold: a human poking the screen owns the device for
	// the gesture's duration.
	Operate
	// NativeObserve is a device-executor UI observation. It is read-only but
	// mutually exclusive with Execute because both consume the same device-side
	// UI slot.
	NativeObserve
)

// Table is the Engine's in-memory device ownership. It intentionally has no
// persistence: an Engine exit releases every device it owned.
type Table struct {
	mu     sync.Mutex
	owners map[string]*deviceHolds
}

type deviceHolds struct {
	lock          *os.File
	writeOwner    string
	writeKind     Kind
	writeOwnerID  string
	writeCaseID   string
	writeCasePath string
	nativeReads   map[*hold]string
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

type hold struct {
	owner string
	kind  Kind
	read  bool
}

func New() *Table {
	return &Table{owners: map[string]*deviceHolds{}}
}

// All Engines for this OS user share the same physical executors, including
// Engines started with a private state directory or a different TMPDIR.
// Hold the descriptor until the last local operation releases the device.
// Leave the inode in place so concurrent openers always lock the same file.
func (t *Table) acquireDevice(deviceID string) (*deviceHolds, error) {
	if held := t.owners[deviceID]; held != nil {
		return held, nil
	}
	dir := filepath.Join("/tmp", fmt.Sprintf("dev.vilox.devices-%d", os.Getuid()))
	if err := localipc.SecureDir(dir); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, fmt.Sprintf("%x.lock", sha256.Sum256([]byte(deviceID))))
	lock, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrBusy
		}
		return nil, err
	}
	held := &deviceHolds{lock: lock, nativeReads: make(map[*hold]string)}
	t.owners[deviceID] = held
	return held, nil
}

func (t *Table) releaseIdle(deviceID string, held *deviceHolds) {
	if held.writeOwner == "" && len(held.nativeReads) == 0 {
		delete(t.owners, deviceID)
		held.lock.Close()
	}
}

// Acquire takes a write hold of the given kind. It returns DEVICE_BUSY while
// any conflicting hold exists: another writer always conflicts, and execution
// or preparation conflicts with an in-flight native UI read. Live media
// streaming does not participate in occupancy because it does not consume the
// executor UI slot. The returned release is idempotent and only removes this
// acquisition.
func (t *Table) Acquire(deviceID, owner string, kind Kind) (func(), error) {
	if kind == NativeObserve {
		return nil, errors.New("OCCUPY_KIND_INVALID")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	holds, err := t.acquireDevice(deviceID)
	if err != nil {
		return nil, err
	}
	if holds.writeOwner != "" || (kind == Execute && len(holds.nativeReads) != 0) {
		return nil, ErrBusy
	}
	holds.writeOwner = owner
	holds.writeKind = kind
	holds.writeOwnerID = ""
	holds.writeCaseID = ""
	holds.writeCasePath = ""
	var once sync.Once
	return func() {
		once.Do(func() {
			t.mu.Lock()
			defer t.mu.Unlock()
			current := t.owners[deviceID]
			if current != nil && current.writeOwner == owner && current.writeKind == kind {
				current.writeOwner = ""
				current.writeOwnerID = ""
				current.writeCaseID = ""
				current.writeCasePath = ""
				t.releaseIdle(deviceID, current)
			}
		})
	}, nil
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

// AcquireNativeRead takes the device executor UI observation slot. It never
// waits: an executing run or another native observation makes this call fail
// immediately, and execution cannot start while this read is in flight.
func (t *Table) AcquireNativeRead(deviceID, owner string) (func(), error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	holds, err := t.acquireDevice(deviceID)
	if err != nil {
		return nil, err
	}
	if holds.writeOwner != "" || len(holds.nativeReads) != 0 {
		return nil, ErrBusy
	}
	acquired := &hold{owner: owner, kind: NativeObserve, read: true}
	holds.nativeReads[acquired] = owner
	var once sync.Once
	return func() {
		once.Do(func() {
			t.mu.Lock()
			defer t.mu.Unlock()
			current := t.owners[deviceID]
			if current == nil {
				return
			}
			delete(current.nativeReads, acquired)
			t.releaseIdle(deviceID, current)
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
