package evidence

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/store"
	"errors"
	"sync"
	"time"
)

// StageBuilder is trusted, host-authored construction only. It must not perform
// IO, mutate external state, or run author/model callbacks. It receives future
// immutable identities; none is available until the returned real receipt.
type StageBuilder func([]contracts.EvidenceItem, *privacy.Context) ([]store.Doc, []store.EventData, error)
type StageWrite struct {
	Kind      string
	Body      []byte
	Sensitive bool
	Mask      string
}
type publicationWrite struct {
	StageWrite
	capture        *privacy.Capture
	flow           bool
	protocol       bool
	derivedCapture *policyProof
}

// PutStagePinned atomically publishes its evidence, policy proofs and trusted
// parent documents/events. Build/policy/quota conflicts publish no part of that
// stage. File/database failures fence future admissions. After acceptance the
// caller waits for actual preparation/commit completion: cancellation cannot
// drop a live producer or turn an uncertain commit into success. A commit that
// already started may return its proven success despite caller cancellation.
// The successful, idempotent release owns every stage evidence pin.
func (s *Store) PutStagePinned(ctx context.Context, workspace string, writes []StageWrite, build StageBuilder) ([]contracts.EvidenceItem, func(), error) {
	pc, revision, err := s.preparePrivacy(ctx, workspace)
	if err != nil {
		return nil, nil, err
	}
	requests := make([]publicationWrite, len(writes))
	for i, w := range writes {
		if w.Kind == "screenshot" {
			w.Sensitive = true
			w.Mask = "mask_unreliable"
		}
		requests[i] = publicationWrite{StageWrite: w}
	}
	return s.publisher.publish(ctx, s, workspace, requests, pc, revision, true, build)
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
	proof policyProof
	data  []byte
}
type publicationJob struct {
	owner     *Store
	workspace string
	writes    []publicationWrite
	pc        *privacy.Context
	revision  int64
	pinned    bool
	build     StageBuilder
	ctx       context.Context
	bytes     int64
	slots     int
	done      chan struct{}
	prepared  []preparedEvidence
	commit    store.EvidenceCommit
	reserved  int
	result    []contracts.EvidenceItem
	release   func()
	err       error
}
type publisher struct {
	db             *store.Store
	mu             sync.Mutex
	closed         bool
	fatal          error
	active         int
	bytes          int64
	workspaceBytes map[string]int64
	input          chan *publicationJob
	ready          chan *publicationJob
	done           chan struct{}
	workers        sync.WaitGroup
}

func newPublisher(db *store.Store) *publisher {
	p := &publisher{db: db, workspaceBytes: map[string]int64{}, input: make(chan *publicationJob, contracts.MaxEvidencePublishJobs), ready: make(chan *publicationJob, contracts.MaxEvidencePublishJobs), done: make(chan struct{})}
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
	p.db.QuarantineWrites()
	p.mu.Lock()
	if p.fatal == nil {
		p.fatal = err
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
		return errors.New("EVIDENCE_PUBLISH_MEMORY_BUDGET")
	}
	p.bytes += additional
	p.workspaceBytes[job.workspace] += additional
	job.bytes = needed
	return nil
}

func publicationBudget(writes []publicationWrite) (int64, error) {
	var bytes int64
	var driverBytes int64
	for _, write := range writes {
		original := int64(len(write.Body))
		if original > contracts.MaxWorkspaceEvidencePublishMemoryBytes {
			return 0, errors.New("EVIDENCE_PUBLISH_MEMORY_BUDGET")
		}
		bound := original
		if write.Sensitive {
			bound += 28
		}
		if !write.Sensitive && write.Kind != "screenshot" && write.capture == nil && !write.flow {
			bound *= int64(len(`"[redacted]"`))
		}
		// Accepted stages retain input until their real terminal receipt,
		// including while the encrypted/redacted output is also prepared.
		bytes += original + bound + (64 << 10)
		driverBytes = max(driverBytes, bound)
		if bytes+driverBytes > contracts.MaxWorkspaceEvidencePublishMemoryBytes {
			return 0, errors.New("EVIDENCE_PUBLISH_MEMORY_BUDGET")
		}
	}
	return max(bytes+driverBytes, 64<<10), nil
}
func (p *publisher) publish(ctx context.Context, owner *Store, workspace string, writes []publicationWrite, pc *privacy.Context, revision int64, pinned bool, build StageBuilder) ([]contracts.EvidenceItem, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if err := p.db.DispatchError(); err != nil {
		return nil, nil, err
	}
	slots := 1
	if len(writes) > contracts.MaxEvidenceStageWrites || len(writes) == 0 && build == nil {
		return nil, nil, errors.New("EVIDENCE_STAGE_BUDGET")
	}
	bytes, err := publicationBudget(writes)
	if err != nil {
		return nil, nil, err
	}
	job := &publicationJob{owner: owner, workspace: workspace, writes: writes, pc: pc, revision: revision, pinned: pinned, build: build, ctx: ctx, bytes: bytes, slots: slots, done: make(chan struct{})}
	p.mu.Lock()
	if p.closed || p.fatal != nil {
		p.mu.Unlock()
		return nil, nil, errors.New("EVIDENCE_PUBLISHER_CLOSED")
	}
	if p.active+slots > contracts.MaxEvidencePublishJobs || bytes > contracts.MaxEvidencePublishMemoryBytes-p.bytes || bytes > contracts.MaxWorkspaceEvidencePublishMemoryBytes-p.workspaceBytes[workspace] {
		p.mu.Unlock()
		return nil, nil, errors.New("EVIDENCE_PUBLISH_MEMORY_BUDGET")
	}
	p.active += slots
	p.bytes += bytes
	p.workspaceBytes[workspace] += bytes
	p.input <- job
	p.mu.Unlock()
	// Once admitted, cancellation cannot release ownership early. Preparation
	// may reject it before publication; an executing commit yields its actual
	// success/failure receipt even if the original caller has since cancelled.
	<-job.done
	return job.result, job.release, job.err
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
	job.commit = store.EvidenceCommit{}
	p.mu.Lock()
	p.active -= job.slots
	p.bytes -= job.bytes
	p.workspaceBytes[job.workspace] -= job.bytes
	if p.workspaceBytes[job.workspace] == 0 {
		delete(p.workspaceBytes, job.workspace)
	}
	p.mu.Unlock()
	close(job.done)
}
