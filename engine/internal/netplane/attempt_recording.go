package netplane

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strconv"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/store"
)

type attemptRecording = store.NetworkRecordingDocument

func (n *Netplane) recordingFlowChanges(ctx context.Context, workspace, bindingID string, after, knowledgeThrough int64, limit int) ([]store.NetworkFlowChange, int64, bool, error) {
	if knowledgeThrough > 0 {
		return n.DB.NetworkFlowChangesThrough(ctx, workspace, bindingID, after, knowledgeThrough, limit)
	}
	return n.DB.NetworkFlowChanges(ctx, workspace, bindingID, after, limit)
}

// Start fixes its first-publication boundary before returning the durable
// handle. A recording owns no listener and never borrows another attempt.
func (n *Netplane) StartAttemptRecording(ctx context.Context, workspace, bindingID string, q contracts.AttemptNetRecordStartParams) (contracts.NetworkRecording, error) {
	match := contracts.NetworkRequestMatch{}
	if q.Match != nil {
		match = *q.Match
	}
	plan, err := compileRulePlan(ctx, n.ruleMemory, workspace, []Rule{requestMatchRule(match)})
	if err != nil {
		return contracts.NetworkRecording{}, err
	}
	defer plan.close()
	initial, _, err := n.lockAttemptBinding(ctx, workspace, bindingID)
	if err != nil {
		return contracts.NetworkRecording{}, err
	}
	initialInfo := initial.Info
	initial.admission.Unlock()
	proposed := attemptRecording{NetworkRecording: contracts.NetworkRecording{RecordingID: store.ID("recording"), BindingID: bindingID,
		AttemptID: initialInfo.AttemptID, State: "recording", StartedAt: store.Now(), EvidenceRefs: []string{}}, WorkspaceID: workspace, Match: match}
	if receipt, handled, checkpointErr := n.checkpointHostAttemptRecording(ctx, workspace, bindingID, "start", proposed, nil); handled || checkpointErr != nil {
		return receipt.Recording.NetworkRecording, checkpointErr
	}
	// Drain the native journal's observed finite prefix before fixing the
	// first host publication boundary, just as Stop does for the last one.
	// Native IO holds no binding admission lock; lockAttemptBinding below
	// revalidates the owner before publishing the recording.
	if err := n.SyncAttemptCapture(ctx, workspace, bindingID); err != nil {
		return contracts.NetworkRecording{}, err
	}
	binding, guards, err := n.lockAttemptBinding(ctx, workspace, bindingID)
	if err != nil {
		return contracts.NetworkRecording{}, err
	}
	defer binding.admission.Unlock()
	seq, err := n.DB.Seq(ctx)
	if err != nil {
		return contracts.NetworkRecording{}, err
	}
	after, err := strconv.ParseInt(seq, 10, 64)
	if err != nil {
		return contracts.NetworkRecording{}, err
	}
	info := contracts.NetworkRecording{RecordingID: store.ID("recording"), BindingID: bindingID, AttemptID: binding.Info.AttemptID, State: "recording", StartedAt: store.Now(), AfterSeq: after, EvidenceRefs: []string{}}
	doc := store.Doc{Kind: "network_recording", ID: info.RecordingID, Workspace: workspace, Value: attemptRecording{NetworkRecording: info, WorkspaceID: workspace, Match: match}, CreateOnly: true}
	if err := n.DB.Batch(ctx, append(guards, doc), "network.recording_started", info.RecordingID, nil); err != nil {
		return contracts.NetworkRecording{}, err
	}
	if binding.recordings == nil {
		binding.recordings = map[string]bool{}
	}
	binding.recordings[info.RecordingID] = true
	return info, nil
}

