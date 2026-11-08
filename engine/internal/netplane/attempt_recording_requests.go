package netplane

import (
	"context"
	"encoding/json"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/store"
)

// A stopped recording fixes membership and order. The query matcher only
// narrows that recording; live traffic and native status cannot extend it.
func (n *Netplane) requestAttemptRecording(ctx context.Context, workspace, bindingID, recordingID string, match contracts.NetworkRequestMatch) (contracts.NetworkRequestResult, error) {
	result := contracts.NetworkRequestResult{BindingID: bindingID, Requests: []contracts.NetworkCapturedRequest{}}
	plan, err := compileRulePlan(ctx, n.ruleMemory, workspace, []Rule{requestMatchRule(match)})
	if err != nil {
		return result, err
	}
	defer plan.close()
	binding, _, err := n.lockAttemptBinding(ctx, workspace, bindingID)
	if err != nil {
		return result, err
	}
	binding.admission.Unlock()
	readCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(binding.ctx, cancel)
	defer stop()
	_, _, err = n.DB.Snapshot(readCtx, func(read context.Context) (any, error) {
		if _, err := n.attemptScopeGuards(read, workspace, binding); err != nil {
			return nil, err
		}
		var recording attemptRecording
		if _, err := n.DB.GetInWorkspace(read, "network_recording", recordingID, workspace, &recording); err != nil {
			return nil, err
		}
		if recording.RecordingID != recordingID || recording.WorkspaceID != workspace || recording.BindingID != bindingID || recording.AttemptID != binding.Info.AttemptID {
			return nil, errors.New("NETWORK_RECORDING_OWNER_MISMATCH")
		}
		result.ReadAt = store.Now()
		if recording.State == "recording" {
			return nil, errors.New("NETWORK_RECORDING_NOT_CLOSED")
		}
		if recording.ThroughSeq != nil {
			result.Window = &contracts.NetworkRequestWindow{RecordingID: recordingID, AfterSeq: recording.AfterSeq, ThroughSeq: *recording.ThroughSeq, Match: recording.Match, EvidenceRefs: append([]string{}, recording.EvidenceRefs...)}
		}
		if recording.State == "incomplete" || recording.State == "cancelled" {
			return nil, nil
		}
		if recording.State != "complete" || recording.ThroughSeq == nil || recording.ArchiveEvidenceID == "" {
			return nil, errors.New("NETWORK_RECORDING_ARCHIVE_MISMATCH")
		}
		raw, _, release, err := n.Evidence.ReadOwned(read, recording.ArchiveEvidenceID, workspace)
		if err != nil {
			return nil, err
		}
		defer release()
		if digest.Hash(raw) != recording.ArchiveHash {
			return nil, errors.New("NETWORK_RECORDING_ARCHIVE_MISMATCH")
		}
		// The evidence reader owns wire bytes. Charge the decoded archive and
		// its strings separately until its fixed membership has been consumed.
		if len(raw) > contracts.MaxWorkspaceCaptureMemoryBytes/2 || !n.ruleMemory.acquire(workspace, len(raw)*2) {
			return nil, errRuleMemory
		}
		defer n.ruleMemory.release(workspace, len(raw)*2)
		var archive contracts.NetworkRecordingArchive
		if err := contracts.DecodeJSON(raw, &archive); err != nil {
			return nil, err
		}
		if err := contracts.Validate("NetworkRecordingArchive", archive); err != nil {
			return nil, err
		}
		if archive.Kind != "vilox-network-observation" || archive.Version != 1 || archive.RecordingID != recordingID || archive.BindingID != bindingID || archive.AttemptID != recording.AttemptID || int64(len(archive.Entries)) != recording.Count {
			return nil, errors.New("NETWORK_RECORDING_ARCHIVE_MISMATCH")
		}
		seen := map[string]bool{}
		retainedBytes := 0
		for _, entry := range archive.Entries {
			flow := entry.Flow
			if flow.BindingID != bindingID || flow.SessionID != binding.Info.SessionID || flow.DeviceID != binding.Info.DeviceID || flow.Generation != binding.Info.Revision || seen[flow.FlowID] || flow.Lifecycle != "closed" || !flow.RequestComplete || flow.Incomplete || flow.Truncated || flow.Error != "" {
				return nil, errors.New("NETWORK_RECORDING_ARCHIVE_MISMATCH")
			}
			seen[flow.FlowID] = true
			// Verify the original request bytes even for metadata-only matches;
			// closed queries must not turn a damaged source into an exact count.
			value, err := n.evaluateRequest(read, workspace, flow, plan, &contracts.NetworkCaptureDecode{Format: "base64"}, true)
			if err != nil {
				return nil, err
			}
			if value.pending {
				return nil, errors.New("NETWORK_RECORDING_ARCHIVE_MISMATCH")
			}
			if value.matched {
				encoded, err := json.Marshal(value.request)
				if err != nil {
					return nil, err
				}
				retainedBytes += len(encoded)
				if retainedBytes > contracts.RPCResponseBytes {
					return nil, errors.New("NETWORK_REQUEST_RESULT_TOO_LARGE")
				}
				result.Requests = append(result.Requests, value.request)
			}
		}
		result.Count, result.Complete = int64(len(result.Requests)), true
		return nil, nil
	})
	if err == nil {
		var encoded []byte
		encoded, err = json.Marshal(result)
		if err == nil && len(encoded) > contracts.RPCResponseBytes {
			err = errors.New("NETWORK_REQUEST_RESULT_TOO_LARGE")
		}
	}
	return result, err
}
