package orchestrator

import (
	"context"
	"errors"
	"sync"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/errs"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/store"
)

const stepTerminalEvent = "attempt.step_terminal"

type authoredStepBoundary struct{}
type authoredStepContext struct{}

// Returned describes the RPC boundary, not the business effect or an assertion
// verdict. Original input settlements remain the authority for physical effects.
type stepTerminalFact struct {
	RunID        string   `json:"runId"`
	AttemptID    string   `json:"attemptId"`
	DeviceID     string   `json:"deviceId"`
	StepID       string   `json:"stepId"`
	Ordinal      int64    `json:"ordinal"`
	Operation    string   `json:"operation"`
	StartedAt    string   `json:"startedAt"`
	FinishedAt   string   `json:"finishedAt"`
	Status       string   `json:"status"`
	ErrorCode    string   `json:"errorCode,omitempty"`
	InputRefs    []string `json:"inputRefs"`
	EvidenceRefs []string `json:"evidenceRefs"`
}

type authoredStep struct {
	mu        sync.Mutex
	workspace string
	fact      stepTerminalFact
	owner     *attemptStepTrace
}

type attemptStepTrace struct {
	mu       sync.Mutex
	expected int64
	durable  int64
	failed   int64
	pending  []*evidence.ObservationReceipt
}

type stepTraceSummary struct {
	Expected int64 `json:"expectedSteps"`
	Durable  int64 `json:"durableSteps"`
	Failed   int64 `json:"failedSteps"`
	Pending  int64 `json:"pendingSteps"`
}

func (s *attemptStepTrace) reapLocked() {
	pending := s.pending[:0]
	for _, receipt := range s.pending {
		completed, err := receipt.Result()
		if !completed {
			pending = append(pending, receipt)
		} else if err != nil {
			s.failed++
		} else {
			s.durable++
		}
	}
	clear(s.pending[len(pending):])
	s.pending = pending
}

func (s *attemptStepTrace) summaryLocked() stepTraceSummary {
	return stepTraceSummary{Expected: s.expected, Durable: s.durable, Failed: s.failed, Pending: s.expected - s.durable - s.failed}
}

func (o *Orchestrator) beginAuthoredStep(ctx context.Context, workspace string, attempt contracts.Attempt, operation string) (context.Context, *authoredStep) {
	if boundary, _ := ctx.Value(authoredStepBoundary{}).(bool); !boundary || operation == "debug.checkpoint" {
		return ctx, nil
	}
	startedAt := store.Now()
	value, _ := o.stepTraces.LoadOrStore(attempt.AttemptID, &attemptStepTrace{})
	owner := value.(*attemptStepTrace)
	owner.mu.Lock()
	owner.reapLocked()
	owner.expected++
	ordinal := owner.expected
	owner.mu.Unlock()
	step := &authoredStep{workspace: workspace, owner: owner, fact: stepTerminalFact{
		RunID: attempt.RunID, AttemptID: attempt.AttemptID, DeviceID: attempt.DeviceID,
		StepID: store.ID("step"), Ordinal: ordinal, Operation: publicStepOperation(operation), StartedAt: startedAt,
		InputRefs: []string{}, EvidenceRefs: []string{},
	}}
	// The recursive visual-input implementation keeps this reference collector,
	// while the consumed boundary prevents a second author step.
	ctx = context.WithValue(ctx, authoredStepBoundary{}, false)
	return context.WithValue(ctx, authoredStepContext{}, step), step
}

func (o *Orchestrator) finishAuthoredStep(ctx context.Context, step *authoredStep, result any, operationErr error) {
	finishedAt := store.Now()
	step.mu.Lock()
	step.addResultLocked(result)
	step.fact.FinishedAt = finishedAt
	step.fact.Status = "returned"
	if operationErr != nil {
		step.fact.Status = "error"
		if errors.Is(operationErr, context.Canceled) || errs.HasCode(operationErr, "ATTEMPT_CANCELLED") {
			step.fact.Status = "cancelled"
		}
		step.fact.ErrorCode = errs.CodeOf(operationErr)
		if step.fact.ErrorCode == "" {
			step.fact.ErrorCode = "OPERATION_FAILED"
		}
	}
	fact := step.fact
	fact.InputRefs = append([]string{}, fact.InputRefs...)
	fact.EvidenceRefs = append([]string{}, fact.EvidenceRefs...)
	step.mu.Unlock()

	owner := step.owner
	owner.mu.Lock()
	defer owner.mu.Unlock()
	owner.reapLocked()
	if o.Evidence == nil {
		owner.failed++
		return
	}
	// Cancellation of the author cannot erase a terminal fact. This bounded,
	// nonwaiting admission does not retry or change the operation's return value.
	receipt, err := o.Evidence.EnqueueObservation(context.WithoutCancel(ctx), step.workspace, nil, []store.EventData{{
		Workspace: step.workspace, Kind: stepTerminalEvent, Subject: fact.AttemptID, Data: fact,
	}})
	if err != nil {
		owner.failed++
		return
	}
	owner.pending = append(owner.pending, receipt)
}

// addAttemptEvidence calls this only after the exact references belong to this
// attempt. It also covers refs created before an operation returns an error.
func recordStepEvidence(ctx context.Context, workspace, attemptID string, refs []string) {
	step, _ := ctx.Value(authoredStepContext{}).(*authoredStep)
	if step == nil || step.workspace != workspace || step.fact.AttemptID != attemptID {
		return
	}
	step.mu.Lock()
	defer step.mu.Unlock()
	step.fact.EvidenceRefs = appendStepRefs(step.fact.EvidenceRefs, refs...)
}