// Stop closes membership once, then follows only new publications for that
// binding. Open responses in the fixed window may finish later; caller or
// attempt cancellation interrupts the wait without inventing a complete file.
func (n *Netplane) StopAttemptRecording(ctx context.Context, workspace, bindingID string, q contracts.AttemptNetRecordStopParams) (contracts.NetworkRecording, error) {
	stopUnlock := n.lockHostCapture("network-recording-stop:" + q.RecordingID)
	defer stopUnlock()
	binding, guards, err := n.lockAttemptBinding(ctx, workspace, bindingID)
	if err != nil {
		return contracts.NetworkRecording{}, err
	}
	var recording attemptRecording
	revision, err := n.DB.GetInWorkspace(ctx, "network_recording", q.RecordingID, workspace, &recording)
	if err == nil && (recording.BindingID != bindingID || recording.AttemptID != binding.Info.AttemptID) {
		err = errors.New("NETWORK_RECORDING_OWNER_MISMATCH")
	}
	if err == nil && recording.State == "recording" && recording.ThroughSeq == nil {
		// Synchronize the native journal's observed finite prefix before fixing
		// the host publication boundary. Native IO cannot hold admission;
		// reacquire the owner and recording revision before publishing it.
		binding.admission.Unlock()
		receipt, _, checkpointErr := n.checkpointHostAttemptRecording(ctx, workspace, bindingID, "stop", recording, &revision)
		if checkpointErr != nil {
			if receipt.Recording.RecordingID != "" {
				return receipt.Recording.NetworkRecording, checkpointErr
			}
			return recording.NetworkRecording, checkpointErr
		}
		binding, guards, err = n.lockAttemptBinding(ctx, workspace, bindingID)
		if err != nil {
			return recording.NetworkRecording, err
		}
		revision, err = n.DB.GetInWorkspace(ctx, "network_recording", q.RecordingID, workspace, &recording)
		if err == nil && (recording.BindingID != bindingID || recording.AttemptID != binding.Info.AttemptID) {
			err = errors.New("NETWORK_RECORDING_OWNER_MISMATCH")
		}
	}
	if err == nil && recording.State == "recording" && recording.ThroughSeq == nil {
		var seq string
		seq, err = n.DB.Seq(ctx)
		if err == nil {
			var through int64
			through, err = strconv.ParseInt(seq, 10, 64)
			recording.ThroughSeq = &through
			recording.StoppedAt = store.Now()
		}
		if err == nil {
			err = n.DB.Batch(ctx, append(guards, store.Doc{Kind: "network_recording", ID: q.RecordingID, Workspace: workspace, Value: recording, Expected: &revision}), "network.recording_stopping", q.RecordingID, nil)
		}
	}
	binding.admission.Unlock()
	if err != nil || recording.State != "recording" {
		return recording.NetworkRecording, err
	}
	var coverageKnowledgeThrough, coverageProofThrough int64
	var hostSourceThrough uint64
	hostBoundary, isHost, err := n.recordingHostSourceBoundary(ctx, workspace, recording)
	if err != nil {
		return recording.NetworkRecording, err
	}
	if isHost {
		coverageKnowledgeThrough, coverageProofThrough = hostBoundary.KnowledgeThrough, hostBoundary.ProofThrough
		hostSourceThrough = hostBoundary.ReleaseThrough
	} else if err := n.SyncAttemptCapture(ctx, workspace, bindingID); err != nil {
		return recording.NetworkRecording, err
	}
	readCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(binding.ctx, cancel)
	defer stop()
	plan, err := compileRulePlan(readCtx, n.ruleMemory, workspace, []Rule{requestMatchRule(recording.Match)})
	if err != nil {
		return recording.NetworkRecording, err
	}
	defer plan.close()
	type member struct {
		flow  contracts.Flow
		order int64
		bytes int
	}
	members := map[string]member{}
	retained := 0
	defer func() { n.ruleMemory.release(workspace, retained) }()
	after := recording.AfterSeq
	coverageGap, captureSynchronized := false, false
	coverageRefs := map[string]bool{}
	coverageReasons := map[string]bool{}
	for {
		wake := n.DB.Wake()
		pending := false
		memberChanged := false
		_, _, err := n.DB.Snapshot(readCtx, func(read context.Context) (any, error) {
			if _, err := n.attemptScopeGuards(read, workspace, binding); err != nil {
				return nil, err
			}
			membershipWindow, releaseMembership, membershipErr := n.recordingMembershipWindow(read, workspace, recording, coverageKnowledgeThrough, coverageProofThrough)
			if membershipErr != nil {
				return nil, membershipErr
			}
			defer releaseMembership()

			for {
				changes, cursor, more, err := n.recordingFlowChanges(read, workspace, bindingID, after, coverageKnowledgeThrough, 100)
				if err != nil {
					return nil, err
				}
				for _, change := range changes {
					var flow contracts.Flow
					if err := contracts.DecodeJSON(change.Body, &flow); err != nil {
						return nil, err
					}
					includedMember, membershipKnown, membershipErr := n.recordingFlowMembership(read, workspace, recording, membershipWindow, flow, change.StartedSequence)
					if membershipErr != nil {
						return nil, membershipErr
					}
					if !membershipKnown {
						// Membership uncertainty only applies to requests that can
						// still match the frozen recording. Immutable method/URL/
						// query/header facts prove unrelated host/path traffic outside
						// this recording domain without weakening exact matching.
						nonmatch, evaluateErr := n.evaluateRequest(read, workspace, flow, plan, nil, false)
						if evaluateErr != nil {
							return nil, evaluateErr
						}
						if nonmatch.metadataNonmatch {
							continue
						}
						coverageGap = true
					}
					if !includedMember {
						continue
					}
					memberChanged = true
					value, err := n.evaluateRequest(read, workspace, flow, plan, nil, false)
					if err != nil {
						return nil, err
					}
					if previous, ok := members[flow.FlowID]; ok {
						n.ruleMemory.release(workspace, previous.bytes)
						retained -= previous.bytes
						delete(members, flow.FlowID)
					}
					if value.matched || value.pending {
						if !n.ruleMemory.acquire(workspace, len(change.Body)) {
							return nil, errRuleMemory
						}
						retained += len(change.Body)
						members[flow.FlowID] = member{flow: flow, order: change.Order, bytes: len(change.Body)}
					}
				}
				after = cursor
				if !more {
					return nil, nil
				}
			}
		})
		if err != nil {
			return recording.NetworkRecording, err
		}
		for _, member := range members {
			pending = pending || member.flow.Lifecycle == "open" || member.flow.Lifecycle == ""
		}
		if isHost {
			// A host checkpoint freezes the request domain. Socket keep-alive and
			// response completion can outlive that cut, so wait only for the
			// producer's bounded publications and let recordingObservation mark
			// an unfinished response as incomplete.
			if captureSynchronized && !memberChanged {
				break
			}
			_, coverage, hostChanged, err := n.syncAttemptRecordingRequestFacts(readCtx, workspace, binding, recording, after, plan, hostSourceThrough, coverageKnowledgeThrough, coverageProofThrough)
			if err != nil {
				return recording.NetworkRecording, err
			}
			coverageGap = coverageGap || coverage.Gap
			for _, reason := range coverage.GapReasons {
				coverageReasons[reason] = true
			}
			for _, ref := range coverage.EvidenceRefs {
				coverageRefs[ref] = true
			}
			captureSynchronized = true
			if !hostChanged {
				break
			}
			continue
		}
		if !pending {
			// Native journals contain transport observations/coverage, not Flow
			// payloads. Host producers may nevertheless publish member updates
			// during their finite drain. Consume those updates before sealing.
			// Unrelated requests after ThroughSeq need only one catch-up read;
			// they cannot keep this already closed membership window alive.
			if captureSynchronized && !memberChanged {
				break
			}
			_, coverage, hostChanged, err := n.syncAttemptRecordingRequestFacts(readCtx, workspace, binding, recording, after, plan, hostSourceThrough, coverageKnowledgeThrough, coverageProofThrough)
			if err != nil {
				return recording.NetworkRecording, err
			}
			coverageGap = coverageGap || coverage.Gap
			for _, reason := range coverage.GapReasons {
				coverageReasons[reason] = true
			}
			for _, ref := range coverage.EvidenceRefs {
				coverageRefs[ref] = true
			}
			captureSynchronized = true
			if !hostChanged {
				break
			}
			continue
		}
		select {
		case <-readCtx.Done():
			return recording.NetworkRecording, readCtx.Err()
		case <-wake:
		}
	}
	ordered := make([]member, 0, len(members))
	for _, member := range members {
		ordered = append(ordered, member)
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].order < ordered[j].order })
	archive := contracts.NetworkRecordingArchive{Kind: "vilox-network-observation", Version: 1, RecordingID: recording.RecordingID, BindingID: recording.BindingID, AttemptID: recording.AttemptID, Entries: []contracts.NetworkRecordedEntry{}}
	replay := contracts.NetworkReplayArchive{Version: 1, Entries: []contracts.NetworkReplayEntry{}}
	replayReason := ""
	recording.State, recording.Count = "complete", int64(len(ordered))
	if coverageGap {
		recording.State = "incomplete"
	}
	refs := coverageRefs
	archiveBytes := 0
	defer func() { n.ruleMemory.release(workspace, archiveBytes) }()
	reserve := func(size int) error {
		if !n.ruleMemory.acquire(workspace, size) {
			return errRuleMemory
		}
		archiveBytes += size
		return nil
	}
	for _, member := range ordered {
		entry, complete, err := n.recordingObservation(readCtx, workspace, member.flow, reserve)
		if err != nil {
			return recording.NetworkRecording, err
		}
		for _, ref := range entry.EvidenceRefs {
			refs[ref] = true
		}
		if !complete {
			recording.State = "incomplete"
		} else {
			archive.Entries = append(archive.Entries, entry)
			if replayReason == "" {
				replayEntry, available, err := n.recordedEntry(readCtx, workspace, member.flow, reserve)
				if err != nil {
					return recording.NetworkRecording, err
				}
				if available {
					replay.Entries = append(replay.Entries, replayEntry)
				} else {
					replayReason = recordingReplayUnsupported(member.flow)
				}
			}
		}
	}
	for ref := range refs {
		recording.EvidenceRefs = append(recording.EvidenceRefs, ref)
	}
	sort.Strings(recording.EvidenceRefs)
	if recording.State == "complete" {
		recording.Replay = &contracts.NetworkRecordingReplay{Status: "available"}
		if replayReason != "" {
			recording.Replay = &contracts.NetworkRecordingReplay{Status: "unsupported", Reason: replayReason}
		}
	}
	reasons := make([]string, 0, len(coverageReasons))
	for reason := range coverageReasons {
		reasons = append(reasons, reason)
	}
	sort.Strings(reasons)
	return n.publishRecording(readCtx, workspace, bindingID, recording, archive, replay, reasons)
}

