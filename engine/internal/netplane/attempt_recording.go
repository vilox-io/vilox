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

func (n *Netplane) recordingFlowChanges(ctx context.Context, workspace, bindingID string, after int64, limit int) ([]store.NetworkFlowChange, int64, bool, error) {
	return n.DB.NetworkFlowChanges(ctx, workspace, bindingID, after, limit)
}

// Start fixes its first-publication boundary before returning the durable
// handle. A recording owns no listener and never borrows another attempt.
func (n *Netplane) StartAttemptRecording(ctx context.Context, workspace, bindingID string, q contracts.AttemptNetRecordStartParams) (contracts.NetworkRecording, error) {
	match := contracts.NetworkRequestMatch{}
	if q.Match != nil {
		match = *q.Match
	}
	plan, err := compileRequestPlan(ctx, n.ruleMemory, workspace, match)
	if err != nil {
		return contracts.NetworkRecording{}, err
	}
	defer plan.close()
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
		binding.admission.Unlock()
		err = n.SyncAttemptCapture(ctx, workspace, bindingID)
		if err != nil {
			return recording.NetworkRecording, err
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
	if err := n.SyncAttemptCapture(ctx, workspace, bindingID); err != nil {
		return recording.NetworkRecording, err
	}
	readCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(binding.ctx, cancel)
	defer stop()
	plan, err := compileRequestPlan(readCtx, n.ruleMemory, workspace, recording.Match)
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
	for {
		wake := n.DB.Wake()
		pending := false
		_, _, err := n.DB.Snapshot(readCtx, func(read context.Context) (any, error) {
			if _, err := n.attemptScopeGuards(read, workspace, binding); err != nil {
				return nil, err
			}
			for {
				changes, cursor, more, err := n.recordingFlowChanges(read, workspace, bindingID, after, 100)
				if err != nil {
					return nil, err
				}
				for _, change := range changes {
					var flow contracts.Flow
					if err := contracts.DecodeJSON(change.Body, &flow); err != nil {
						return nil, err
					}
					if change.StartedSequence <= recording.AfterSeq || change.StartedSequence > *recording.ThroughSeq {
						continue
					}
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
					break
				}
			}
			return nil, nil
		})
		if err != nil {
			return recording.NetworkRecording, err
		}
		for _, member := range members {
			pending = pending || member.flow.Lifecycle == "open" || member.flow.Lifecycle == ""
		}
		if !pending {
			break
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
	refs := map[string]bool{}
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
	return n.publishRecording(readCtx, workspace, bindingID, recording, archive, replay, nil)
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
