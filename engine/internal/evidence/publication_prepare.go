package evidence

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/privacy"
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
	ctx := context.WithoutCancel(job.ctx)
	limits, err := job.owner.limits(ctx, job.workspace)
	if err != nil {
		return err
	}
	var actualBytes int64
	var driverBytes int64
	for _, write := range job.writes {
		item := contracts.EvidenceItem{EvidenceID: store.ID("ev"), WorkspaceID: job.workspace, Kind: write.Kind, Sensitive: write.Sensitive, Encrypted: write.Sensitive, Mask: write.Mask, CreatedAt: store.Now(), Availability: "available"}
		days := limits.RedactedDays
		if item.Sensitive {
			days = limits.RawDays
		}
		item.ExpiresAt = time.Now().Add(time.Duration(days) * 24 * time.Hour).UTC().Format(time.RFC3339Nano)
		body := write.Body
		if item.Sensitive {
			key, err := job.owner.Privacy.WorkspaceKey(job.workspace)
			if err != nil {
				return err
			}
			body, err = privacy.Encrypt(key, body, []byte(job.workspace+":"+item.Kind))
			if err != nil {
				return err
			}
		} else if write.protocol {
			body, err = redactProtocolEvidence(job.pc, item.Kind, body)
			if err != nil {
				return err
			}
		} else if item.Kind != "screenshot" && write.capture == nil && !write.flow {
			body = job.pc.Redact(body)
		}
		item.Size = strconv.Itoa(len(body))
		item.Hash = privacy.Hash(body)
		item.ModelAllowed = item.Mask == "masked" && !item.Sensitive && item.Kind == "network_flow" && job.pc.ModelTextAllowed()
		proof := policyProof{EvidenceID: item.EvidenceID, WorkspaceID: job.workspace, Fingerprint: job.pc.Fingerprint(), Hash: item.Hash, Kind: item.Kind, Source: "workspace-text", PageAllowed: item.ModelAllowed}
		if write.flow {
			proof.Source = "flow"
		}
		if write.protocol {
			proof.Source = "protocol"
		}
		if source := write.derivedCapture; source != nil {
			proof.Source, proof.Platform, proof.AppContext, proof.CaptureSeq, proof.PageAllowed = "capture", source.Platform, source.AppContext, source.CaptureSeq, source.PageAllowed
			proof.DerivedFrom, proof.SourceHash, proof.SourceBounds = source.DerivedFrom, source.SourceHash, source.SourceBounds
			proof.Width, proof.Height = source.Width, source.Height
			item.AppContext, item.CaptureSeq, item.ModelAllowed = source.AppContext, source.CaptureSeq, source.PageAllowed
		}
		if write.capture != nil {
			item.AppContext = write.capture.AppContext()
			item.CaptureSeq = write.capture.CaptureSeq()
			item.ModelAllowed = write.capture.ModelAllowed() && !item.Sensitive
			proof.Source = "capture"
			proof.Platform = write.capture.Platform()
			proof.AppContext = item.AppContext
			proof.CaptureSeq = item.CaptureSeq
			proof.PageAllowed = item.ModelAllowed
		}
		actualBytes += int64(len(write.Body)) + int64(len(body)) + (64 << 10)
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
		extraDocs, extraEvents, err = job.build(items, job.pc)
		if err != nil {
			return err
		}
	}
	metadataBytes, err := stageMetadataBudget(extraDocs, extraEvents)
	if err != nil {
		return err
	}
	if err = p.grow(job, actualBytes+metadataBytes+driverBytes); err != nil {
		return err
	}
	job.commit = store.EvidenceCommit{Guard: store.EvidenceGuard{Workspace: job.workspace, QuotaBytes: &limits.Quota}}
	job.commit.Docs = append(job.commit.Docs, store.Doc{Kind: "workspace", ID: job.workspace, Workspace: job.workspace, Expected: &job.revision, ReadOnly: true})
	for _, value := range job.prepared {
		job.commit.Objects = append(job.commit.Objects, store.EvidenceObject{Hash: value.item.Hash, Data: value.data})
		job.commit.Docs = append(job.commit.Docs, store.Doc{Kind: "evidence", ID: value.item.EvidenceID, Workspace: job.workspace, Value: value.item, CreateOnly: true}, store.Doc{Kind: "evidence_policy", ID: value.item.EvidenceID, Workspace: job.workspace, Value: value.proof, CreateOnly: true})
		job.commit.Events = append(job.commit.Events, store.EventData{Workspace: job.workspace, Kind: "evidence.updated", Subject: value.item.EvidenceID})
	}
	for _, doc := range extraDocs {
		if doc.Workspace != job.workspace || doc.Kind == "evidence" || doc.Kind == "evidence_policy" || doc.Kind == "workspace" {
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
			current, revision, err := job.owner.preparePrivacy(context.Background(), job.workspace)
			if err != nil {
				job.err = err
			} else if revision != job.revision || current.Fingerprint() != job.pc.Fingerprint() {
				job.err = errors.New("CAPTURE_PRIVACY_POLICY_CHANGED")
			}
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
				jobs[index].err = results[i]
			}
		}
	}
	for _, job := range jobs {
		p.finishLocked(job, job.err)
	}
}