func (n *Netplane) publishRecording(ctx context.Context, workspace, bindingID string, recording attemptRecording, archive contracts.NetworkRecordingArchive, replay contracts.NetworkReplayArchive, incompleteReasons []string) (contracts.NetworkRecording, error) {
	binding, guards, err := n.lockAttemptBinding(ctx, workspace, bindingID)
	if err != nil {
		return recording.NetworkRecording, err
	}
	defer binding.admission.Unlock()
	var current attemptRecording
	revision, err := n.DB.GetInWorkspace(ctx, "network_recording", recording.RecordingID, workspace, &current)
	if err != nil {
		return recording.NetworkRecording, err
	}
	if current.State != "recording" {
		return current.NetworkRecording, nil
	}
	if current.WorkspaceID != workspace || current.BindingID != bindingID || current.AttemptID != binding.Info.AttemptID ||
		current.ThroughSeq == nil || recording.ThroughSeq == nil || *current.ThroughSeq != *recording.ThroughSeq ||
		current.AfterSeq != recording.AfterSeq {
		return recording.NetworkRecording, errors.New("NETWORK_RECORDING_OWNER_MISMATCH")
	}
	// Evidence references added while this terminal publication was computing
	// remain owned by the same recording. Overwriting the stale local copy with
	// current would orphan boundary evidence from the recording.
	recording.EvidenceRefs = append(append([]string{}, recording.EvidenceRefs...), current.EvidenceRefs...)
	sort.Strings(recording.EvidenceRefs)
	recording.EvidenceRefs = slices.Compact(recording.EvidenceRefs)
	doc := store.Doc{Kind: "network_recording", ID: recording.RecordingID, Workspace: workspace, Expected: &revision}
	if recording.State == "incomplete" {
		doc.Value = recording
		event := map[string]any{"complete": false}
		if len(incompleteReasons) != 0 {
			event["reasons"] = incompleteReasons
		}
		err := n.DB.Batch(ctx, append(guards, doc), "network.recording_stopped", recording.RecordingID, event)
		return recording.NetworkRecording, err
	}
	if err := contracts.Validate("NetworkRecordingArchive", archive); err != nil {
		return recording.NetworkRecording, err
	}
	raw, err := json.Marshal(archive)
	if err != nil {
		return recording.NetworkRecording, err
	}
	writes := []evidence.StageWrite{{Kind: "network_recording_archive", Body: raw}}
	var replayRaw []byte
	if recording.Replay != nil && recording.Replay.Status == "available" {
		if err := contracts.Validate("NetworkReplayArchive", replay); err != nil {
			return recording.NetworkRecording, err
		}
		replayRaw, err = json.Marshal(replay)
		if err != nil {
			return recording.NetworkRecording, err
		}
		writes = append(writes, evidence.StageWrite{Kind: "network_replay_archive", Body: replayRaw})
	}
	_, release, err := n.Evidence.PutStagePinned(ctx, workspace, writes, func(items []contracts.EvidenceItem) ([]store.Doc, []store.EventData, error) {
		recording.ArchiveEvidenceID, recording.ArchiveHash = items[0].EvidenceID, digest.Hash(raw)
		recording.EvidenceRefs = append(recording.EvidenceRefs, items[0].EvidenceID)
		if len(items) == 2 {
			recording.Replay.ArchiveEvidenceID, recording.Replay.ArchiveHash = items[1].EvidenceID, digest.Hash(replayRaw)
			recording.EvidenceRefs = append(recording.EvidenceRefs, items[1].EvidenceID)
		}
		doc.Value = recording
		return append(guards, doc), []store.EventData{{Workspace: workspace, Kind: "network.recording_stopped", Subject: recording.RecordingID, Data: map[string]any{"complete": true}}}, nil
	})
	if err == nil {
		release()
	}
	return recording.NetworkRecording, err
}

