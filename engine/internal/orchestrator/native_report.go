package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"errors"
	"sort"
)

// Admission records the exact managed holders before install or author input.
// The report freezes these relations; current workspace/device ownership cannot
// substitute for the original run's execution scope after release or restart.
type RunNativeHold struct {
	HoldID   string `json:"holdId"`
	DeviceID string `json:"deviceId"`
	Epoch    string `json:"epoch"`
}

type RunNativeScope struct {
	RunID       string          `json:"runId"`
	WorkspaceID string          `json:"workspaceId"`
	Holds       []RunNativeHold `json:"holds"`
}

type NativeInputOrigin struct {
	InputID   string `json:"inputId"`
	RunID     string `json:"runId"`
	HoldID    string `json:"holdId"`
	DeviceID  string `json:"deviceId"`
	AttemptID string `json:"attemptId,omitempty"`
	Purpose   string `json:"purpose"`
}

type NativeRetryLink struct {
	AttemptID         string `json:"attemptId"`
	PreviousAttemptID string `json:"previousAttemptId"`
	BaselineInputID   string `json:"baselineInputId,omitempty"`
	Reason            string `json:"reason"`
	TestID            string `json:"testId"`
	DeviceID          string `json:"deviceId"`
}

func emptyNativeScope(run contracts.Run) RunNativeScope {
	return RunNativeScope{RunID: run.RunID, WorkspaceID: run.WorkspaceID, Holds: []RunNativeHold{}}
}

func (o *Orchestrator) recordRunHold(ctx context.Context, run contracts.Run, hold contracts.Hold) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if hold.OwnerKind != "run" || hold.OwnerID != run.RunID || hold.WorkspaceID != run.WorkspaceID || !contains(run.DeviceIDs, hold.DeviceID) || hold.HoldID == "" || hold.Epoch == "" {
		return errors.New("RUN_NATIVE_HOLD_SCOPE_MISMATCH")
	}
	var scope RunNativeScope
	revision, err := o.Store.Get(ctx, "run_native_scope", run.RunID, &scope)
	if err != nil {
		return err
	}
	if scope.RunID != run.RunID || scope.WorkspaceID != run.WorkspaceID {
		return errors.New("RUN_NATIVE_SCOPE_MISMATCH")
	}
	for _, existing := range scope.Holds {
		if existing.HoldID == hold.HoldID {
			if existing.DeviceID == hold.DeviceID && existing.Epoch == hold.Epoch {
				return nil
			}
			return errors.New("RUN_NATIVE_HOLD_CONFLICT")
		}
		if existing.DeviceID != hold.DeviceID {
			continue
		}
		// A lane may return to waiting before any attempt starts, or have
		// another never-started cell explicitly assigned after it closes.
		// Preserve every admission; only a formally released old holder can
		// precede a new holder for this device in the same run.
		previous, err := o.Authority.Hold(ctx, existing.HoldID, run.WorkspaceID)
		if err != nil {
			return err
		}
		if previous.HoldID != existing.HoldID || previous.OwnerKind != "run" || previous.OwnerID != run.RunID ||
			previous.DeviceID != existing.DeviceID || previous.Epoch != existing.Epoch || previous.State != "released" || previous.ReleaseProof == "" {
			return errors.New("RUN_NATIVE_HOLD_CONFLICT")
		}
		var closure contracts.ResourceClosure
		if _, err := o.Store.GetInWorkspace(ctx, "closure", existing.HoldID, run.WorkspaceID, &closure); err != nil {
			return err
		}
		if closure.ResourceID != existing.HoldID || closure.Kind != "device_hold" || closure.OwnerScope != "run" ||
			closure.OwnerID != run.RunID || closure.DeviceID != existing.DeviceID || closure.Status != "closed" || closure.ProofRef != previous.ReleaseProof {
			return errors.New("RUN_NATIVE_HOLD_CONFLICT")
		}
	}
	scope.Holds = append(scope.Holds, RunNativeHold{HoldID: hold.HoldID, DeviceID: hold.DeviceID, Epoch: hold.Epoch})
	sort.Slice(scope.Holds, func(i, j int) bool {
		if scope.Holds[i].DeviceID == scope.Holds[j].DeviceID {
			return scope.Holds[i].HoldID < scope.Holds[j].HoldID
		}
		return scope.Holds[i].DeviceID < scope.Holds[j].DeviceID
	})
	return o.Store.Batch(ctx, []store.Doc{{Kind: "run_native_scope", ID: run.RunID, Workspace: run.WorkspaceID, Value: scope, Expected: &revision}}, "run.native_holder_recorded", run.RunID, map[string]any{"holdId": hold.HoldID, "deviceId": hold.DeviceID})
}

