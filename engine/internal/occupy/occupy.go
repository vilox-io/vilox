package occupy

import (
	"errors"
	"sync"
)

var ErrBusy = errors.New("DEVICE_BUSY")

// Table is the Engine's in-memory device ownership. It intentionally has no
// persistence: an Engine exit releases every device it owned.
type Table struct {
	mu     sync.Mutex
	owners map[string]*entry
}

type entry struct {
	owner string
}

func New() *Table {
	return &Table{owners: map[string]*entry{}}
}

// Acquire returns DEVICE_BUSY while another owner holds the device. The
// returned release is idempotent and only removes this acquisition.
func (t *Table) Acquire(deviceID, owner string) (func(), error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, busy := t.owners[deviceID]; busy {
		return nil, ErrBusy
	}
	held := &entry{owner: owner}
	t.owners[deviceID] = held
	var once sync.Once
	return func() {
		once.Do(func() {
			t.mu.Lock()
			defer t.mu.Unlock()
			if t.owners[deviceID] == held {
				delete(t.owners, deviceID)
			}
		})
	}, nil
}

func (t *Table) Owner(deviceID string) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if held := t.owners[deviceID]; held != nil {
		return held.owner
	}
	return ""
}

func (t *Table) Snapshot() map[string]string {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make(map[string]string, len(t.owners))
	for deviceID, held := range t.owners {
		out[deviceID] = held.owner
	}
	return out
}
