package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"strconv"
	"sync"
	"time"
)

// Only producers copy bytes they currently own into this publisher. A timer
// never reads an active capture prefix. Pending and serialized buffers share
// the capture pool; accepted evidence publications drain before close returns.
type streamBatch struct {
	kind, direction string
	offset          int64
	body            *captureBuffer
	frames          []websocketFrame
	frameBuffers    []*captureBuffer
	frameBytes      int
}
type streamCapture struct {
	record   *flowCapture
	identity contracts.Flow
	mu       sync.Mutex
	pending  map[string]*streamBatch
	offsets  map[string]int64
	input    chan *streamBatch
	done     chan struct{}
	closed   bool
	failure  string
	sequence int64
}

const streamBatchMemory = 512

func newStreamCapture(record *flowCapture) *streamCapture {
	s := &streamCapture{record: record, identity: record.flow, pending: map[string]*streamBatch{}, offsets: map[string]int64{}, input: make(chan *streamBatch, contracts.NetworkStreamPendingBatches), done: make(chan struct{})}
	go s.run()
	return s
}
func (s *streamCapture) failLocked(reason string) {
	if s.failure == "" {
		s.failure = reason
	}
}
func (s *streamCapture) markFailure(reason string) { s.mu.Lock(); s.failLocked(reason); s.mu.Unlock() }
func (s *streamCapture) newBatch(kind, direction string, offset int64) *streamBatch {
	if !s.record.n.captureMemory.acquire(s.record.l.workspaceID, streamBatchMemory) {
		s.failLocked("capture_memory_budget_exhausted")
		return nil
	}
	return &streamBatch{kind: kind, direction: direction, offset: offset}
}
func (s *streamCapture) release(batch *streamBatch) {
	if batch.body != nil {
		batch.body.close()
	}
	for _, buffer := range batch.frameBuffers {
		buffer.close()
	}
	s.record.n.captureMemory.release(s.record.l.workspaceID, streamBatchMemory+len(batch.frames)*websocketFrameMemory)
}
func (s *streamCapture) enqueueLocked(key string) {
	batch := s.pending[key]
	if batch == nil {
		return
	}
	delete(s.pending, key)
	select {
	case s.input <- batch:
	default:
		s.failLocked("stream_queue_budget_exhausted")
		s.release(batch)
	}
}
func (s *streamCapture) body(direction string) func([]byte) {
	return func(data []byte) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.closed {
			return
		}
		offset := s.offsets[direction]
		s.offsets[direction] += int64(len(data))
		if s.failure != "" {
			return
		}
		if s.offsets[direction] > maxCapturedBody {
			s.failLocked("stream_body_budget_exhausted")
			return
		}
		for len(data) > 0 {
			batch := s.pending[direction]
			if batch == nil {
				batch = s.newBatch("body", direction, offset)
				if batch == nil {
					return
				}
				batch.body = &captureBuffer{pool: s.record.n.captureMemory, workspace: s.record.l.workspaceID}
				s.pending[direction] = batch
			}
			count := min(len(data), contracts.NetworkStreamChunkBytes-batch.body.Len())
			if !batch.body.append(data[:count]) {
				s.failLocked("capture_memory_budget_exhausted")
				return
			}
			data = data[count:]
			offset += int64(count)
			if batch.body.Len() == contracts.NetworkStreamChunkBytes {
				s.enqueueLocked(direction)
			}
		}
	}
}

