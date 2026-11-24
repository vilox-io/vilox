package netplane

import "sync"

// The pool bounds live retained capture buffers across all listeners. Network
// forwarding never waits for memory and never borrows another workspace's cap.
type captureMemory struct {
	mu                          sync.Mutex
	globalLimit, workspaceLimit int
	used                        int
	workspaces                  map[string]int
}

func newCaptureMemory(global, workspace int) *captureMemory {
	return &captureMemory{globalLimit: global, workspaceLimit: workspace, workspaces: map[string]int{}}
}

func (m *captureMemory) acquire(workspace string, size int) bool {
	return m.acquireWithHeadroom(workspace, size, 0)
}

func (m *captureMemory) acquireWithHeadroom(workspace string, size, headroom int) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if size < 0 || size > m.globalLimit-m.used-headroom || size > m.workspaceLimit-m.workspaces[workspace]-headroom {
		return false
	}
	m.used += size
	m.workspaces[workspace] += size
	return true
}

func (m *captureMemory) release(workspace string, size int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.used -= size
	m.workspaces[workspace] -= size
	if m.workspaces[workspace] == 0 {
		delete(m.workspaces, workspace)
	}
}

func (m *captureMemory) available(workspace string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return min(m.globalLimit-m.used, m.workspaceLimit-m.workspaces[workspace])
}

// Unlike bytes.Buffer, capacity growth is explicit and both the old and new
// allocation remain charged while copying. Bytes returns the retained slice.
type captureBuffer struct {
	pool      *captureMemory
	workspace string
	data      []byte
}

func (b *captureBuffer) Len() int      { return len(b.data) }
func (b *captureBuffer) Bytes() []byte { return b.data }

func (b *captureBuffer) reserve(capacity int) bool {
	if capacity <= cap(b.data) {
		return true
	}
	if !b.pool.acquire(b.workspace, capacity) {
		return false
	}
	next := make([]byte, len(b.data), capacity)
	copy(next, b.data)
	b.pool.release(b.workspace, cap(b.data))
	b.data = next
	return true
}

func (b *captureBuffer) append(data []byte) bool {
	required := len(b.data) + len(data)
	if required > cap(b.data) {
		capacity := max(required, min(maxCapturedBody, cap(b.data)*2))
		if !b.reserve(capacity) {
			return false
		}
	}
	b.data = append(b.data, data...)
	return true
}

func (b *captureBuffer) close() {
	b.pool.release(b.workspace, cap(b.data))
	b.data = nil
}
