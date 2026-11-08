package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/errs"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"strconv"
	"sync"
	"time"
)

// Only producers copy bytes they currently own into this publisher. A timer
// never reads an active capture prefix. Pending and serialized buffers share
// the capture pool. A full memory queue spills to a private file, preserving
// producer order without waiting for evidence publication. Accepted batches
// drain through the same publisher before close returns.
type streamBatch struct {
	kind, direction string
	offset          int64
	body            *captureBuffer
	frames          []websocketFrame
	frameBuffers    []*captureBuffer
	frameBytes      int
	firstFrame      int64
	lastFrame       int64
	spoolOffset     int64
	spoolSize       int
	spoolHash       string
	next            *streamBatch
}
type streamCapture struct {
	record   *flowCapture
	identity contracts.Flow
	mu       sync.Mutex
	pending  map[string]*streamBatch
	offsets  map[string]int64
	input    chan *streamBatch
	wake     chan struct{}
	done     chan struct{}
	spool    streamSpool
	spooled  *streamBatch
	last     *streamBatch
	batches  int
	closed   bool
	failure  string
	sequence int64
}

const streamBatchMemory = 512

func newStreamCapture(record *flowCapture) *streamCapture {
	s := &streamCapture{record: record, identity: record.flow, pending: map[string]*streamBatch{}, offsets: map[string]int64{}, input: make(chan *streamBatch, contracts.NetworkStreamPendingBatches), wake: make(chan struct{}, 1), done: make(chan struct{})}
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
	// This is the existing publication quota, applied before retaining a queue
	// descriptor. Disk overflow does not introduce an unbounded metadata queue.
	if s.batches >= contracts.MaxNetworkStreamChunks {
		s.failLocked("stream_chunk_budget_exhausted")
		return nil
	}
	if !s.record.n.captureMemory.acquire(s.record.l.workspaceID, streamBatchMemory) {
		s.failLocked("capture_memory_budget_exhausted")
		return nil
	}
	s.batches++
	return &streamBatch{kind: kind, direction: direction, offset: offset}
}
func (s *streamCapture) releasePayload(batch *streamBatch) {
	if batch.body != nil {
		batch.body.close()
		batch.body = nil
	}
	for _, buffer := range batch.frameBuffers {
		buffer.close()
	}
	s.record.n.captureMemory.release(s.record.l.workspaceID, len(batch.frames)*websocketFrameMemory)
	batch.frames = nil
	batch.frameBuffers = nil
}
func (s *streamCapture) release(batch *streamBatch) {
	s.releasePayload(batch)
	s.record.n.captureMemory.release(s.record.l.workspaceID, streamBatchMemory)
}
func (s *streamCapture) signalLocked() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}
func (s *streamCapture) enqueueLocked(key string) {
	batch := s.pending[key]
	if batch == nil {
		return
	}
	delete(s.pending, key)
	// A newer in-memory batch cannot overtake an older disk batch. Only the
	// worker removes overflow descriptors, under this same producer lock.
	if s.spooled == nil {
		select {
		case s.input <- batch:
			s.signalLocked()
			return
		default:
		}
	}
	if err := s.spoolBatchLocked(batch); err != nil {
		s.failLocked(streamFailureReason(err))
		s.release(batch)
		return
	}
	if s.last == nil {
		s.spooled = batch
	} else {
		s.last.next = batch
	}
	s.last = batch
	s.signalLocked()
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
				if s.failure != "" {
					return
				}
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
		if s.failure != "" {
			payload.close()
			s.record.n.captureMemory.release(s.record.l.workspaceID, websocketFrameMemory)
			return false
		}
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
	if len(batch.frames) == 0 {
		batch.firstFrame = int64(frame.Seq)
	}
	batch.lastFrame = int64(frame.Seq)
	batch.frames = append(batch.frames, frame)
	batch.frameBuffers = append(batch.frameBuffers, payload)
	batch.frameBytes += payload.Len()
	if len(batch.frames) >= contracts.NetworkStreamBatchFrames || batch.frameBytes >= contracts.NetworkStreamChunkBytes {
		s.enqueueLocked(key)
	}
	return s.failure == ""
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
		s.signalLocked()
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
		case <-ticker.C:
			s.flush()
			s.publishGap()
		default:
		}
		batch, closed := s.nextBatch()
		if batch != nil {
			if err := s.publish(batch); err != nil {
				s.markFailure(streamFailureReason(err))
			}
			s.release(batch)
			s.publishGap()
			continue
		}
		if closed {
			if err := s.spool.close(); err != nil {
				s.markFailure("stream_spool_close_failed")
			}
			s.publishGap()
			return
		}
		select {
		case <-s.wake:
		case <-ticker.C:
			s.flush()
			s.publishGap()
		}
	}
}

func (s *streamCapture) nextBatch() (*streamBatch, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case batch := <-s.input:
		if batch != nil {
			return batch, false
		}
	default:
	}
	batch := s.spooled
	if batch != nil {
		s.spooled = batch.next
		batch.next = nil
		if s.spooled == nil {
			s.last = nil
		}
		return batch, false
	}
	return nil, s.closed
}

func streamFailureReason(err error) string {
	switch {
	case errs.HasCode(err, "NETWORK_STREAM_OWNER_CHANGED"):
		return "stream_owner_changed"
	case errs.HasCode(err, "NETWORK_STREAM_CHUNK_LIMIT"):
		return "stream_chunk_budget_exhausted"
	case errors.Is(err, errRewriteMemory):
		return "capture_memory_budget_exhausted"
	case errors.Is(err, errRewriteSize):
		return "stream_frame_encoding_budget_exhausted"
	case errors.Is(err, errStreamSpoolWrite):
		return "stream_spool_write_failed"
	case errors.Is(err, errStreamSpoolRead):
		return "stream_spool_read_failed"
	case errors.Is(err, errStreamSpoolIntegrity):
		return "stream_spool_integrity_failed"
	default:
		return "stream_publication_failed"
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
	scope := &rewriteScope{pool: r.n.captureMemory, workspace: r.l.workspaceID}
	defer scope.close()
	var body []byte
	var err error
	if batch.spoolHash != "" {
		body, err = s.spool.read(batch, scope)
	} else {
		body, err = batch.encoded(scope)
	}
	if err != nil {
		return err
	}
	kind := "network_stream_body"
	if batch.kind == "websocket" {
		kind = "websocket_frames"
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

func (batch *streamBatch) encoded(scope *rewriteScope) ([]byte, error) {
	if batch.kind == "websocket" {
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
			return nil, err
		}
		return encoded.Bytes(), nil
	}
	return batch.body.Bytes(), nil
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
	chunk := contracts.NetworkStreamChunk{ChunkID: store.ID("stream"), FlowID: flow.FlowID, SessionID: flow.SessionID, BindingID: flow.BindingID, DeviceID: flow.DeviceID, At: store.Now(), Hash: digest.Hash(body), Sequence: strconv.FormatInt(s.sequence+1, 10), Kind: batch.kind, Direction: batch.direction, Offset: strconv.FormatInt(batch.offset, 10), Size: strconv.Itoa(len(body))}
	chunk.FirstFrame = batch.firstFrame
	chunk.LastFrame = batch.lastFrame
	_, release, err := r.n.Evidence.PutStagePinned(ctx, r.l.workspaceID, []evidence.StageWrite{{Kind: kind, Body: body}}, func(items []contracts.EvidenceItem) ([]store.Doc, []store.EventData, error) {
		chunk.EvidenceID = items[0].EvidenceID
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