// The complete-frame lease transfers exactly once from the pump to a batch.
func (s *streamCapture) frame(frame websocketFrame, payload *captureBuffer) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.failure != "" {
		payload.close()
		s.record.n.captureMemory.release(s.record.l.workspaceID, websocketFrameMemory)
		return false
	}
	key := "ws:" + frame.Direction
	batch := s.pending[key]
	if batch != nil && batch.frameBytes+payload.Len() > contracts.NetworkStreamChunkBytes {
		s.enqueueLocked(key)
		batch = nil
	}
	if batch == nil {
		batch = s.newBatch("websocket", frame.Direction, 0)
		if batch == nil {
			payload.close()
			s.record.n.captureMemory.release(s.record.l.workspaceID, websocketFrameMemory)
			return false
		}
		s.pending[key] = batch
	}
	frame.Payload = payload.Bytes()
	batch.frames = append(batch.frames, frame)
	batch.frameBuffers = append(batch.frameBuffers, payload)
	batch.frameBytes += payload.Len()
	if len(batch.frames) >= contracts.NetworkStreamBatchFrames || batch.frameBytes >= contracts.NetworkStreamChunkBytes {
		s.enqueueLocked(key)
	}
	return true
}
func (s *streamCapture) flush() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		for key := range s.pending {
			s.enqueueLocked(key)
		}
	}
}
func (s *streamCapture) close() error {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		for key := range s.pending {
			s.enqueueLocked(key)
		}
		close(s.input)
	}
	s.mu.Unlock()
	<-s.done
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failure != "" {
		return errors.New(s.failure)
	}
	return nil
}
func (s *streamCapture) run() {
	defer close(s.done)
	ticker := time.NewTicker(time.Duration(contracts.NetworkStreamFlushMs) * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case batch, ok := <-s.input:
			if !ok {
				s.publishGap()
				return
			}
			if err := s.publish(batch); err != nil {
				s.mu.Lock()
				reason := "stream_publication_failed"
				if err.Error() == "NETWORK_STREAM_OWNER_CHANGED" {
					reason = "stream_owner_changed"
				}
				if err.Error() == "NETWORK_STREAM_CHUNK_LIMIT" {
					reason = "stream_chunk_budget_exhausted"
				}
				if errors.Is(err, errRewriteMemory) {
					reason = "capture_memory_budget_exhausted"
				}
				if errors.Is(err, errRewriteSize) {
					reason = "stream_frame_encoding_budget_exhausted"
				}
				s.failLocked(reason)
				s.mu.Unlock()
			}
			s.release(batch)
			s.publishGap()
		case <-ticker.C:
			s.flush()
			s.publishGap()
		}
	}
}
func (s *streamCapture) publishGap() {
	s.mu.Lock()
	reason := s.failure
	s.mu.Unlock()
	if reason == "" {
		return
	}
	r := s.record
	r.commitGate.Lock()
	defer r.commitGate.Unlock()
	var flow contracts.Flow
	revision, err := r.n.DB.GetInWorkspace(context.Background(), "flow", s.identity.FlowID, r.l.workspaceID, &flow)
	if err != nil || flow.Truncated {
		return
	}
	flow.Truncated = true
	flow.Incomplete = true
	if flow.Error == "" {
		flow.Error = reason
	}
	if err = r.n.DB.Batch(context.Background(), []store.Doc{{Kind: "flow", ID: flow.FlowID, Workspace: r.l.workspaceID, Value: flow, Expected: &revision}}, "network.capture_gap", flow.FlowID, map[string]any{"reason": reason}); err != nil {
		r.binding.stop()
	}
}
func (s *streamCapture) publish(batch *streamBatch) error {
	r := s.record
	var body []byte
	scope := &rewriteScope{pool: r.n.captureMemory, workspace: r.l.workspaceID}
	defer scope.close()
	kind := "network_stream_body"
	if batch.kind == "websocket" {
		kind = "websocket_frames"
		// JSON/base64 output and encoder growth are charged before allocation.
		bound := 128 + len(batch.frames)*512 + (batch.frameBytes+2)/3*4
		encoded, err := scope.allocated(bound, func() ([]byte, error) {
			return json.Marshal(struct {
				Version   int              `json:"version"`
				Frames    []websocketFrame `json:"frames"`
				Truncated bool             `json:"truncated"`
			}{2, batch.frames, false})
		})
		if err != nil {
			return err
		}
		body = encoded.Bytes()
	} else {
		body = batch.body.Bytes()
	}
	r.commitGate.Lock()
	defer r.commitGate.Unlock()
	for attempt := 0; attempt < 3; attempt++ {
		err := s.commitBatch(batch, body, kind)
		if !errors.Is(err, store.ErrConflict) {
			return err
		}
	}
	return store.ErrConflict
}

