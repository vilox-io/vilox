package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/errs"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

// WebView transports retain the run as their authority owner, while their
// lifetime and closure receipts belong to exactly one attempt on one device.
func attemptCleanupResource(r contracts.Run, a contracts.Attempt, resource contracts.ResourceClosure) bool {
	return resource.OwnerID == a.AttemptID ||
		strings.HasPrefix(resource.Kind, "webview_") && resource.OwnerScope == "run" &&
			resource.OwnerID == r.RunID && resource.DeviceID == a.DeviceID && resource.Metadata["attemptId"] == a.AttemptID
}

type attemptNetwork struct {
	sessionID      string
	admissionError error
}

func (o *Orchestrator) runAttempt(ctx context.Context, r contracts.Run, def workersup.Definition, t workersup.ManifestTest, d contracts.Device, h contracts.Hold, network attemptNetwork, index int, previous, retryReason string, assignment contracts.RunCellAssignment) (contracts.Attempt, error) {
	obs, definitionErr := obligations(t)
	a := contracts.Attempt{CellID: assignment.CellID, AssignmentRevision: assignment.AssignmentRevision, AttemptID: store.ID("attempt"), RunID: r.RunID, TestID: t.TestID, DeviceID: d.DeviceID, Index: int64(index), HoldID: h.HoldID, EpochAtStart: h.Epoch, SessionIDAtStart: d.SessionID, PreviousAttemptID: previous, RetryReason: retryReason, Lifecycle: "running", Checks: []contracts.CheckResult{}, Obligations: obs, Inputs: []contracts.NativeInput{}, Cleanup: []contracts.ResourceClosure{}, EvidenceRefs: []string{}, EvidenceComplete: true, StartedAt: store.Now(), DefinitionHash: def.DefinitionHash}
	var preparationStage string
	var preparationError error
	workerDispatched := false
	failPreparation := func(stage string, cause error) {
		a.Lifecycle = "prepare_failed"
		if ctx.Err() != nil {
			a.Lifecycle = "cancelled"
		}
		preparationStage, preparationError = stage, cause
	}
	for _, v := range obs {
		strength := v.SourceStrength
		if strength == "" {
			strength = defaultStrength(v.Source)
		}
		a.Checks = append(a.Checks, contracts.CheckResult{ObligationID: v.ObligationID, Required: v.Required, Source: v.Source, SourceStrength: strength, Method: "deterministic", Status: "not_run", EvidenceRefs: []string{}})
	}
	if definitionErr != nil {
		a.Lifecycle = "definition_mismatch"
	}
	// Registration is atomic with the parent run, before network activation, tokens or worker launch.
	if err := o.registerAttempt(ctx, r, a); err != nil {
		if errs.HasCode(err, "RUN_ASSIGNMENT_CHANGED") {
			return contracts.Attempt{}, &authority.Error{Code: "RUN_ASSIGNMENT_CHANGED", NotAdmitted: true, Settlement: "not_sent"}
		}
		if ctx.Err() != nil || cancelledRegistration(err) {
			a.Lifecycle = "cancelled"
			a.Verdict = Verdict(a)
			return a, nil
		}
		return failedAttempt(a, "attempt_registration_failed"), nil
	}
	if ctx.Err() != nil {
		a.Lifecycle = "cancelled"
	}
	if a.Lifecycle == "running" {
		if err := o.recordAttemptDeviceSnapshot(ctx, r, a, d); err != nil {
			failPreparation("device.snapshot", err)
		} else if err := o.recordAttemptAppReceipt(ctx, r, a, d, frozenApp(def, d.Platform), t.Options.Reset[d.Platform] == "reinstall"); err != nil {
			failPreparation("app.receipt", err)
		}
	}

	if a.Lifecycle == "running" {
		for _, obligation := range obs {
			if obligation.Required && (obligation.Source == "ui" || obligation.Source == "visual") && d.Capabilities["observe"].Status != "available" {
				failPreparation("capabilities", errors.New("OBSERVATION_CAPABILITY_UNAVAILABLE"))
				break
			}
		}
	}
	if mode := t.Options.Reset[d.Platform]; a.Lifecycle == "running" && mode != "" {
		if d.Capabilities["reset."+mode].Status != "available" {
			failPreparation("reset", errors.New("DECLARED_RESET_CAPABILITY_UNAVAILABLE"))
		} else if mode == "reinstall" && resetArtifact(o, def, d) == "" {
			failPreparation("reset", errors.New("FROZEN_REINSTALL_ARTIFACT_REQUIRED"))
		}
	}

	if a.Lifecycle == "running" && t.Options.Reset[d.Platform] != "" {
		mode := t.Options.Reset[d.Platform]
		resetCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		input, err := o.Authority.Input(resetCtx, r.WorkspaceID, h.HoldID, a.AttemptID, store.ID("baseline"), "reset", map[string]any{"mode": mode, "artifact": resetArtifact(o, def, d), "app": frozenApp(def, d.Platform)}, "")
		cancel()
		if err != nil || input.Settlement != "settled_ok" {
			if err == nil {
				err = fmt.Errorf("baseline input %s: %s", input.Settlement, input.ErrorCode)
			}
			failPreparation("reset", err)
		} else {
			a.BaselineInputID = input.InputID
		}
	}

	environment, environmentErr := frozenNetworkEnvironment(def, t)
	if a.Lifecycle == "running" && environmentErr != nil {
		failPreparation("network.environment", environmentErr)
	}
	// A borrowed Session is explicit capture intent, including author recordings
	// whose assertions only inspect UI or values.
	needsNetwork := network.sessionID != "" || requiresNetwork(t) || t.Options.Network.Scope != "" || t.Options.Network.Environment != nil || len(environment.HostsOverrides) > 0 || len(environment.RequestHeaderOverrides) > 0
	if a.Lifecycle == "running" && needsNetwork {
		if network.admissionError != nil {
			failPreparation("network.admission", network.admissionError)
		} else if network.sessionID == "" {
			failPreparation("network.admission", errors.New("REQUIRED_NETWORK_BINDING_NOT_CONFIGURED"))
		}
	}
	if a.Lifecycle == "running" && needsNetwork && network.sessionID != "" {
		setup, cancelSetup, err := attemptNetworkSetupContext(ctx, def, d)
		if err != nil {
			failPreparation("network.lifecycle", err)
		} else {
			rules, err := networkRules(setup, def, t)
			if err != nil {
				failPreparation("network.rules", err)
			} else {
				client := contracts.NetworkEndpointClient{AppID: frozenApp(def, d.Platform), DefinitionHash: def.DefinitionHash, ClientGeneration: h.HoldID}
				var binding contracts.Binding
				activateErr := o.prepareAttemptSourceClient(setup, r, def, a, h, network.sessionID, client)
				if activateErr == nil {
					binding, activateErr = o.Net.ActivateRun(setup, r.WorkspaceID, d.DeviceID, r.RunID, network.sessionID, a.AttemptID, client, t.Options.Network.Scope, rules, environment)
				}
				a.BindingID = binding.BindingID
				if activateErr != nil {
					failPreparation("network.activate", activateErr)
				}
			}
			cancelSetup()
		}
	}

	if err := o.Store.Put(context.Background(), "attempt", a.AttemptID, r.WorkspaceID, a); err != nil {
		return failedAttempt(a, "attempt_preparation_not_durable"), nil
	}
	if a.Lifecycle == "running" {
		token, err := o.Auth.Attempt(ctx, a.AttemptID, r.WorkspaceID)
		if err != nil {
			failPreparation("authorization", err)
		} else {
			timeout, budgetErr := authorBudget(t.Options.TimeoutMs, "INVALID_TEST_TIMEOUT")
			if budgetErr != nil {
				a.Lifecycle = "definition_mismatch"
			} else {
				execution, cancelExecution := context.WithTimeout(ctx, timeout)
				o.boundAttemptExecution(a.AttemptID, execution)
				workerDispatched = true
				result, executeErr := o.Workers.ExecuteAttempt(execution, def, t.TestID, a.AttemptID, a.DeviceID, token, timeout)
				cancelExecution()
				failures, failureErr := authorFailures(result)
				a.AuthorFailures = failures
				switch {
				case ctx.Err() != nil:
					a.Lifecycle = "cancelled"
				case errors.Is(executeErr, workersup.ErrWorkerTimedOut):
					a.Lifecycle = "timed_out"
				case failureErr != nil:
					a.Lifecycle = "author_error"
				case executeErr != nil:
					a.Lifecycle = "author_error"
					if errs.HasCode(executeErr, "DEFINITION_MISMATCH") || errs.HasCode(executeErr, "DEFINITION_RUNTIME_MISMATCH") || result != nil && result["error"] == "DEFINITION_MISMATCH" {
						a.Lifecycle = "definition_mismatch"
					}
				case len(failures) > 0:
					a.Lifecycle = "author_error"
				default:
					a.Lifecycle = "completed"
				}
			}
		}
	}
	if preparationError != nil {
		if err := o.recordPreparationFailure(context.WithoutCancel(ctx), r.WorkspaceID, a, preparationStage, preparationError); err != nil {
			a.EvidenceComplete = false
			slog.Error("Attempt preparation diagnostic unavailable", "attemptId", a.AttemptID, "stage", preparationStage, "cause", preparationError, "evidenceError", err)
		}
	}
	return o.finishAttempt(r, def, t, d, h, a, workerDispatched), nil
}

