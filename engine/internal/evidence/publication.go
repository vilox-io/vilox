package evidence

import (
	bytecopy "bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"errors"
	"maps"
	"sync"
	"time"
)

// StageBuilder is trusted, host-authored construction only. It must not perform
// IO, mutate external state, or run author/model callbacks. It receives future
// immutable identities; none is available until the returned real receipt.
type StageBuilder func([]contracts.EvidenceItem) ([]store.Doc, []store.EventData, error)

// ErrPublicationCapacity is bounded overload, not a durability failure.
var ErrPublicationCapacity = errors.New("EVIDENCE_PUBLISH_CAPACITY")

type StageWrite struct {
	Kind string
	Body []byte
}
type publicationWrite struct {
	StageWrite
	capture        *Capture
	derivedCapture *captureProof
}

// PutStagePinned atomically publishes its evidence, capture provenance and trusted
// parent documents/events. Build/workspace/quota conflicts publish no part of that
// stage. File/database failures fence future admissions. After acceptance the
// caller waits for actual preparation/commit completion: cancellation cannot
// drop a live producer or turn an uncertain commit into success. A commit that
// already started may return its proven success despite caller cancellation.
// The successful, idempotent release owns every stage evidence pin.
func (s *Store) PutStagePinned(ctx context.Context, workspace string, writes []StageWrite, build StageBuilder) ([]contracts.EvidenceItem, func(), error) {
	revision, err := s.workspaceRevision(ctx, workspace)
	if err != nil {
		return nil, nil, err
	}
	requests := make([]publicationWrite, len(writes))
	for i, w := range writes {
		requests[i] = publicationWrite{StageWrite: w}
	}
	return s.publisher.publish(ctx, s, workspace, requests, revision, true, build)
}

// Close rejects new admissions and waits for every accepted producer/commit.
// A cancelled Close returns unresolved; it never closes the DB or fabricates
// success for jobs still using files, quota reservations or capture buffers.
func (s *Store) Close(ctx context.Context) error { return s.publisher.Close(ctx) }

func (p *publisher) Drained() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

type preparedEvidence struct {
	item  contracts.EvidenceItem
	proof *captureProof
	data  []byte
}
type publicationJob struct {
	owner                   *Store
	workspace               string
	writes                  []publicationWrite
	revision                int64
	pinned                  bool
	build                   StageBuilder
	initialFlow             *store.InitialNetworkFlow
	initialBytes            int64
	metadataOnly            bool
	resultFlowStart         *store.NetworkFlowStartReceipt
	recordingBoundary       *store.NetworkRecordingBoundary
	resultRecordingBoundary *store.NetworkRecordingBoundaryReceipt
	ctx                     context.Context
	bytes                   int64
	slots                   int
	done                    chan struct{}
	prepared                []preparedEvidence
	commit                  store.EvidenceCommit
	reserved                int
	result                  []contracts.EvidenceItem
	release                 func()
	err                     error
}
type publisher struct {
	db              *store.Store
	mu              sync.Mutex
	closed          bool
	fatal           error
	active          int
	waiting         int
	bytes           int64
	workspaceBytes  map[string]int64
	capacityChanged chan struct{}
	input           chan *publicationJob
	ready           chan *publicationJob
	done            chan struct{}
	workers         sync.WaitGroup
}

func newPublisher(db *store.Store) *publisher {
	p := &publisher{db: db, workspaceBytes: map[string]int64{}, capacityChanged: make(chan struct{}), input: make(chan *publicationJob, contracts.MaxEvidencePublishJobs), ready: make(chan *publicationJob, contracts.MaxEvidencePublishJobs), done: make(chan struct{})}
	for i := 0; i < contracts.EvidencePrepareConcurrency; i++ {
		p.workers.Add(1)
		go p.prepareLoop()
	}
	go func() { p.workers.Wait(); close(p.ready) }()
	go p.commitLoop()
	return p
}
func (p *publisher) stopping() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.closed || p.fatal != nil
}
func (p *publisher) failed() error {
	p.mu.Lock()
	err := p.fatal
	p.mu.Unlock()
	if err != nil {
		return err
	}
	return p.db.DispatchError()
}
func (p *publisher) fail(err error) {
	p.db.QuarantineWrites(err)
	p.mu.Lock()
	if p.fatal == nil {
		p.fatal = err
		p.notifyAdmissionsLocked()
	}
	p.mu.Unlock()
}
func (p *publisher) Close(ctx context.Context) error {
	p.StopAdmission()
	select {
	case <-p.done:
		return p.failed()
	case <-ctx.Done():
		return errors.New("EVIDENCE_PUBLISH_DRAIN_UNRESOLVED")
	}
}

func (p *publisher) StopAdmission() {
	p.mu.Lock()
	if !p.closed {
		p.closed = true
		close(p.input)
		p.notifyAdmissionsLocked()
	}
	p.mu.Unlock()
}

