package netplane

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strconv"

	"dev.vilox/engine/internal/contracts"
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
	var admitted attemptRecording
	_, err = n.DB.GetInWorkspace(ctx, "network_recording", recordingID, workspace, &admitted)
	if err == nil && (admitted.RecordingID != recordingID || admitted.WorkspaceID != workspace || admitted.BindingID != bindingID || admitted.AttemptID != binding.Info.AttemptID) {
		err = errors.New("NETWORK_RECORDING_OWNER_MISMATCH")
	}
	if err == nil && admitted.State != "cancelled" && ((admitted.State != "complete" && admitted.State != "incomplete") || admitted.ThroughSeq == nil) {
		err = errors.New("NETWORK_RECORDING_NOT_CLOSED")
	}
	binding.admission.Unlock()
	if err != nil {
		return result, err
	}
	readCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(binding.ctx, cancel)
	defer stop()
	// Membership stays closed, but source retirement facts can arrive after
	// Stop. Import the original producer's finite journal before evaluating
	// those facts at the new read snapshot; a later concurrent gap stays a gap.
	var coverageKnowledgeThrough, coverageProofThrough int64
	if admitted.State != "cancelled" {
		hostBoundary, isHost, err := n.recordingHostSourceBoundary(readCtx, workspace, admitted)
		if err != nil {
			return result, err
		}
		if isHost {
			if hostBoundary.KnowledgeThrough <= 0 || hostBoundary.ProofThrough < hostBoundary.KnowledgeThrough || hostBoundary.ReleaseThrough == 0 {
				return result, errors.New("NETWORK_RECORDING_SOURCE_BOUNDARY_INVALID")
			}
			coverageKnowledgeThrough, coverageProofThrough = hostBoundary.KnowledgeThrough, hostBoundary.ProofThrough
		} else {
			err = n.SyncAttemptCapture(readCtx, workspace, bindingID)
		}
		if err != nil {
			return result, err
		}
	}
	live, _, err := n.lockAttemptBinding(readCtx, workspace, bindingID)
	if err != nil {
		return result, err
	}
	live.admission.Unlock()
	if live != binding {
		return result, errors.New("NETWORK_FACT_BINDING_MISMATCH")
	}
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
		if recording.State == "cancelled" {
			return nil, nil
		}
		if (recording.State != "complete" && recording.State != "incomplete") || recording.ThroughSeq == nil {
			return nil, errors.New("NETWORK_RECORDING_NOT_CLOSED")
		}
		// The recording archive owns complete exchanges. Request counting owns
		// this same fixed first-publication window, including original request
		// bytes whose response may have failed or remained incomplete.
		original, err := compileRulePlan(read, n.ruleMemory, workspace, []Rule{requestMatchRule(recording.Match)})
		if err != nil {
			return nil, err
		}
		defer original.close()
		type member struct {
			request contracts.NetworkCapturedRequest
			order   int64
		}
		membershipWindow, releaseMembership, membershipErr := n.recordingMembershipWindow(read, workspace, recording, coverageKnowledgeThrough, coverageProofThrough)
		if membershipErr != nil {
			return nil, membershipErr
		}
		defer releaseMembership()
		members := []member{}
		retainedBytes := 0
		pending := false
		var cursor int64
		for {
			changes, next, more, err := n.recordingFlowChanges(read, workspace, bindingID, cursor, coverageKnowledgeThrough, 100)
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
					// Unknown membership is a coverage gap only for traffic
					// that can still satisfy the frozen matcher. A durable
					// method/URL/query/header nonmatch makes the flow irrelevant
					// to this recording even when its byte-cut membership is not
					// provable.
					nonmatch, evaluateErr := n.evaluateRequest(read, workspace, flow, original, nil, false)
					if evaluateErr != nil {
						return nil, evaluateErr
					}
					if nonmatch.metadataNonmatch {
						continue
					}
					pending = true
				}
				if !includedMember {
					continue
				}

				if flow.BindingID != bindingID || flow.SessionID != binding.Info.SessionID || flow.DeviceID != binding.Info.DeviceID || flow.Generation != binding.Info.Revision {
					return nil, errors.New("NETWORK_FACT_BINDING_MISMATCH")
				}
				included, err := n.evaluateRequest(read, workspace, flow, original, &contracts.NetworkCaptureDecode{Format: "base64"}, true)
				if err != nil {
					return nil, err
				}
				pending = pending || included.pending
				if !included.matched {
					continue
				}
				value, err := n.evaluateRequest(read, workspace, flow, plan, &contracts.NetworkCaptureDecode{Format: "base64"}, true)
				if err != nil {
					return nil, err
				}
				pending = pending || value.pending
				if value.matched {
					encoded, err := json.Marshal(value.request)
					if err != nil {
						return nil, err
					}
					retainedBytes += len(encoded)
					if retainedBytes > contracts.RPCResponseBytes {
						return nil, errors.New("NETWORK_REQUEST_RESULT_TOO_LARGE")
					}
					members = append(members, member{request: value.request, order: change.Order})
				}
			}
			cursor = next
			if !more {
				break
			}
		}
		sort.Slice(members, func(i, j int) bool { return members[i].order < members[j].order })
		for _, member := range members {
			result.Requests = append(result.Requests, member.request)
		}
		var coverage requestCoverage
		if membershipWindow != nil {
			coverage, err = n.requestVerifiedRecordingWindowCoverage(read, workspace, recording, membershipWindow, original)
		} else {
			knowledgeThrough := coverageKnowledgeThrough
			if knowledgeThrough == 0 {
				seq, seqErr := n.DB.Seq(read)
				if seqErr != nil {
					return nil, seqErr
				}
				var parseErr error
				knowledgeThrough, parseErr = strconv.ParseInt(seq, 10, 64)
				if parseErr != nil {
					return nil, parseErr
				}
			}
			coverage, err = n.requestClosedRecordingCoverage(read, workspace, recording, knowledgeThrough, coverageProofThrough, original)
		}
		if err != nil {
			return nil, err
		}
		refs := map[string]bool{}
		for _, ref := range append(result.Window.EvidenceRefs, coverage.EvidenceRefs...) {
			refs[ref] = true
		}
		for _, request := range result.Requests {
			for _, ref := range request.EvidenceRefs {
				refs[ref] = true
			}
		}
		result.Window.EvidenceRefs = []string{}
		for ref := range refs {
			result.Window.EvidenceRefs = append(result.Window.EvidenceRefs, ref)
		}
		sort.Strings(result.Window.EvidenceRefs)
		result.Count, result.Complete = int64(len(result.Requests)), !pending && !coverage.Gap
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