// Preparation runs before the author, so its errors are Engine evidence rather
// than AuthorFailures. Link the original cause durably before releasing its pin;
// the sealed attempt/report then keeps it even when no worker was launched.
func (o *Orchestrator) recordPreparationFailure(ctx context.Context, workspace string, attempt contracts.Attempt, stage string, cause error) error {
	diagnostic := map[string]any{
		"attemptId": attempt.AttemptID, "runId": attempt.RunID, "deviceId": attempt.DeviceID,
		"stage": stage, "error": cause.Error(),
	}
	// Public wrappers keep stable codes. Preserve every internal cause in the
	// owned evidence, including joined recovery failures, before that chain is
	// projected into a preparation status.
	diagnostic["causes"] = providers.FailureCodes(cause)
	var command *providers.CommandError
	if errors.As(cause, &command) {
		// Process output is already bounded by the transport. Keep it in the
		// scoped evidence, rather than losing it in the public error code.
		diagnostic["command"] = map[string]any{
			"exitCode": command.ExitCode, "stdout": string(command.Stdout),
			"stderr": string(command.Stderr), "outputComplete": command.OutputComplete,
		}
	}
	item, release, err := o.Evidence.PutPinned(ctx, workspace, "attempt_preparation", evidenceJSON(diagnostic))
	if err != nil {
		return err
	}
	defer release()
	return o.addAttemptEvidence(ctx, workspace, attempt.AttemptID, []string{item.EvidenceID})
}