// Retry only a proven transaction conflict: the failed stage published no
// evidence, and every retry rechecks the same immutable flow/binding owner.
func (s *streamCapture) commitBatch(batch *streamBatch, body []byte, kind string) error {
	r := s.record
	ctx := context.Background()
	var flow contracts.Flow
	flowRev, err := r.n.DB.GetInWorkspace(ctx, "flow", s.identity.FlowID, r.l.workspaceID, &flow)
	if err != nil {
		return err
	}
	var binding contracts.Binding
	bindingRev, err := r.n.DB.GetInWorkspace(ctx, "binding", flow.BindingID, r.l.workspaceID, &binding)
	if err != nil {
		return err
	}
	if binding.State != "active" && binding.State != "draining" && binding.State != "unresolved" {
		return errors.New("NETWORK_STREAM_OWNER_CHANGED")
	}
	if flow.SessionID != s.identity.SessionID || flow.BindingID != s.identity.BindingID || flow.DeviceID != s.identity.DeviceID || flow.Generation != s.identity.Generation || flow.Lifecycle != "open" || binding.SessionID != flow.SessionID || binding.DeviceID != flow.DeviceID || binding.Revision != flow.Generation || binding.OwnerID != r.binding.Info.OwnerID || binding.OwnerScope != r.binding.Info.OwnerScope {
		return errors.New("NETWORK_STREAM_OWNER_CHANGED")
	}
	if len(flow.StreamEvidenceRefs) >= contracts.MaxNetworkStreamChunks {
		return errors.New("NETWORK_STREAM_CHUNK_LIMIT")
	}
	chunk := contracts.NetworkStreamChunk{ChunkID: store.ID("stream"), FlowID: flow.FlowID, SessionID: flow.SessionID, BindingID: flow.BindingID, DeviceID: flow.DeviceID, At: store.Now(), Hash: privacy.Hash(body), Sequence: strconv.FormatInt(s.sequence+1, 10), Kind: batch.kind, Direction: batch.direction, Offset: strconv.FormatInt(batch.offset, 10), Size: strconv.Itoa(len(body))}
	if len(batch.frames) > 0 {
		chunk.FirstFrame = int64(batch.frames[0].Seq)
		chunk.LastFrame = int64(batch.frames[len(batch.frames)-1].Seq)
	}
	_, release, err := r.n.Evidence.PutStagePinned(ctx, r.l.workspaceID, []evidence.StageWrite{{Kind: kind, Body: body, Sensitive: true, Mask: "unmasked"}}, func(items []contracts.EvidenceItem, pc *privacy.Context) ([]store.Doc, []store.EventData, error) {
		chunk.EvidenceID = items[0].EvidenceID
		safe, redactErr := redactSnapshotFlows(pc, []contracts.Flow{flow})
		if redactErr != nil {
			return nil, nil, redactErr
		}
		flow = safe[0]
		flow.StreamEvidenceRefs = append(flow.StreamEvidenceRefs, chunk.EvidenceID)
		flow.StreamChunkCount = int64(len(flow.StreamEvidenceRefs))
		if err := contracts.Validate("NetworkStreamChunk", chunk); err != nil {
			return nil, nil, err
		}
		if err := contracts.Validate("Flow", flow); err != nil {
			return nil, nil, err
		}
		return []store.Doc{{Kind: "binding", ID: binding.BindingID, Workspace: r.l.workspaceID, Expected: &bindingRev, ReadOnly: true}, {Kind: "flow", ID: flow.FlowID, Workspace: r.l.workspaceID, Value: flow, Expected: &flowRev}, {Kind: "network_stream_chunk", ID: chunk.ChunkID, Workspace: r.l.workspaceID, Value: chunk, CreateOnly: true}}, []store.EventData{{Workspace: r.l.workspaceID, Kind: "network.stream_committed", Subject: flow.FlowID, Data: map[string]any{"chunkId": chunk.ChunkID, "sequence": chunk.Sequence}}}, nil
	})
	if err == nil {
		s.sequence++
		r.pins = append(r.pins, release)
	}
	return err
}