func appendStepRefs(target []string, refs ...string) []string {
	for _, ref := range refs {
		if ref != "" && !contains(target, ref) {
			target = append(target, ref)
		}
	}
	return target
}

func (s *authoredStep) addInputLocked(input contracts.NativeInput) {
	if input.OwnerID == s.fact.RunID && input.AttemptID == s.fact.AttemptID && input.DeviceID == s.fact.DeviceID {
		s.fact.InputRefs = appendStepRefs(s.fact.InputRefs, input.InputID)
	}
}

// Enumerate trusted Engine DTOs, never serialize or recursively search arbitrary
// backend/model/SDK values for similarly named keys.
func (s *authoredStep) addResultLocked(result any) {
	switch result := result.(type) {
	case contracts.NativeInput:
		s.addInputLocked(result)
	case contracts.NativeOperationOutcome:
		s.fact.InputRefs = appendStepRefs(s.fact.InputRefs, result.InputRefs...)
		s.fact.EvidenceRefs = appendStepRefs(s.fact.EvidenceRefs, result.EvidenceRefs...)
	case contracts.AppSDKCallResult:
		s.addInputLocked(result.Input)
	case contracts.GoalResult:
		for _, input := range result.Inputs {
			s.addInputLocked(input)
		}
		s.fact.EvidenceRefs = appendStepRefs(s.fact.EvidenceRefs, result.EvidenceRefs...)
	case contracts.Observation:
		s.fact.EvidenceRefs = appendStepRefs(s.fact.EvidenceRefs, result.TreeRef, result.ScreenshotRef)
	case contracts.NativeReadResult:
		s.fact.EvidenceRefs = appendStepRefs(s.fact.EvidenceRefs, result.EvidenceRefs...)
	case contracts.CheckResult:
		s.fact.EvidenceRefs = appendStepRefs(s.fact.EvidenceRefs, result.EvidenceRefs...)
	case contracts.NetworkRequestResult:
		for _, request := range result.Requests {
			s.fact.EvidenceRefs = appendStepRefs(s.fact.EvidenceRefs, request.EvidenceRefs...)
		}
		if result.Check != nil {
			s.fact.EvidenceRefs = appendStepRefs(s.fact.EvidenceRefs, result.Check.EvidenceRefs...)
		}
	case contracts.NetworkCapturedRequest:
		s.fact.EvidenceRefs = appendStepRefs(s.fact.EvidenceRefs, result.EvidenceRefs...)
	case contracts.NetworkFlowDecodeResult:
		s.fact.EvidenceRefs = appendStepRefs(s.fact.EvidenceRefs, result.EvidenceID)
	case contracts.EvidenceItem:
		s.fact.EvidenceRefs = appendStepRefs(s.fact.EvidenceRefs, result.EvidenceID)
	case map[string]any:
		// artifact.attach returns this Engine-created envelope. Other maps may
		// be arbitrary backend/model data and cannot contribute references.
		if s.fact.Operation == "artifact.attach" {
			ref, _ := result["evidenceId"].(string)
			s.fact.EvidenceRefs = appendStepRefs(s.fact.EvidenceRefs, ref)
		}
	}
}

func (o *Orchestrator) drainStepTrace(ctx context.Context, attemptID string) (stepTraceSummary, error) {
	value, exists := o.stepTraces.Load(attemptID)
	if !exists {
		return stepTraceSummary{}, nil
	}
	owner := value.(*attemptStepTrace)
	owner.mu.Lock()
	owner.reapLocked()
	pending := append([]*evidence.ObservationReceipt(nil), owner.pending...)
	owner.mu.Unlock()
	for _, receipt := range pending {
		if err := receipt.Wait(ctx); err != nil && ctx.Err() != nil {
			break
		}
	}
	owner.mu.Lock()
	owner.reapLocked()
	summary := owner.summaryLocked()
	owner.mu.Unlock()
	if summary.Pending != 0 {
		return summary, errors.New("STEP_TRACE_DRAIN_UNRESOLVED")
	}
	if summary.Failed != 0 {
		return summary, errors.New("STEP_TRACE_INCOMPLETE")
	}
	return summary, nil
}

// Operation labels come from the canonical method catalog, so an invalid direct
// internal call cannot turn arbitrary operation text into trace metadata.
var stepOperations = sync.OnceValue(func() map[string]bool {
	schema := contracts.MethodSchema("attempt.op")
	definitions, _ := schema["$defs"].(map[string]any)
	request, _ := definitions["AttemptOperationRequest"].(map[string]any)
	branches, _ := request["oneOf"].([]any)
	names := map[string]bool{}
	for _, branch := range branches {
		ref, _ := branch.(map[string]any)["$ref"].(string)
		const prefix = "#/$defs/"
		if len(ref) <= len(prefix) || ref[:len(prefix)] != prefix {
			continue
		}
		definition, _ := definitions[ref[len(prefix):]].(map[string]any)
		properties, _ := definition["properties"].(map[string]any)
		operation, _ := properties["operation"].(map[string]any)
		if name, _ := operation["const"].(string); name != "" {
			names[name] = true
		}
	}
	return names
})

func publicStepOperation(operation string) string {
	if stepOperations()[operation] {
		return operation
	}
	return "unknown"
}

func (o *Orchestrator) sealStepTrace(attemptID string) (stepTraceSummary, error) {
	ctx, cancel := context.WithTimeout(context.Background(), attemptOperationDrainTimeout)
	defer cancel()
	return o.drainStepTrace(ctx, attemptID)
}
