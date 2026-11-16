package evidence

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"errors"
	"strconv"
	"time"
)

func (p *publisher) prepare(job *publicationJob) (result error) {
	defer func() {
		if recover() != nil {
			result = errors.New("EVIDENCE_PREPARATION_FAILED")
			p.fail(result)
		}
	}()
	if err := job.ctx.Err(); err != nil {
		return err
	}
	if err := p.failed(); err != nil {
		return err
	}
	if job.metadataOnly {
		return nil // immutable, scoped commit was prepared before admission
	}
	ctx := context.WithoutCancel(job.ctx)
	limits, err := job.owner.limits(ctx, job.workspace)
	if err != nil {
		return err
	}
	var actualBytes int64
	var driverBytes int64
	payloads := map[publicationBufferIdentity]bool{}
	for _, write := range job.writes {
		item := contracts.EvidenceItem{EvidenceID: store.ID("ev"), WorkspaceID: job.workspace, Kind: write.Kind, CreatedAt: store.Now(), Availability: "available"}
		item.ExpiresAt = time.Now().Add(time.Duration(limits.Days) * 24 * time.Hour).UTC().Format(time.RFC3339Nano)
		body := write.Body
		item.Size = strconv.Itoa(len(body))
		item.Hash = contentHash(body)
		var proof *captureProof
		if source := write.derivedCapture; source != nil {
			value := *source
			value.EvidenceID, value.WorkspaceID, value.Hash, value.Kind = item.EvidenceID, job.workspace, item.Hash, item.Kind
			proof = &value
			item.AppContext, item.CaptureSeq = source.AppContext, source.CaptureSeq
		}
		if capture := write.capture; capture != nil {
			item.AppContext, item.CaptureSeq = capture.AppContext, capture.CaptureSeq
			proof = &captureProof{EvidenceID: item.EvidenceID, WorkspaceID: job.workspace, Hash: item.Hash, Kind: item.Kind, Platform: capture.Platform, AppContext: capture.AppContext, CaptureSeq: capture.CaptureSeq}
		}
		key := publicationBufferKey(write.Body)
		if !payloads[key] {
			actualBytes += int64(len(write.Body)) + int64(len(body))
			payloads[key] = true
		}
		actualBytes += 64 << 10
		driverBytes = max(driverBytes, int64(len(body)))
		if actualBytes > job.bytes {
			return errors.New("EVIDENCE_PUBLISH_MEMORY_BUDGET")
		}
		job.prepared = append(job.prepared, preparedEvidence{item: item, proof: proof, data: body})
	}
	items := make([]contracts.EvidenceItem, len(job.prepared))
	for i, value := range job.prepared {
		items[i] = value.item
	}
	var extraDocs []store.Doc
	var extraEvents []store.EventData
	if job.build != nil {
		extraDocs, extraEvents, err = job.build(items)
		if err != nil {
			return err
		}
	}
	if job.initialFlow != nil {
		if job.build != nil || len(job.prepared) > 1 {
			return errors.New("NETWORK_INITIAL_STAGE_INVALID")
		}
		if len(job.prepared) == 1 {
			if job.prepared[0].item.Kind != "network_exchange" {
				return errors.New("NETWORK_INITIAL_STAGE_INVALID")
			}
			if len(job.prepared[0].item.EvidenceID) > 35 {
				return errors.New("EVIDENCE_STAGE_METADATA_BUDGET")
			}
			job.initialFlow.Flow.ExchangeRef = job.prepared[0].item.EvidenceID
		}
		if err := contracts.Validate("Flow", job.initialFlow.Flow); err != nil {
			return errors.Join(store.ErrConflict, err)
		}
	}
	if job.recordingBoundary != nil {
		if job.initialFlow != nil || len(job.prepared) != 1 || job.prepared[0].item.Kind != "network_recording_boundary" || len(extraDocs) == 0 || len(extraEvents) != 0 {
			return errors.New("NETWORK_RECORDING_BOUNDARY_STAGE_INVALID")
		}
		for _, guard := range extraDocs {
			if !guard.ReadOnly || guard.Value != nil || guard.CreateOnly || guard.Delete {
				return errors.New("NETWORK_RECORDING_BOUNDARY_GUARD_INVALID")
			}
		}
		job.recordingBoundary.ProofEvidenceID = job.prepared[0].item.EvidenceID
	}
	metadataBytes, err := stageMetadataBudget(extraDocs, extraEvents)
	if err != nil {
		return err
	}
	// The admitted typed payload is immutable. Its bound already includes the
	// future evidence identity and maximum decision; actual object data and
	// other stage metadata still participate in the original grow check.
	metadataBytes += job.initialBytes
	if err = p.grow(job, actualBytes+metadataBytes+driverBytes); err != nil {
		return err
	}
	job.commit = store.EvidenceCommit{InitialFlow: job.initialFlow, RecordingBoundary: job.recordingBoundary, Guard: store.EvidenceGuard{Workspace: job.workspace, QuotaBytes: &limits.Quota}}
	job.commit.Docs = append(job.commit.Docs, store.Doc{Kind: "workspace", ID: job.workspace, Workspace: job.workspace, Expected: &job.revision, ReadOnly: true})
	for _, value := range job.prepared {
		job.commit.Objects = append(job.commit.Objects, store.EvidenceObject{Hash: value.item.Hash, Data: value.data})
		job.commit.Docs = append(job.commit.Docs, store.Doc{Kind: "evidence", ID: value.item.EvidenceID, Workspace: job.workspace, Value: value.item, CreateOnly: true})
		if value.proof != nil {
			job.commit.Docs = append(job.commit.Docs, store.Doc{Kind: "evidence_capture", ID: value.item.EvidenceID, Workspace: job.workspace, Value: value.proof, CreateOnly: true})
		}
		job.commit.Events = append(job.commit.Events, store.EventData{Workspace: job.workspace, Kind: "evidence.updated", Subject: value.item.EvidenceID})
	}
	for _, doc := range extraDocs {
		if doc.OwnerGuard != nil {
			// A global owner's checked current body and exact revision bind
			// this stage to its workspace, including atomic owner retirement.
			if doc.GuardedWorkspace() != job.workspace || doc.Kind == "evidence" || doc.Kind == "evidence_capture" || doc.Kind == "workspace" {
				return errors.New("EVIDENCE_STAGE_SCOPE_MISMATCH")
			}
			continue
		}
		if doc.ReadOnly {
			if doc.Expected == nil && doc.Check == nil || doc.Value != nil || doc.Delete || doc.CreateOnly {
				return errors.New("EVIDENCE_STAGE_SCOPE_MISMATCH")
			}
			if doc.Workspace == job.workspace {
				if doc.Kind == "workspace" && doc.ID != job.workspace {
					return errors.New("EVIDENCE_STAGE_SCOPE_MISMATCH")
				}
				continue
			}
			// Device identity is global; its checked prerequisite remains in the
			// same commit without granting the stage any global write authority.
			if doc.Workspace == "" && doc.Kind == "device" && doc.ID != "" && doc.Check != nil {
				continue
			}
			return errors.New("EVIDENCE_STAGE_SCOPE_MISMATCH")
		}
		if doc.Workspace != job.workspace || doc.Kind == "evidence" || doc.Kind == "evidence_capture" || doc.Kind == "workspace" {
			return errors.New("EVIDENCE_STAGE_SCOPE_MISMATCH")
		}
	}
	for _, event := range extraEvents {
		if event.Workspace != job.workspace {
			return errors.New("EVIDENCE_STAGE_SCOPE_MISMATCH")
		}
	}
	job.commit.Docs = append(job.commit.Docs, extraDocs...)
	job.commit.Events = append(job.commit.Events, extraEvents...)
	if err := job.ctx.Err(); err != nil {
		return err
	}
	if err := p.failed(); err != nil {
		return err
	}
	job.owner.mu.Lock()
	if err = p.failed(); err == nil {
		err = p.reserveLocked(ctx, job)
	}
	job.owner.mu.Unlock()
	if err != nil {
		return err
	}
	if err := job.ctx.Err(); err != nil {
		return err
	}
	return nil
}