func (p *publisher) grow(job *publicationJob, needed int64) error {
	if needed <= job.bytes {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.fatal != nil {
		return p.fatal
	}
	additional := needed - job.bytes
	if additional > contracts.MaxEvidencePublishMemoryBytes-p.bytes || additional > contracts.MaxWorkspaceEvidencePublishMemoryBytes-p.workspaceBytes[job.workspace] {
		return ErrPublicationCapacity
	}
	p.bytes += additional
	p.workspaceBytes[job.workspace] += additional
	job.bytes = needed
	return nil
}

type publicationBufferIdentity struct {
	start  *byte
	length int
}

func publicationBufferKey(body []byte) publicationBufferIdentity {
	var start *byte
	if len(body) != 0 {
		start = &body[0]
	}
	return publicationBufferIdentity{start: start, length: len(body)}
}

func publicationBudget(writes []publicationWrite) (int64, error) {
	var bytes int64
	var driverBytes int64
	payloads := map[publicationBufferIdentity]bool{}
	for _, write := range writes {
		original := int64(len(write.Body))
		if original > contracts.MaxWorkspaceEvidencePublishMemoryBytes {
			return 0, ErrPublicationCapacity
		}
		bound := original
		// Accepted stages retain input until their real terminal receipt,
		// including while the immutable output is also prepared.
		// Distinct evidence identities may borrow the exact same immutable
		// byte span. Equal contents in independent buffers still retain two
		// allocations, even when the durable object store shares their hash.
		key := publicationBufferKey(write.Body)
		if !payloads[key] {
			bytes += original + bound
			payloads[key] = true
		}
		bytes += 64 << 10
		driverBytes = max(driverBytes, bound)
		if bytes+driverBytes > contracts.MaxWorkspaceEvidencePublishMemoryBytes {
			return 0, ErrPublicationCapacity
		}
	}
	return max(bytes+driverBytes, 64<<10), nil
}
func (p *publisher) publish(ctx context.Context, owner *Store, workspace string, writes []publicationWrite, revision int64, pinned bool, build StageBuilder) ([]contracts.EvidenceItem, func(), error) {
	job, err := p.submit(ctx, owner, workspace, writes, revision, pinned, build, nil, nil)
	if err != nil {
		return nil, nil, err
	}
	return job.result, job.release, nil
}

func (p *publisher) submit(ctx context.Context, owner *Store, workspace string, writes []publicationWrite, revision int64, pinned bool, build StageBuilder, initial *store.InitialNetworkFlow, boundary *store.NetworkRecordingBoundary) (*publicationJob, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := p.db.DispatchError(); err != nil {
		return nil, err
	}
	slots := 1
	if len(writes) > contracts.MaxEvidenceStageWrites || len(writes) == 0 && build == nil && initial == nil && boundary == nil {
		return nil, errors.New("EVIDENCE_STAGE_BUDGET")
	}
	bytes, err := publicationBudget(writes)
	if err != nil {
		return nil, err
	}
	initialBytes, err := initialNetworkFlowBudget(initial)
	if err != nil {
		return nil, err
	}
	if initial != nil && boundary != nil {
		return nil, errors.New("EVIDENCE_TYPED_STAGE_CONFLICT")
	}
	boundary, boundaryBytes, err := snapshotRecordingBoundary(boundary)
	if err != nil {
		return nil, err
	}
	initialBytes += boundaryBytes
	bytes += initialBytes
	if initial != nil {
		// Snapshot every mutable field before admission. From this point the
		// job alone owns its initial Flow, pin/counts and exchange bytes, so
		// preparation can reuse this bound rather than walk caller maps again.
		copied := *initial
		copied.Flow.RequestHeaders = maps.Clone(initial.Flow.RequestHeaders)
		copied.Flow.ResponseHeaders = maps.Clone(initial.Flow.ResponseHeaders)
		copied.Flow.RequestTrailers = maps.Clone(initial.Flow.RequestTrailers)
		copied.Flow.ResponseTrailers = maps.Clone(initial.Flow.ResponseTrailers)
		copied.Flow.ForwardedRequestHeaders = maps.Clone(initial.Flow.ForwardedRequestHeaders)
		copied.Flow.DeliveredResponseHeaders = maps.Clone(initial.Flow.DeliveredResponseHeaders)
		copied.Flow.StreamEvidenceRefs = append([]string(nil), initial.Flow.StreamEvidenceRefs...)
		if initial.Source != nil {
			source := *initial.Source
			if source.Admission != nil {
				admission := *source.Admission
				source.Admission = &admission
			}
			copied.Source = &source
		}
		if initial.Mock != nil {
			request := *initial.Mock
			request.Counts = append([]int64(nil), request.Counts...)
			copied.Mock = &request
		}
		initial = &copied
		ownedWrites := make([]publicationWrite, len(writes))
		for i, write := range writes {
			ownedWrites[i] = write
			ownedWrites[i].Body = bytecopy.Clone(write.Body)
		}
		writes = ownedWrites
	}
	if boundary != nil {
		owned := make([]publicationWrite, len(writes))
		for i, write := range writes {
			owned[i] = write
			owned[i].Body = bytecopy.Clone(write.Body)
		}
		writes = owned
	}
	job := &publicationJob{owner: owner, workspace: workspace, writes: writes, revision: revision, pinned: pinned, build: build, initialFlow: initial, recordingBoundary: boundary, initialBytes: initialBytes, ctx: ctx, bytes: bytes, slots: slots, done: make(chan struct{})}
	p.mu.Lock()
	err = p.reserveAdmissionLocked(ctx, job, true)
	if err == nil {
		p.input <- job
	}
	p.mu.Unlock()
	if err != nil {
		return nil, err
	}
	// Once admitted, cancellation cannot release ownership early. Preparation
	// may reject it before publication; an executing commit yields its actual
	// success/failure receipt even if the original caller has since cancelled.
	<-job.done
	return job, job.err
}

// The caller holds mu through reservation and enqueue, so StopAdmission cannot
// close input between them. Metadata observations refuse a full queue; the
// original synchronous producers retain their bounded waiting admission.
func (p *publisher) reserveAdmissionLocked(ctx context.Context, job *publicationJob, wait bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if p.closed || p.fatal != nil {
		return errors.New("EVIDENCE_PUBLISHER_CLOSED")
	}
	if err := p.db.DispatchError(); err != nil {
		return err
	}
	bytes, workspace := job.bytes, job.workspace
	if bytes > contracts.MaxEvidencePublishMemoryBytes-p.bytes || bytes > contracts.MaxWorkspaceEvidencePublishMemoryBytes-p.workspaceBytes[workspace] || p.active == contracts.MaxEvidencePublishJobs && (!wait || p.waiting == contracts.MaxEvidencePublishJobs) {
		return ErrPublicationCapacity
	}
	// Waiting callers retain their input too. Reserve their full publication
	// budget before waiting, and allow at most one bounded queue of waiters.
	p.bytes += bytes
	p.workspaceBytes[workspace] += bytes
	if p.active == contracts.MaxEvidencePublishJobs {
		p.waiting++
		for {
			err := ctx.Err()
			if err == nil && (p.closed || p.fatal != nil) {
				err = errors.New("EVIDENCE_PUBLISHER_CLOSED")
			}
			if err == nil {
				err = p.db.DispatchError()
			}
			if err != nil {
				p.waiting--
				p.releaseMemoryLocked(workspace, bytes)
				p.notifyAdmissionsLocked()
				return err
			}
			if p.active < contracts.MaxEvidencePublishJobs {
				p.waiting--
				break
			}
			changed := p.capacityChanged
			p.mu.Unlock()
			select {
			case <-ctx.Done():
			case <-changed:
			case <-p.db.DurabilityDone():
			}
			p.mu.Lock()
		}
	}
	p.active += job.slots
	return nil
}

func (p *publisher) notifyAdmissionsLocked() {
	if p.waiting == 0 {
		return
	}
	close(p.capacityChanged)
	p.capacityChanged = make(chan struct{})
}

func (p *publisher) releaseMemoryLocked(workspace string, bytes int64) {
	p.bytes -= bytes
	p.workspaceBytes[workspace] -= bytes
	if p.workspaceBytes[workspace] == 0 {
		delete(p.workspaceBytes, workspace)
	}
}
func (p *publisher) prepareLoop() {
	defer p.workers.Done()
	for job := range p.input {
		job.err = p.prepare(job)
		p.ready <- job
	}
}
func (p *publisher) commitLoop() {
	defer close(p.done)
	for {
		first, ok := <-p.ready
		if !ok {
			return
		}
		jobs := []*publicationJob{first}
		timer := time.NewTimer(time.Duration(contracts.EvidenceCommitDelayMs) * time.Millisecond)
		closed := false
	collect:
		for len(jobs) < contracts.MaxEvidenceCommitBatch {
			select {
			case job, ok := <-p.ready:
				if !ok {
					closed = true
					break collect
				}
				jobs = append(jobs, job)
			case <-timer.C:
				break collect
			}
		}
		timer.Stop()
		p.commitJobs(jobs)
		if closed {
			return
		}
	}
}

func (p *publisher) finishLocked(job *publicationJob, err error) {
	if job.reserved > 0 {
		p.releaseReservationsLocked(job)
	}
	if err == nil {
		job.result = make([]contracts.EvidenceItem, len(job.prepared))
		releases := []func(){}
		for i, value := range job.prepared {
			job.result[i] = value.item
			if job.pinned {
				releases = append(releases, job.owner.pinLocked(value.item.EvidenceID))
			}
		}
		if job.pinned {
			var once sync.Once
			job.release = func() {
				once.Do(func() {
					for _, release := range releases {
						release()
					}
				})
			}
		}
	}
	job.err = err
	for i := range job.prepared {
		job.prepared[i].data = nil
	}
	job.prepared = nil
	job.writes = nil
	job.build = nil
	job.initialFlow = nil
	job.commit = store.EvidenceCommit{}
	p.mu.Lock()
	p.active -= job.slots
	p.releaseMemoryLocked(job.workspace, job.bytes)
	p.notifyAdmissionsLocked()
	p.mu.Unlock()
	close(job.done)
}