func authorFailures(result map[string]any) ([]contracts.AuthorFailure, error) {
	if result == nil || result["failures"] == nil {
		return nil, nil
	}
	raw, err := json.Marshal(result["failures"])
	if err != nil {
		return nil, errors.New("AUTHOR_FAILURES_INVALID")
	}
	var entries []json.RawMessage
	if err := contracts.DecodeJSON(raw, &entries); err != nil || len(entries) > 1024 {
		return nil, errors.New("AUTHOR_FAILURES_INVALID")
	}
	for _, entry := range entries {
		if err := contracts.Validate("AuthorFailure", entry); err != nil {
			return nil, errors.New("AUTHOR_FAILURES_INVALID")
		}
	}
	var failures []contracts.AuthorFailure
	if err := contracts.DecodeJSON(raw, &failures); err != nil {
		return nil, errors.New("AUTHOR_FAILURES_INVALID")
	}
	return failures, nil
}

func (o *Orchestrator) finishAttempt(r contracts.Run, def workersup.Definition, t workersup.ManifestTest, d contracts.Device, h contracts.Hold, a contracts.Attempt, workerDispatched bool) contracts.Attempt {
	defer o.clearAgentModel(a.AttemptID)
	// The durable source record remains critical until credentials and all
	// already-accepted handlers are closed. Read that receipt with the facts below.
	if err := o.retireAttemptOperations(context.Background(), r.WorkspaceID, a); err != nil && o.Store.DispatchError() != nil {
		return failedAttempt(a, "attempt_producer_closure_not_durable")
	}
	if !workerDispatched {
		if err := o.retireUnstartedAttemptWorker(context.Background(), r.WorkspaceID, a); err != nil {
			return failedAttempt(a, "attempt_unstarted_worker_closure_not_durable")
		}
	}
	traceSummary, traceErr := o.sealStepTrace(a.AttemptID)
	if err := o.closeAttemptNetwork(r, def, a); err != nil {
		a.EvidenceComplete = false
		if evidenceErr := o.recordPreparationFailure(context.Background(), r.WorkspaceID, a, "network.cleanup", err); evidenceErr != nil {
			slog.Error("Attempt network cleanup diagnostic unavailable", "attemptId", a.AttemptID, "cause", err, "evidenceError", evidenceErr)
		}
	}
	var recorded contracts.Attempt
	revision, readErr := o.Store.Get(context.Background(), "attempt", a.AttemptID, &recorded)
	if readErr != nil {
		return failedAttempt(a, "attempt_facts_unavailable")
	}
	if recorded.SealedAt != "" {
		o.stepTraces.Delete(a.AttemptID)
		return recorded
	}
	a.Checks = recorded.Checks
	a.Attachments = recorded.Attachments
	a.EvidenceRefs = recorded.EvidenceRefs
	a.EvidenceComplete = a.EvidenceComplete && recorded.EvidenceComplete
	if traceErr != nil {
		a.EvidenceComplete = false
	}
	resources, err := o.Store.ListOwned(context.Background(), "closure", r.WorkspaceID, a.AttemptID, r.RunID)
	producerFactsUnavailable := err != nil
	if err != nil {
		a.EvidenceComplete = false
	}
	for _, raw := range resources {
		var resource contracts.ResourceClosure
		if e := json.Unmarshal(raw, &resource); e != nil {
			a.EvidenceComplete = false
			producerFactsUnavailable = true
			continue
		}
		if attemptCleanupResource(r, a, resource) {
			a.Cleanup = append(a.Cleanup, resource)
		}
	}
	// Inputs are Engine step traces. A new attempt owns its own baseline;
	// finishing this attempt never mutates the device to prepare its successor.

	inputs, err := o.Authority.Inputs(context.Background(), r.RunID)
	if err != nil {
		a.EvidenceComplete = false
		producerFactsUnavailable = true
	}
	a.Inputs = []contracts.NativeInput{}
	for _, input := range inputs {
		if input.AttemptID == a.AttemptID {
			a.Inputs = append(a.Inputs, input)
		}
	}
	if interruptedAttempt(a) {
		a.Lifecycle = "interrupted"
	}

	a.FinishedAt = store.Now()
	a.SealedAt = a.FinishedAt
	a.Verdict = Verdict(a)
	if producerFactsUnavailable {
		// Keep the incomplete result reportable, but do not let a missing
		// inventory stand in for proof that the next case may accept input.
		a.Verdict.Flags = append(a.Verdict.Flags, "producer_facts_unavailable")
	}
	if traceErr != nil && !contains(a.Verdict.Flags, "trace_incomplete") {
		a.Verdict.Flags = append(a.Verdict.Flags, "trace_incomplete")
	}
	var sealData any
	if traceSummary.Expected != 0 {
		sealData = map[string]any{"stepTrace": traceSummary}
	}
	if err = o.Store.Batch(context.Background(), []store.Doc{{Kind: "attempt", ID: a.AttemptID, Workspace: r.WorkspaceID, Value: a, Expected: &revision}}, "attempt.sealed", a.AttemptID, sealData); err != nil {
		return failedAttempt(a, "attempt_seal_failed")
	}
	o.stepTraces.Delete(a.AttemptID)
	for _, resource := range a.Cleanup {
		if resource.ResourceID == a.AttemptID+":worker" && resource.Kind == "worker_context" && resource.Status == "closed" && resource.ProofRef != "" {
			if err := o.Workers.CleanupAttempt(a.AttemptID); err != nil {
				// Sealing an incomplete attempt does not prove producer closure.
				// Only this context's retirement receipt permits file removal.
				slog.Error("Attempt temporary files remain after sealing", "attemptId", a.AttemptID, "error", err)
			}
			break
		}
	}
	return a
}

func cancelledRegistration(err error) bool {
	return errors.Is(err, context.Canceled) || err != nil && (errs.HasCode(err, "RUN_CANCELLED") || errs.HasCode(err, "RUN_DEVICE_CANCELLED"))
}