func (p *publisher) reserveLocked(ctx context.Context, job *publicationJob) error {
	state := p.db.EvidenceState()
	for _, value := range job.prepared {
		size, _ := strconv.ParseInt(value.item.Size, 10, 64)
		objects := state.PendingWorkspaceObjects[job.workspace]
		if objects == nil {
			objects = map[string]*store.PendingEvidenceObject{}
			state.PendingWorkspaceObjects[job.workspace] = objects
		}
		entry := objects[value.item.Hash]
		if entry == nil {
			if err := job.owner.makeRoom(ctx, job.workspace, value.item.Hash, size, time.Now(), true); err != nil {
				return err
			}
			additional, err := p.db.EvidenceAdditionalBytes(ctx, job.workspace, value.item.Hash, size)
			if err != nil {
				return err
			}
			witness, err := p.db.EvidenceExistingReference(ctx, job.workspace, value.item.Hash)
			if err != nil {
				return err
			}
			if witness != "" {
				job.owner.refs[witness]++
			}
			entry = &store.PendingEvidenceObject{Size: size, Reserved: additional != 0, Witness: witness}
			objects[value.item.Hash] = entry
			state.PendingWorkspaceBytes[job.workspace] += additional
		} else if entry.Size != size {
			return errors.New("EVIDENCE_OBJECT_SIZE_CONFLICT")
		}
		entry.Refs++
		state.PendingObjects[value.item.Hash]++
		job.reserved++
	}
	return nil
}