func (o *Orchestrator) nativeReport(ctx context.Context, run contracts.Run, attempts []contracts.Attempt) (RunNativeScope, []contracts.NativeInput, []NativeInputOrigin, []NativeRetryLink, error) {
	var scope RunNativeScope
	if _, err := o.Store.Get(ctx, "run_native_scope", run.RunID, &scope); err != nil {
		return scope, nil, nil, nil, err
	}
	if scope.RunID != run.RunID || scope.WorkspaceID != run.WorkspaceID {
		return scope, nil, nil, nil, errors.New("RUN_NATIVE_SCOPE_MISMATCH")
	}
	holders := map[string]RunNativeHold{}
	for _, frozen := range scope.Holds {
		hold, err := o.Authority.Hold(ctx, frozen.HoldID, run.WorkspaceID)
		if err != nil {
			return scope, nil, nil, nil, err
		}
		if _, duplicate := holders[frozen.HoldID]; duplicate || hold.HoldID != frozen.HoldID || !contains(run.DeviceIDs, frozen.DeviceID) || hold.OwnerKind != "run" || hold.OwnerID != run.RunID || hold.DeviceID != frozen.DeviceID || hold.Epoch != frozen.Epoch {
			return scope, nil, nil, nil, errors.New("RUN_NATIVE_HOLD_SCOPE_MISMATCH")
		}
		holders[frozen.HoldID] = frozen
	}
	byAttempt := map[string]contracts.Attempt{}
	for _, attempt := range attempts {
		byAttempt[attempt.AttemptID] = attempt
	}
	inputs, err := o.Authority.Inputs(ctx, run.RunID)
	if err != nil {
		return scope, nil, nil, nil, err
	}
	sort.Slice(inputs, func(i, j int) bool {
		if inputs[i].CreatedAt == inputs[j].CreatedAt {
			return inputs[i].InputID < inputs[j].InputID
		}
		return inputs[i].CreatedAt < inputs[j].CreatedAt
	})
	origins := []NativeInputOrigin{}
	byInput := map[string]contracts.NativeInput{}
	for _, input := range inputs {
		hold, exists := holders[input.HoldID]
		if !exists || input.OwnerID != run.RunID || input.InputID == "" || input.DeviceID != hold.DeviceID || input.HoldID != hold.HoldID || input.Epoch != hold.Epoch {
			return scope, nil, nil, nil, errors.New("RUN_NATIVE_INPUT_SCOPE_MISMATCH")
		}
		reply := input.Execution
		hasReply := reply.RequestID != "" || reply.SessionID != "" || reply.Status != "" || reply.Act != nil
		if hasReply {
			if reply.RequestID != input.InputID || reply.SessionID == "" || reply.SessionID != input.SessionID ||
				reply.Act != nil && (reply.Act.ActionID != input.InputID || reply.Act.SessionID != input.SessionID) {
				return scope, nil, nil, nil, errors.New("RUN_NATIVE_INPUT_SCOPE_MISMATCH")
			}
		}
		purpose := "run"
		if input.Operation == "install" {
			purpose = "install"
		}
		if input.AttemptID != "" {
			attempt, exists := byAttempt[input.AttemptID]
			// A drained native read can close/reopen its session within this
			// attempt. AtStart records the initial session, while the managed
			// holder/epoch binds every original input and its actual reply session.
			if !exists || attempt.RunID != run.RunID || attempt.DeviceID != input.DeviceID || attempt.HoldID != hold.HoldID || attempt.EpochAtStart != input.Epoch {
				return scope, nil, nil, nil, errors.New("RUN_NATIVE_ATTEMPT_SCOPE_MISMATCH")
			}
			purpose = "attempt"
			if input.Operation == "reset" {
				purpose = "reset"
			}
		}
		origins = append(origins, NativeInputOrigin{InputID: input.InputID, RunID: run.RunID, HoldID: hold.HoldID, DeviceID: input.DeviceID, AttemptID: input.AttemptID, Purpose: purpose})
		byInput[input.InputID] = input
	}
	retries := []NativeRetryLink{}
	for _, attempt := range attempts {
		if attempt.PreviousAttemptID == "" {
			continue
		}
		previous, exists := byAttempt[attempt.PreviousAttemptID]
		if !exists || previous.RunID != run.RunID || previous.CellID != attempt.CellID || previous.AssignmentRevision != attempt.AssignmentRevision || previous.TestID != attempt.TestID || previous.DeviceID != attempt.DeviceID || previous.Index+1 != attempt.Index {
			return scope, nil, nil, nil, errors.New("RETRY_ATTEMPT_LINK_INVALID")
		}
		if attempt.RetryReason == "connection" {
			if !interruptedAttempt(previous) || previous.SessionIDAtStart == attempt.SessionIDAtStart {
				return scope, nil, nil, nil, errors.New("RETRY_SESSION_BOUNDARY_MISSING")
			}
		} else if attempt.RetryReason != "assertion" || previous.Verdict.Headline != "fail" {
			return scope, nil, nil, nil, errors.New("RETRY_REASON_INVALID")
		}
		if attempt.BaselineInputID != "" {
			reset, exists := byInput[attempt.BaselineInputID]
			if !exists || reset.Operation != "reset" || reset.AttemptID != attempt.AttemptID || reset.Settlement != "settled_ok" {
				return scope, nil, nil, nil, errors.New("RETRY_BASELINE_INVALID")
			}
		}
		retries = append(retries, NativeRetryLink{AttemptID: attempt.AttemptID, PreviousAttemptID: previous.AttemptID, BaselineInputID: attempt.BaselineInputID, Reason: attempt.RetryReason, TestID: attempt.TestID, DeviceID: attempt.DeviceID})
	}
	return scope, inputs, origins, retries, nil
}
