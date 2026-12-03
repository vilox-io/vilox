package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"dev.vilox/engine/internal/contracts"
)

// All dynamic network work stays on the attempt's existing binding. It cannot
// claim a manual listener, mutate another attempt, or relabel author values as
// proxy evidence.
func (o *Orchestrator) networkRuntime(ctx context.Context, w contracts.Workspace, a contracts.Attempt, operation string, params map[string]any) (any, error) {
	if a.BindingID == "" {
		return nil, errors.New("NETWORK_BINDING_REQUIRED")
	}
	var result any
	var request *contracts.AttemptNetRequestParams
	var refs []string
	var err error
	switch operation {
	case "net.observe":
		var q contracts.AttemptNetObserveParams
		if err = contracts.Validate("AttemptNetObserveParams", params); err == nil {
			err = decodeOperationParams(params, &q)
		}
		if err == nil {
			var value contracts.NetworkRequestObservation
			value, err = o.Net.ObserveAttempt(ctx, w.WorkspaceID, a.BindingID, q)
			result = value
			for _, captured := range value.Requests {
				refs = append(refs, captured.EvidenceRefs...)
			}
		}
	case "net.record.start":
		var q contracts.AttemptNetRecordStartParams
		if err = contracts.Validate("AttemptNetRecordStartParams", params); err == nil {
			err = decodeOperationParams(params, &q)
		}
		if err == nil {
			return o.Net.StartAttemptRecording(ctx, w.WorkspaceID, a.BindingID, q)
		}
	case "net.record.stop":
		var q contracts.AttemptNetRecordStopParams
		if err = contracts.Validate("AttemptNetRecordStopParams", params); err == nil {
			err = decodeOperationParams(params, &q)
		}
		if err == nil {
			value, stopErr := o.Net.StopAttemptRecording(ctx, w.WorkspaceID, a.BindingID, q)
			if stopErr != nil {
				return nil, stopErr
			}
			refs := append([]string{}, value.EvidenceRefs...)
			if value.ArchiveEvidenceID != "" {
				refs = append(refs, value.ArchiveEvidenceID)
			}
			if value.Replay != nil && value.Replay.Status == "available" {
				refs = append(refs, value.Replay.ArchiveEvidenceID)
			}
			if err := o.addAttemptEvidence(ctx, w.WorkspaceID, a.AttemptID, refs); err != nil {
				return nil, err
			}
			return value, nil
		}
	case "net.replay":
		var q contracts.AttemptNetReplayParams
		if err = contracts.Validate("AttemptNetReplayParams", params); err == nil {
			err = decodeOperationParams(params, &q)
		}
		if err == nil {
			var raw []byte
			raw, err = o.FrozenAsset(ctx, w.WorkspaceID, a, q.AssetPath)
			if err == nil {
				return o.Net.ReplayAttempt(ctx, w.WorkspaceID, a.BindingID, raw)
			}
		}
	case "net.mock":
		var q contracts.AttemptNetMockParams
		if err = contracts.Validate("AttemptNetMockParams", params); err == nil {
			err = decodeOperationParams(params, &q)
		}
		if err == nil {
			// Registration, effective version and rule history commit before the
			// rule becomes visible. Return that receipt directly: a second capture
			// write must not hide a successful registration and its stop handle.
			return o.Net.RegisterAttemptMock(ctx, w.WorkspaceID, a.BindingID, q)
		}
	case "net.unmock":
		var q contracts.AttemptNetUnmockParams
		if err = contracts.Validate("AttemptNetUnmockParams", params); err == nil {
			err = decodeOperationParams(params, &q)
		}
		if err == nil {
			return o.Net.RemoveAttemptMock(ctx, w.WorkspaceID, a.BindingID, q)
		}
	case "net.request":
		var q contracts.AttemptNetRequestParams
		if err = contracts.Validate("AttemptNetRequestParams", params); err == nil {
			err = decodeOperationParams(params, &q)
		}
		if err == nil {
			var value contracts.NetworkRequestResult
			value, err = o.Net.RequestAttempt(ctx, w.WorkspaceID, a.BindingID, q)
			result, request = value, &q
			if value.Window != nil {
				refs = append(refs, value.Window.EvidenceRefs...)
			}
			for _, captured := range value.Requests {
				refs = append(refs, captured.EvidenceRefs...)
			}
		}
	case "net.capture":
		var q contracts.AttemptNetCaptureParams
		if err = contracts.Validate("AttemptNetCaptureParams", params); err == nil {
			err = decodeOperationParams(params, &q)
		}
		if err == nil {
			var value contracts.NetworkCapturedRequest
			value, err = o.Net.CaptureAttempt(ctx, w.WorkspaceID, a.BindingID, q)
			result, refs = value, value.EvidenceRefs
		}
	default:
		return nil, errors.New("UNKNOWN_OPERATION")
	}
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	// Capture the exact matcher and result together, including any recording's
	// closed membership window. A verdict is committed by recordCheck below.
	data, err := json.Marshal(map[string]any{"operation": operation, "params": params, "bindingId": a.BindingID, "result": result})
	if err != nil {
		return nil, err
	}
	item, release, err := o.Evidence.PutPinned(ctx, w.WorkspaceID, "network_request", data)
	if err != nil {
		return nil, err
	}
	defer release()
	refs = append(refs, item.EvidenceID)
	if request != nil && request.ObligationID != "" {
		value := result.(contracts.NetworkRequestResult)
		status, strength := "unverified", "route-only"
		if len(value.Requests) > 0 {
			verified := true
			for _, captured := range value.Requests {
				verified = verified && captured.Flow.AppIdentity == "verified"
			}
			if verified {
				strength = "target-app"
			}
		}
		if request.Times == nil {
			// Proven positive matches stand on their own evidence; Complete
			// still describes coverage of the entire observed range.
			if value.Count > 0 {
				status = "pass"
			} else if value.Complete {
				status = "fail"
			}
		} else if value.Window != nil && value.Complete {
			status = "fail"
			if value.Count == *request.Times {
				status = "pass"
			}
		}
		message := fmt.Sprintf("%d matching requests observed at %s; complete=%t", value.Count, value.ReadAt, value.Complete)
		if window := value.Window; window != nil {
			message = fmt.Sprintf("%d matching requests in closed recording %s, first-publication sequence (%d, %d]; read at %s; complete=%t", value.Count, window.RecordingID, window.AfterSeq, window.ThroughSeq, value.ReadAt, value.Complete)
		} else if request.Times != nil {
			message += "; exact count unverified without a closed recording window"
		}
		if status == "fail" {
			flows, err := o.Net.BindingFlows(ctx, w.WorkspaceID, a.BindingID)
			if err != nil {
				return nil, err
			}
			message, err = o.networkCheckFailureMessage(ctx, w, a, len(flows), message)
			if err != nil {
				return nil, err
			}
		}
		check, err := o.recordCheck(ctx, w, a, request.ObligationID, "network", strength, status, refs,
			message, executedCheckRequest{operation, params})
		if err != nil {
			return nil, err
		}
		value.Check = &check
		return value, nil
	}
	if err = o.addAttemptEvidence(ctx, w.WorkspaceID, a.AttemptID, refs); err != nil {
		return nil, err
	}
	return result, nil
}