// Binding closure and recording cancellation share the same durable commit.
func (n *Netplane) cancelRecordingDocs(ctx context.Context, workspace string, binding *runtimeBinding) ([]store.Doc, error) {
	docs := []store.Doc{}
	for id := range binding.recordings {
		var recording attemptRecording
		revision, err := n.DB.GetInWorkspace(ctx, "network_recording", id, workspace, &recording)
		if err != nil {
			return nil, err
		}
		if recording.State == "recording" {
			recording.State, recording.StoppedAt = "cancelled", store.Now()
			docs = append(docs, store.Doc{Kind: "network_recording", ID: id, Workspace: workspace, Value: recording, Expected: &revision})
		}
	}
	return docs, nil
}

func (n *Netplane) interruptRecordings(ctx context.Context) error {
	rows, err := n.DB.List(ctx, "network_recording", "")
	if err != nil {
		return err
	}
	for _, raw := range rows {
		var recording attemptRecording
		if err := contracts.DecodeJSON(raw, &recording); err != nil {
			return err
		}
		if recording.State != "recording" {
			continue
		}
		recording.State, recording.StoppedAt = "cancelled", store.Now()
		if err := n.DB.Batch(ctx, []store.Doc{{Kind: "network_recording", ID: recording.RecordingID, Workspace: recording.WorkspaceID, Value: recording}}, "network.recording_interrupted", recording.RecordingID, nil); err != nil {
			return err
		}
	}
	return nil
}
