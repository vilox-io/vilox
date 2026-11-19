package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"sort"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

type CaseResult struct {
	CellID             string                      `json:"cellId"`
	Platform           string                      `json:"platform"`
	RuntimeKind        string                      `json:"runtimeKind"`
	RequiredDeviceID   string                      `json:"requiredDeviceId,omitempty"`
	TestID             string                      `json:"testId"`
	Title              string                      `json:"title"`
	DeviceID           string                      `json:"deviceId,omitempty"`
	Applicable         bool                        `json:"applicable"`
	Status             string                      `json:"status"`
	Verdict            contracts.Verdict           `json:"verdict"`
	PreparationFailure *contracts.RunDeviceFailure `json:"preparationFailure,omitempty"`
}

func caseResults(r contracts.Run, plan RunPlan, attempts []contracts.Attempt) []CaseResult {
	out := []CaseResult{}
	for _, cell := range plan.Cells {
		assignment, _ := assignmentFor(r, cell.CellID)
		result := CaseResult{CellID: cell.CellID, RequiredDeviceID: cell.RequiredDeviceID, Platform: cell.Platform, RuntimeKind: cell.RuntimeKind, TestID: cell.TestID, Title: cell.Title, DeviceID: assignment.DeviceID, Applicable: cell.Applicable}
		if !cell.Applicable {
			result.Status = "skip"
			result.Verdict = contracts.Verdict{Headline: "incomplete", ExitCode: 3, Reasons: []string{"platform_not_applicable"}, Flags: []string{}}
		} else {
			chain := []contracts.Attempt{}
			for _, attempt := range attempts {
				if attempt.CellID == cell.CellID {
					chain = append(chain, attempt)
				}
			}
			sort.Slice(chain, func(i, j int) bool { return chain[i].Index < chain[j].Index })
			result.Status = "finished"
			result.Verdict = FoldRetry(chain, r.AllowFlaky)
			if len(chain) == 0 {
				result.Status = "not_started"
				reason := "not_started"
				if !r.CancelRequested && assignment.Reason == contracts.DeviceStoppedForRecovery {
					reason = contracts.DeviceStoppedForRecovery
				} else if !r.CancelRequested && assignment.State == "pending" && assignment.DeviceID == "" {
					reason = "waiting_for_device_assignment"
				} else if r.CancelRequested || contains(r.CancelledDeviceIDs, assignment.DeviceID) || assignment.Reason == "device_cancelled_before_start" {
					reason = "cancelled_before_start"
					result.Verdict.Flags = []string{"cancelled"}
				} else if assignment.DeviceID == "" {
					reason = "waiting_for_device_assignment"
				} else if r.Lifecycle == "host_interrupted" {
					reason = "host_interrupted_before_start"
				} else {
					for _, failure := range r.DeviceFailures {
						if failure.DeviceID == assignment.DeviceID {
							result.PreparationFailure = &failure
							reason = "prepare_failed"
							break
						}
					}
				}
				result.Verdict.Reasons = []string{reason}
			} else if chain[len(chain)-1].SealedAt == "" {
				result.Status = "running"
			}
		}
		out = append(out, result)
	}
	return out
}

func matrixVerdict(results []CaseResult) contracts.Verdict {
	values := []contracts.Verdict{}
	for _, result := range results {
		if result.Applicable {
			values = append(values, result.Verdict)
		}
	}
	if len(values) == 0 {
		return contracts.Verdict{Headline: "incomplete", ExitCode: 3, Reasons: []string{"all_skipped"}, Flags: []string{}}
	}
	return Aggregate(values)
}
func (o *Orchestrator) Details(ctx context.Context, workspace, runID string) (any, error) {
	value, seq, err := o.Store.Snapshot(ctx, func(ctx context.Context) (any, error) {
		return o.details(ctx, workspace, runID)
	})
	if err != nil {
		return nil, err
	}
	result := value.(map[string]any)
	result["asOf"] = seq
	return result, nil
}

func (o *Orchestrator) details(ctx context.Context, workspace, runID string) (any, error) {
	run, e := o.Status(ctx, workspace, runID)
	if e != nil {
		return nil, e
	}
	attempts := []contracts.Attempt{}
	inputs, e := o.Authority.Inputs(ctx, runID)
	if e != nil {
		return nil, e
	}
	for _, id := range run.AttemptIDs {
		var attempt contracts.Attempt
		if _, e = o.Store.Get(ctx, "attempt", id, &attempt); e != nil {
			return nil, e
		}
		if attempt.SealedAt == "" {
			attempt.Inputs = []contracts.NativeInput{}
			for _, input := range inputs {
				if input.AttemptID == id {
					attempt.Inputs = append(attempt.Inputs, input)
				}
			}
			attempt.Cleanup = []contracts.ResourceClosure{}
			closures, err := o.Store.ListOwned(ctx, "closure", workspace, id)
			if err != nil {
				return nil, err
			}
			for _, raw := range closures {
				var closure contracts.ResourceClosure
				if e = json.Unmarshal(raw, &closure); e != nil {
					return nil, e
				}
				if closure.OwnerID == id {
					attempt.Cleanup = append(attempt.Cleanup, closure)
				}
			}
		}
		attempts = append(attempts, attempt)
	}
	matrix := []CaseResult{}
	if run.Kind != "exploration" {
		plan, err := o.runPlan(ctx, run)
		if err != nil {
			return nil, err
		}
		matrix = caseResults(run, plan, attempts)
	}
	goals, err := o.runGoals(ctx, workspace, run, attempts)
	if err != nil {
		return nil, err
	}
	recoveryTargets, err := o.runDeviceRecoveryTargets(ctx, run)
	if err != nil {
		return nil, err
	}
	return map[string]any{"run": run, "attempts": attempts, "matrix": matrix, "goals": goals, "deviceRecoveryTargets": recoveryTargets}, nil
}

// The snapshot only offers recovery for a present device with this run's
// stopped lane still holding it. Reset checks the exact hold again on dispatch.
func (o *Orchestrator) runDeviceRecoveryTargets(ctx context.Context, run contracts.Run) ([]contracts.RunDeviceRecoveryTarget, error) {
	targets := []contracts.RunDeviceRecoveryTarget{}
	if run.SealedAt != "" || run.CancelRequested || run.Kind == "exploration" {
		return targets, nil
	}
	for _, id := range run.DeviceIDs {
		device, err := o.Authority.Device(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !device.Fenced || device.HoldID == "" || device.PreparationID == "" || device.SessionID == "" || device.Presence.Status != "present" {
			continue
		}
		var hold contracts.Hold
		if _, err := o.Store.GetInWorkspace(ctx, "hold", device.HoldID, run.WorkspaceID, &hold); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				continue
			}
			return nil, err
		}
		if hold.HoldID != device.HoldID || hold.DeviceID != id || hold.WorkspaceID != run.WorkspaceID || hold.OwnerKind != "run" ||
			hold.OwnerID != run.RunID || hold.State == "released" || hold.SessionID != device.SessionID || hold.Epoch != device.Epoch {
			continue
		}
		closed, err := o.Authority.RunDeviceExecutionClosed(ctx, hold)
		if err != nil {
			return nil, err
		}
		if closed {
			targets = append(targets, contracts.RunDeviceRecoveryTarget{DeviceID: id, HoldID: hold.HoldID})
		}
	}
	return targets, nil
}
