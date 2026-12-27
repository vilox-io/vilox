package netplane

// Charge stored bytes, including base64 expansion, decoded unary messages
// and both sides of a response rewrite.
func (f *Flow) retainedBytes() int {
	size := len(f.RequestBody) + len(f.ResponseBody) + len(f.OriginalResponseBody)
	size += cap(f.requestUnary)
	size += len(f.URL) + len(f.Method) + len(f.RuleID) + len(f.RequestBodySHA256)
	size += len(f.FlowID) + len(f.Protocol) + len(f.Error) + len(f.DecodeError) + len(f.At)
	for _, headers := range []map[string]string{f.RequestHeaders, f.ResponseHeaders, f.ResponseTrailers} {
		for key, value := range headers {
			size += len(key) + len(value)
		}
	}
	return size
}

func (m *captureMemory) retainFlow(workspace string, flow *Flow) {
	size := flow.retainedBytes()
	if !m.makeRoom(workspace, size) {
		return
	}
	state := m.capture.workspaces[workspace]
	if len(state.flows[flow.DeviceID]) == captureFlowLimit {
		state.evictFlow(flow.DeviceID)
	}
	state.flows[flow.DeviceID] = append(state.flows[flow.DeviceID], flow)
	state.flowsByID[flow.FlowID] = flow
	state.flowBytes += size
}

// Called under capture.mu. Active rewrites and evictable details share one
// budget. Reclaim cached entries before rejecting a new rewrite allocation.
func (m *captureMemory) makeRoom(workspace string, size int) bool {
	available := m.workspaceLimit - m.workspaces[workspace]
	if size < 0 || size > m.globalLimit-m.used || size > available {
		return false
	}
	state := m.capture.workspaces[workspace]
	for state != nil && state.flowBytes+size > available {
		state.evictOldest()
	}
	for {
		total := m.used + size
		var largest *captureWorkspace
		for _, workspace := range m.capture.workspaces {
			total += workspace.flowBytes
			if largest == nil || workspace.flowBytes > largest.flowBytes {
				largest = workspace
			}
		}
		if total <= m.globalLimit {
			return true
		}
		largest.evictOldest()
	}
}

func (s *captureWorkspace) evictOldest() {
	var oldest *Flow
	for _, queue := range s.flows {
		if len(queue) > 0 && (oldest == nil || queue[0].Seq < oldest.Seq) {
			oldest = queue[0]
		}
	}
	s.evictFlow(oldest.DeviceID)
}

func (s *captureWorkspace) evictFlow(device string) {
	queue := s.flows[device]
	delete(s.flowsByID, queue[0].FlowID)
	s.flowBytes -= queue[0].retainedBytes()
	queue[0] = nil
	s.flows[device] = queue[1:]
}

// The pool bounds live retained capture buffers across all listeners. Network
// forwarding never waits for memory and never borrows another workspace's cap.
type captureMemory struct {
	capture                     *capturePlane
	globalLimit, workspaceLimit int
	used                        int
	workspaces                  map[string]int
}

func newCaptureMemory(capture *capturePlane, global, workspace int) *captureMemory {
	return &captureMemory{capture: capture, globalLimit: global, workspaceLimit: workspace, workspaces: map[string]int{}}
}

func (m *captureMemory) acquire(workspace string, size int) bool {
	m.capture.mu.Lock()
	defer m.capture.mu.Unlock()
	if !m.makeRoom(workspace, size) {
		return false
	}
	m.used += size
	m.workspaces[workspace] += size
	return true
}

func (m *captureMemory) release(workspace string, size int) {
	m.capture.mu.Lock()
	defer m.capture.mu.Unlock()
	m.used -= size
	m.workspaces[workspace] -= size
	if m.workspaces[workspace] == 0 {
		delete(m.workspaces, workspace)
	}
}

// Unlike bytes.Buffer, capacity growth is explicit and both the old and new
// allocation remain charged while copying. Bytes returns the retained slice.
type captureBuffer struct {
	pool      *captureMemory
	workspace string
	data      []byte
}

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

func (b *captureBuffer) close() {
	b.pool.release(b.workspace, cap(b.data))
	b.data = nil
}