func (p *publisher) releaseReservationsLocked(job *publicationJob) {
	state := p.db.EvidenceState()
	for _, value := range job.prepared[:job.reserved] {
		hash := value.item.Hash
		objects := state.PendingWorkspaceObjects[job.workspace]
		entry := objects[hash]
		entry.Refs--
		if entry.Refs == 0 {
			if entry.Reserved {
				state.PendingWorkspaceBytes[job.workspace] -= entry.Size
			}
			if entry.Witness != "" {
				job.owner.refs[entry.Witness]--
				if job.owner.refs[entry.Witness] == 0 {
					delete(job.owner.refs, entry.Witness)
				}
			}
			delete(objects, hash)
		}
		if len(objects) == 0 {
			delete(state.PendingWorkspaceObjects, job.workspace)
			delete(state.PendingWorkspaceBytes, job.workspace)
		}
		state.PendingObjects[hash]--
		if state.PendingObjects[hash] == 0 {
			delete(state.PendingObjects, hash)
			referenced, err := p.db.EvidenceObjectReferenced(context.Background(), hash)
			if err != nil {
				p.fail(err)
			} else if !referenced {
				if err := p.db.DeleteUnreferencedEvidenceObject(context.Background(), hash); err != nil {
					p.fail(err)
				}
			}
		}
	}
	job.reserved = 0
}

func (p *publisher) commitJobs(jobs []*publicationJob) {
	state := p.db.EvidenceState()
	state.Gate.Lock()
	defer state.Gate.Unlock()
	commits := []store.EvidenceCommit{}
	indices := []int{}
	for index, job := range jobs {
		if job.err == nil {
			job.err = p.failed()
		}
		if job.err == nil {
			job.err = job.ctx.Err()
		}
		if job.err == nil {
			indices = append(indices, index)
			commits = append(commits, job.commit)
		}
	}
	if len(commits) > 0 {
		results, err := p.db.CommitEvidenceGroups(context.Background(), commits)
		if err != nil {
			p.fail(err)
			for _, index := range indices {
				jobs[index].err = err
			}
		} else {
			for i, index := range indices {
				jobs[index].err, jobs[index].resultFlowStart, jobs[index].resultRecordingBoundary = results[i].Err, results[i].FlowStart, results[i].RecordingBoundary
			}
		}
	}
	for _, job := range jobs {
		p.finishLocked(job, job.err)
	}
}
