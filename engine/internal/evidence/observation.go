package evidence

import (
	"context"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
)

// ObservationReceipt owns an accepted metadata publication. Acceptance is not a
// durability receipt: only a completed, nil Result/Wait proves the real commit.
// Its owner must retain pending receipts until its own terminal seal can account
// for their actual outcomes.
type ObservationReceipt struct{ job *publicationJob }

func (r *ObservationReceipt) Done() <-chan struct{} { return r.job.done }

// Result does not block. A false result remains pending, including after a
// caller has cancelled Wait. A terminal error never proves a successful commit.
func (r *ObservationReceipt) Result() (completed bool, err error) {
	select {
	case <-r.job.done:
		return true, r.job.err
	default:
		return false, nil
	}
}

// Wait cancels only this wait, never the accepted publication. A receipt may be
// waited/read again; it never resubmits the observation.
func (r *ObservationReceipt) Wait(ctx context.Context) error {
	if complete, err := r.Result(); complete {
		return err
	}
	select {
	case <-r.job.done:
		return r.job.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// EnqueueObservation freezes trusted host-authored documents/events and accepts
// them into the shared bounded evidence publisher. It accepts no blobs or
// author callbacks. Custom serializers are rejected before any is invoked.
// A nil error means accepted, not durable. An already cancelled context or full
// queue refuses admission; cancellation after acceptance cannot discard it.
// Close drains these jobs through the same merged FULL commit and failure fence
// as other evidence producers. The caller must not mutate input during this call.
func (s *Store) EnqueueObservation(ctx context.Context, workspace string, docs []store.Doc, events []store.EventData) (*ObservationReceipt, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(docs) == 0 && len(events) == 0 {
		return nil, errors.New("EVIDENCE_OBSERVATION_EMPTY")
	}
	for _, doc := range docs {
		if doc.Workspace != workspace || doc.Kind == "evidence" || doc.Kind == "evidence_capture" || doc.Kind == "workspace" {
			return nil, errors.New("EVIDENCE_STAGE_SCOPE_MISMATCH")
		}
	}
	for _, event := range events {
		if event.Workspace != workspace {
			return nil, errors.New("EVIDENCE_STAGE_SCOPE_MISMATCH")
		}
	}
	bound, err := metadataBudget(docs, events, true)
	if err != nil {
		return nil, err
	}
	revision, err := s.workspaceRevision(ctx, workspace)
	if err != nil {
		return nil, err
	}
	// Reserve the immutable JSON, serializer output and SQLite driver copy,
	// plus the original publication bookkeeping allowance. Reservation occurs
	// before freezing, under the same admission lock, so snapshots cannot form
	// an unbounded second queue outside the publisher's memory/slot limits.
	bytes := observationBudget(bound)
	job := &publicationJob{owner: s, workspace: workspace, revision: revision, metadataOnly: true, ctx: context.WithoutCancel(ctx), bytes: bytes, slots: 1, done: make(chan struct{})}
	p := s.publisher
	p.mu.Lock()
	defer p.mu.Unlock()
	if err = p.reserveAdmissionLocked(ctx, job, false); err != nil {
		return nil, err
	}
	ownedDocs, ownedEvents, err := freezeObservation(docs, events)
	if err == nil {
		err = ctx.Err()
	}
	var actual int64
	if err == nil {
		actual, err = stageMetadataBudget(ownedDocs, ownedEvents)
		actual = observationBudget(actual)
		if err == nil && actual > bytes {
			err = errors.New("EVIDENCE_OBSERVATION_MEMORY_BUDGET")
		}
	}
	if err != nil {
		p.active -= job.slots
		p.releaseMemoryLocked(workspace, bytes)
		p.notifyAdmissionsLocked()
		return nil, err
	}
	p.releaseMemoryLocked(workspace, bytes-actual)
	job.bytes = actual
	job.commit = store.EvidenceCommit{Guard: store.EvidenceGuard{Workspace: workspace}}
	job.commit.Docs = append([]store.Doc{{Kind: "workspace", ID: workspace, Workspace: workspace, Expected: &job.revision, ReadOnly: true}}, ownedDocs...)
	job.commit.Events = ownedEvents
	p.input <- job
	return &ObservationReceipt{job: job}, nil
}

func observationBudget(metadata int64) int64 { return metadata*3 + 64<<10 }

func freezeObservation(docs []store.Doc, events []store.EventData) ([]store.Doc, []store.EventData, error) {
	ownedDocs := make([]store.Doc, len(docs))
	for i, doc := range docs {
		ownedDocs[i] = doc
		if doc.Expected != nil {
			revision := *doc.Expected
			ownedDocs[i].Expected = &revision
		}
		if doc.Value != nil {
			raw, err := json.Marshal(doc.Value)
			if err != nil {
				return nil, nil, err
			}
			ownedDocs[i].Value = json.RawMessage(raw)
		}
	}
	ownedEvents := make([]store.EventData, len(events))
	for i, event := range events {
		ownedEvents[i] = event
		if event.Data != nil {
			raw, err := json.Marshal(event.Data)
			if err != nil {
				return nil, nil, err
			}
			ownedEvents[i].Data = json.RawMessage(raw)
		}
	}
	return ownedDocs, ownedEvents, nil
}
