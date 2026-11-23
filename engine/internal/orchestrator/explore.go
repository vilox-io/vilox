package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/model"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"sync"
	"time"
)

func (o *Orchestrator) Explore(ctx context.Context, workspace, hash string, networkSessions map[string]string) (contracts.Run, error) {
	runID := store.ID("explore")
	ctx, runCtx, finishRun, err := o.admitRun(ctx, workspace, runID)
	if err != nil {
		return contracts.Run{}, err
	}
	launched := false
	defer func() {
		if !launched {
			finishRun()
		}
	}()
	if err := o.Store.DispatchError(); err != nil {
		return contracts.Run{}, err
	}
	var definition ExplorationDefinition
	if _, err := o.Store.GetInWorkspace(ctx, "exploration_definition", hash, workspace, &definition); err != nil {
		return contracts.Run{}, err
	}
	if err := o.validateExplorationDefinition(workspace, hash, definition); err != nil {
		return contracts.Run{}, err
	}
	networkSessions = maps.Clone(networkSessions)
	guard, networkSessions, err := o.validateExplorationAdmission(ctx, workspace, hash, definition, networkSessions)
	if err != nil {
		return contracts.Run{}, err
	}
	configs, err := o.explorationModelConfigurations(ctx, workspace, definition)
	if err != nil {
		return contracts.Run{}, err
	}
	targets, err := o.selectedCoverageTargets(ctx, definition.DeviceIDs, true)
	if err != nil {
		return contracts.Run{}, err
	}
	r := contracts.Run{RunID: runID, WorkspaceID: workspace, DefinitionHash: hash, DeviceIDs: append([]string(nil), definition.DeviceIDs...), Kind: "exploration", Lifecycle: "queued", AttemptIDs: []string{}, CreatedAt: store.Now(), NetworkSessions: networkSessions, Cleanup: []contracts.ResourceClosure{}, CoverageTargets: targets, Assignments: []contracts.RunCellAssignment{}}
	for _, target := range targets {
		r.Assignments = append(r.Assignments, contracts.RunCellAssignment{CellID: runCellID("exploration", target), DeviceID: target.RequiredDeviceID, State: "pending", AttemptIDs: []string{}})
	}
	docs := []store.Doc{guard, {Kind: "run", ID: r.RunID, Workspace: workspace, Value: r, CreateOnly: true}, {Kind: "run_native_scope", ID: r.RunID, Workspace: workspace, Value: emptyNativeScope(r), CreateOnly: true}}
	for _, id := range r.DeviceIDs {
		device, err := o.Authority.Device(ctx, id)
		if err != nil {
			return contracts.Run{}, err
		}
		docs = append(docs, selectionDeviceSnapshotDocument(r, device))
	}
	if err = o.Store.Batch(ctx, docs, "run.queued", r.RunID, nil); err != nil {
		return r, err
	}
	launched = true
	go func() {
		defer finishRun()
		o.explore(runCtx, r, definition, configs)
	}()
	returned := r
	returned.DeviceIDs = append([]string(nil), r.DeviceIDs...)
	returned.NetworkSessions = maps.Clone(r.NetworkSessions)
	return returned, nil
}
func (o *Orchestrator) explore(ctx context.Context, r contracts.Run, definition ExplorationDefinition, configs map[string]model.Config) {
	var group sync.WaitGroup
	var mu sync.Mutex
	verdicts := []contracts.Verdict{}
	latest, startErr := o.transitionRun(context.Background(), r.WorkspaceID, r.RunID, lifecycle.RunEvent{Kind: "start"})
	if startErr != nil {
		o.reportSealFailed(r, startErr)
		return
	}
	r = latest
	for _, device := range r.DeviceIDs {
		device := device
		group.Add(1)
		go func() {
			defer group.Done()
			deviceCtx, releaseContext, contextErr := o.deviceExecutionContext(ctx, r, device)
			defer releaseContext()
			if contextErr != nil {
				mu.Lock()
				verdicts = append(verdicts, contracts.Verdict{Headline: "undetermined", ExitCode: 2, Reasons: []string{"run_device_state_unavailable"}, Flags: []string{}})
				mu.Unlock()
				return
			}
			attempt := o.exploreDevice(deviceCtx, r, device, definition, configs)
			if err := o.finishRunCell(deviceCtx, r, attempt.CellID, device); err != nil {
				attempt.Verdict = contracts.Verdict{Headline: "undetermined", ExitCode: 2, Reasons: []string{"run_assignment_finish_not_durable"}, Flags: []string{}}
			}
			mu.Lock()
			verdicts = append(verdicts, attempt.Verdict)
			mu.Unlock()
		}()
	}
	group.Wait()
	holds := map[string]contracts.Hold{}
	for _, device := range r.DeviceIDs {
		d, err := o.Authority.Device(context.Background(), device)
		if err != nil || d.HoldID == "" {
			continue
		}
		hold, err := o.Authority.Hold(context.Background(), d.HoldID, r.WorkspaceID)
		if err == nil && hold.OwnerKind == "run" && hold.OwnerID == r.RunID {
			holds[device] = hold
		}
	}
	cleanup := o.closeRunDevices(context.Background(), r, holds)
	if runCleanupUnresolved(cleanup) {
		verdicts = append(verdicts, contracts.Verdict{Headline: "undetermined", ExitCode: 2, Reasons: []string{"run_cleanup_unresolved"}, Flags: []string{}})
	}
	o.mu.Lock()
	current, e := o.Status(context.Background(), r.WorkspaceID, r.RunID)
	if e == nil {
		r = current
		r.Cleanup = cleanup
		r.Verdict = Aggregate(verdicts)
		r.Lifecycle = "finished"
		r.SealedAt = store.Now()
		e = o.sealReport(context.Background(), r)
	}
	o.mu.Unlock()
	if e != nil {
		o.reportSealFailed(r, e)
	}
}
func (o *Orchestrator) exploreDevice(ctx context.Context, r contracts.Run, device string, definition ExplorationDefinition, configs map[string]model.Config) contracts.Attempt {
	// Exploration freezes the same normalized project run policy as collection;
	// network preparation and cleanup consume it without a second timeout policy.
	networkDefinition := workersup.Definition{Config: map[string]any{"run": definition.RunConfiguration.Run}}
	var executionTest workersup.ManifestTest
	if definition.Execution != nil {
		networkDefinition = definition.Execution.Definition
		executionTest = networkDefinition.Manifest[0]
	}
	var assignment contracts.RunCellAssignment
	for _, cell := range r.Assignments {
		if cell.DeviceID == device {
			assignment = cell
			break
		}
	}
	a := contracts.Attempt{CellID: assignment.CellID, AssignmentRevision: assignment.AssignmentRevision, AttemptID: store.ID("attempt"), RunID: r.RunID, TestID: "exploration", DeviceID: device, DefinitionHash: r.DefinitionHash, Lifecycle: "running", StartedAt: store.Now(), Checks: []contracts.CheckResult{}, Inputs: []contracts.NativeInput{}, Obligations: []contracts.Obligation{}, Cleanup: []contracts.ResourceClosure{}, EvidenceRefs: []string{}, EvidenceComplete: true}
	if definition.Execution != nil {
		var err error
		a.Obligations, err = obligations(executionTest)
		if err != nil {
			return failedAttempt(a, "exploration_obligations_invalid")
		}
		for _, obligation := range a.Obligations {
			a.Checks = append(a.Checks, contracts.CheckResult{ObligationID: obligation.ObligationID, Required: obligation.Required, Source: obligation.Source, SourceStrength: obligation.SourceStrength, Method: "deterministic", Status: "not_run", EvidenceRefs: []string{}})
		}
	}
	if err := o.registerAttempt(ctx, r, a); err != nil {
		if cancelledRegistration(err) {
			a.Lifecycle = "cancelled"
			a.Verdict = Verdict(a)
			return a
		}
		return failedAttempt(a, "exploration_registration_failed")
	}
	hold, e := o.Authority.Acquire(ctx, r.WorkspaceID, device, r.RunID, "run")
	defer o.clearAgentModel(a.AttemptID)
	for _, capability := range []string{model.GenerateCapability, model.DecideCapability, model.VisionCapability, model.ReadTextCapability} {
		entry := agentModelSession{err: errors.New("MODEL_CAPABILITY_NOT_CONFIGURED")}
		if config, configured := configs[capability]; configured {
			entry = agentModelSession{config: config, session: &model.Session{Started: time.Now()}}
		}
		o.modelSessions.Store(a.AttemptID+":"+capability, entry)
	}
	draftSource := ""
	draftMocks := map[string]any{}
	var draftError error
	var preparationStage string
	var preparationError error
	workerDispatched := false
	var executionReceipt *explorationExecutionReceipt
	failPreparation := func(stage string, cause error) {
		a.Lifecycle = "prepare_failed"
		if ctx.Err() != nil {
			a.Lifecycle = "cancelled"
		}
		preparationStage, preparationError = stage, cause
	}
	if e != nil {
		failPreparation("device.admission", e)
	} else {
		defer o.retireDeviceExecution(context.Background(), r.WorkspaceID, hold)
		a.HoldID = hold.HoldID
		a.EpochAtStart = hold.Epoch
		a.SessionIDAtStart = hold.SessionID
		if err := o.recordRunHold(context.Background(), r, hold); err != nil {
			failPreparation("device.owner", err)
			a.EvidenceComplete = false
		}
		if err := o.Store.Put(ctx, "attempt", a.AttemptID, r.WorkspaceID, a); err != nil {
			failPreparation("device.owner", err)
			a.EvidenceComplete = false
		}
		var executionDevice contracts.Device
		if a.Lifecycle == "running" {
			var err error
			executionDevice, err = o.executionDevice(ctx, device)
			if err != nil {
				failPreparation("device.control", err)
			}
		}
		if a.Lifecycle == "running" {
			a.EpochAtStart = executionDevice.Epoch
			a.SessionIDAtStart = executionDevice.SessionID
			app := definition.Workspace.Apps[executionDevice.Platform]
			if definition.Execution != nil {
				app = frozenApp(definition.Execution.Definition, executionDevice.Platform)
			}
			if err := o.recordAttemptDeviceSnapshot(ctx, r, a, executionDevice); err != nil {
				failPreparation("device.snapshot", err)
			} else if err := o.recordAttemptAppReceipt(ctx, r, a, executionDevice, app, executionTest.Options.Reset[executionDevice.Platform] == "reinstall"); err != nil {
				failPreparation("app.receipt", err)
			}
		}

		networkSession := ""
		if sessionID := r.NetworkSessions[device]; a.Lifecycle == "running" && sessionID != "" {
			if _, e = o.Net.ValidateCaptureSelection(ctx, r.WorkspaceID, sessionID, device, r.DefinitionHash, definition.Workspace.Apps[executionDevice.Platform]); e == nil {
				networkSession, e = o.Net.Borrow(ctx, r.WorkspaceID, sessionID, device, r.RunID)
			}
			if e != nil {
				failPreparation("network.prepare", e)
			}
		}
		if a.Lifecycle == "running" && networkSession != "" {
			setup, cancelSetup, err := attemptNetworkSetupContext(ctx, networkDefinition, executionDevice)
			if err != nil {
				failPreparation("network.lifecycle", err)
			} else {
				environment, err := explorationNetworkEnvironment(definition, executionTest)
				rules, rulesErr := networkRules(setup, networkDefinition, executionTest)
				err = errors.Join(err, rulesErr)
				var binding contracts.Binding
				if err == nil {
					client := contracts.NetworkEndpointClient{AppID: definition.Workspace.Apps[executionDevice.Platform], DefinitionHash: r.DefinitionHash, ClientGeneration: hold.HoldID}
					err = o.prepareAttemptSourceClient(setup, r, networkDefinition, a, hold, networkSession, client)
					if err == nil {
						binding, err = o.Net.ActivateRun(setup, r.WorkspaceID, device, r.RunID, networkSession, a.AttemptID, client, executionTest.Options.Network.Scope, rules, environment)
					}
				}
				a.BindingID = binding.BindingID
				if err != nil {
					failPreparation("network.activate", err)
				}
				cancelSetup()
			}
		}
		if a.Lifecycle == "running" {
			goal := definition.GoalSpec
			var result contracts.GoalResult
			var err error
			if definition.Execution != nil {
				result, executionReceipt, err = o.executeExplorationContext(ctx, r, definition, executionDevice, &a, &workerDispatched, failPreparation)
			} else {
				result, err = o.runGoal(ctx, r.WorkspaceID, a, contracts.GoalRequest{OperationID: store.ID("goal"), Goal: goal.Goal, Inputs: goal.Inputs, Until: goal.Until, AllowVision: goal.AllowVision, DecisionSource: goal.DecisionSource, Web: goal.Web})
			}
			a.Inputs = result.Inputs
			a.EvidenceRefs = appendUnique(a.EvidenceRefs, result.EvidenceRefs...)
			if err != nil {
				if definition.Execution != nil && preparationError == nil {
					preparationStage, preparationError = "execution.context", err
				}
				if a.Lifecycle == "running" {
					switch result.Status {
					case "cancelled":
						a.Lifecycle = "cancelled"
					case "no_progress":
						a.Lifecycle = "no_progress"
					case "interrupted", "failed":
						a.Lifecycle = "input_failed"
					default:
						a.Lifecycle = "model_unverified"
					}
				}
			} else {
				a.Lifecycle = "completed"
				plan, mocks, planErr := explorationRecordedPlan(definition, executionDevice, result)
				draftMocks = mocks
				err = planErr
				if a.BindingID != "" {
					var binding contracts.Binding
					if err == nil {
						_, err = o.Store.GetInWorkspace(ctx, "binding", a.BindingID, r.WorkspaceID, &binding)
					}
					if err == nil && binding.Environment == nil {
						err = errors.New("GOAL_TRACE_NETWORK_ENVIRONMENT_MISSING")
					}
					network := map[string]any{}
					if definition.Execution != nil {
						frozenNetwork, _ := plan.Options["network"].(map[string]any)
						for _, key := range []string{"scope", "vars"} {
							if value, exists := frozenNetwork[key]; exists {
								network[key] = value
							}
						}
					}
					if err == nil {
						// Freeze the environment used by this binding, including an
						// explicit empty environment; a later workspace edit cannot
						// silently change the extracted request routing or headers.
						network["environment"] = binding.Environment
						plan.Options["network"] = network
					}
				}
				if err == nil {
					draftSource, err = compileRecordedGoalPlan(goal.Goal, plan)
				}
				if err != nil {
					a.Lifecycle = "draft_recording_failed"
					draftError = err
				}
			}
		}

	}
	if preparationError != nil {
		if err := o.recordPreparationFailure(context.WithoutCancel(ctx), r.WorkspaceID, a, preparationStage, preparationError); err != nil {
			a.EvidenceComplete = false
		}
	}
	if err := o.retireAttemptOperations(context.Background(), r.WorkspaceID, a); err != nil {
		a.EvidenceComplete = false
	}
	if !workerDispatched {
		if err := o.retireUnstartedAttemptWorker(context.Background(), r.WorkspaceID, a); err != nil {
			return failedAttempt(a, "exploration_unstarted_worker_closure_not_durable")
		}
	}
	trace, traceErr := o.sealStepTrace(a.AttemptID)
	defer o.stepTraces.Delete(a.AttemptID)
	if traceErr != nil {
		a.EvidenceComplete = false
	}
	coveredTrace := executionReceipt != nil && trace.Expected == executionReceipt.OperationCount
	if draftSource != "" && (traceErr != nil || executionReceipt == nil && trace.Expected > 0 || executionReceipt != nil && !coveredTrace) {
		// The frozen Worker must account for every admitted author RPC. A host
		// operation outside that source cannot become an unrecorded draft step.
		draftError = errors.Join(traceErr, errors.New("GOAL_TRACE_UNRECORDED_OPERATION"))
		draftSource = ""
		a.Lifecycle = "draft_recording_failed"
	}
	if draftError != nil {
		ref, release, err := o.explorationDraftFailure(context.Background(), r, a, draftError)
		if err != nil {
			a.EvidenceComplete = false
		} else {
			defer release()
			a.EvidenceRefs = appendUnique(a.EvidenceRefs, ref)
		}
	}
	if err := o.closeAttemptNetwork(r, networkDefinition, a); err != nil {
		a.EvidenceComplete = false
		if evidenceErr := o.recordPreparationFailure(context.Background(), r.WorkspaceID, a, "network.cleanup", err); evidenceErr != nil {
			slog.Error("Exploration network cleanup diagnostic unavailable", "attemptId", a.AttemptID, "cause", err, "evidenceError", evidenceErr)
		}
	}
	rows, readErr := o.Store.ListOwned(context.Background(), "closure", r.WorkspaceID, a.AttemptID, r.RunID)
	if readErr != nil {
		a.EvidenceComplete = false
	}
	for _, raw := range rows {
		var resource contracts.ResourceClosure
		if json.Unmarshal(raw, &resource) != nil {
			a.EvidenceComplete = false
			continue
		}
		if attemptCleanupResource(r, a, resource) {
			a.Cleanup = append(a.Cleanup, resource)
		}
	}
	sealed, err := o.sealExplorationAttemptWithContext(context.Background(), r, a, definition.Goal, draftSource, draftMocks, executionReceipt)
	if err != nil {
		return failedAttempt(a, "exploration_seal_failed")
	}
	if definition.Execution != nil {
		for _, resource := range sealed.Cleanup {
			if resource.ResourceID == a.AttemptID+":worker" && resource.Kind == "worker_context" && resource.Status == "closed" && resource.ProofRef != "" {
				if err := o.Workers.CleanupAttempt(a.AttemptID); err != nil {
					slog.Error("Exploration worker files remain after sealing", "attemptId", a.AttemptID, "error", err)
				}
				break
			}
		}
	}
	return sealed
}

// The recorded source and its producing Attempt become visible together only
// after the exploration's actual inputs, evidence and cleanup facts are final.
func (o *Orchestrator) sealExplorationAttempt(ctx context.Context, r contracts.Run, a contracts.Attempt, goal, source string, mockScopes map[string]any) (contracts.Attempt, error) {
	return o.sealExplorationAttemptWithContext(ctx, r, a, goal, source, mockScopes, nil)
}

func (o *Orchestrator) sealExplorationAttemptWithContext(ctx context.Context, r contracts.Run, a contracts.Attempt, goal, source string, mockScopes map[string]any, receipt *explorationExecutionReceipt) (contracts.Attempt, error) {
	failure := func(err error) (contracts.Attempt, error) {
		a.GeneratedDraft = contracts.CaseDraftBase{}
		return failedAttempt(a, "exploration_seal_failed"), err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	lockRaw, _ := o.attemptLocks.LoadOrStore(a.AttemptID, &sync.Mutex{})
	lock := lockRaw.(*sync.Mutex)
	lock.Lock()
	defer lock.Unlock()
	var current contracts.Attempt
	revision, err := o.Store.GetInWorkspace(ctx, "attempt", a.AttemptID, r.WorkspaceID, &current)
	if err != nil {
		return failure(err)
	}
	if current.SealedAt != "" || current.GeneratedDraft.CaseID != "" {
		return failure(errors.New("ATTEMPT_SEALED"))
	}
	if a.RunID != r.RunID || a.DefinitionHash != r.DefinitionHash || a.TestID != "exploration" ||
		!contains(r.DeviceIDs, a.DeviceID) || current.AttemptID != a.AttemptID || current.RunID != a.RunID || current.DeviceID != a.DeviceID || current.TestID != a.TestID || current.DefinitionHash != a.DefinitionHash {
		return failure(errors.New("EXPLORATION_ATTEMPT_OWNER_MISMATCH"))
	}
	// Drained author operations may have committed evidence to the persisted
	// Attempt. Retain it alongside the captures collected directly by the loop.
	refs := []string{}
	seen := map[string]bool{}
	for _, ref := range append(append([]string{}, a.EvidenceRefs...), current.EvidenceRefs...) {
		if ref != "" && !seen[ref] {
			refs = append(refs, ref)
			seen[ref] = true
		}
	}
	a.EvidenceRefs = refs
	// Attachments are independently committed by artifactAttach; the loop's
	// earlier snapshot cannot replace this persisted append-only metadata.
	a.Attachments = current.Attachments
	a.Checks = current.Checks
	a.EvidenceComplete = a.EvidenceComplete && current.EvidenceComplete
	// Keep the original receipts returned to the goal loop, including unknown
	// outcomes. The drained journal adds inputs whose reply never reached it.
	inputs, err := o.Authority.Inputs(ctx, r.RunID)
	if err != nil {
		return failure(err)
	}
	seenInputs := make(map[string]bool, len(a.Inputs))
	for _, input := range a.Inputs {
		seenInputs[input.InputID] = true
	}
	unrecordedInput := false
	for _, input := range inputs {
		if input.AttemptID == a.AttemptID && !seenInputs[input.InputID] {
			a.Inputs = append(a.Inputs, input)
			seenInputs[input.InputID] = true
			if receipt == nil || !receipt.InputRefs[input.InputID] {
				unrecordedInput = true
			}
		}
	}
	unrecordedCheck := false
	for _, check := range a.Checks {
		if receipt == nil || !receipt.CheckIDs[check.ObligationID] {
			unrecordedCheck = true
		}
	}
	if receipt != nil {
		for id := range receipt.InputRefs {
			if !seenInputs[id] {
				unrecordedInput = true
			}
		}
	}
	if source != "" && (unrecordedInput || unrecordedCheck) {
		// GoalTrace currently records UI actions and caller-supplied completion
		// conditions. It cannot establish where another operation/check belonged
		// in that sequence. Keep the executed facts and block partial extraction.
		cause := errors.New("GOAL_TRACE_UNRECORDED_INPUT")
		if unrecordedCheck {
			cause = errors.New("GOAL_TRACE_UNRECORDED_CHECK")
		}
		ref, release, err := o.explorationDraftFailure(ctx, r, a, cause)
		if err != nil {
			a.EvidenceComplete = false
		} else {
			defer release()
			refs = appendUnique(refs, ref)
			a.EvidenceRefs = refs
		}
		source = ""
		a.Lifecycle = "draft_recording_failed"
	}
	if interruptedAttempt(a) {
		a.Lifecycle = "interrupted"
	}
	a.FinishedAt = store.Now()
	a.SealedAt = a.FinishedAt
	a.Verdict = Verdict(a)
	if receipt != nil {
		if a.Lifecycle != "completed" || !a.EvidenceComplete || runCleanupUnresolved(a.Cleanup) {
			source = ""
		}
		for _, check := range a.Checks {
			if check.Required && check.Status != "pass" {
				source = ""
			}
		}
	}
	if a.Lifecycle == "completed" && a.EvidenceComplete && !runCleanupUnresolved(a.Cleanup) && (len(a.Checks) == 0 || a.Verdict.Headline == "pass") {
		a.Verdict.Headline = "explored"
		a.Verdict.ExitCode = 0
		a.Verdict.Reasons = []string{"exploration_lifecycle_only"}
	}
	docs := []store.Doc{}
	if source != "" {
		origin := contracts.ExplorationOrigin{RunID: r.RunID, AttemptID: a.AttemptID, DeviceID: a.DeviceID, DefinitionHash: a.DefinitionHash, RecordedRevision: 1, EvidenceRefs: append([]string{}, refs...)}
		draft, err := o.buildDraftLocked(ctx, r.WorkspaceID, "", goal+" · 探索草稿", source, "typescript", mockScopes, nil, map[string]any{"explorationOrigin": origin})
		if err != nil {
			return failure(err)
		}
		a.GeneratedDraft = contracts.CaseDraftBase{CaseID: draft["caseId"].(string), Revision: 1}
		docs = append(docs, store.Doc{Kind: "case_draft", ID: a.GeneratedDraft.CaseID, Workspace: r.WorkspaceID, Value: draft, CreateOnly: true})
	}
	if err := contracts.Validate("Attempt", a); err != nil {
		return failure(err)
	}
	docs = append(docs, store.Doc{Kind: "attempt", ID: a.AttemptID, Workspace: r.WorkspaceID, Value: a, Expected: &revision})
	if err := o.Store.Batch(ctx, docs, "exploration.attempt_sealed", a.AttemptID, nil); err != nil {
		// A rejected transaction publishes neither side of the association.
		return failure(err)
	}
	return a, nil
}

func (o *Orchestrator) ModelReview(ctx context.Context, workspace, attemptID, obligationID string, gateway *model.Gateway) (any, error) {
	var a contracts.Attempt
	if _, e := o.Store.GetInWorkspace(ctx, "attempt", attemptID, workspace, &a); e != nil {
		return nil, e
	}
	if _, e := o.Status(ctx, workspace, a.RunID); e != nil {
		return nil, e
	}
	run, err := o.Status(ctx, workspace, a.RunID)
	if err != nil {
		return nil, err
	}
	if run.Kind == "qualification" {
		return nil, errors.New("MODEL_CALLS_FORBIDDEN")
	}
	var check *contracts.CheckResult
	for i := range a.Checks {
		if a.Checks[i].ObligationID == obligationID {
			check = &a.Checks[i]
			break
		}
	}
	if check == nil {
		return nil, errors.New("CHECK_NOT_FROZEN")
	}
	assertion := check.Assertion
	if check.Status == "not_run" || check.Status == "skip" || assertion == nil || assertion.State != "available" || contracts.Validate("ExecutedCheckAssertion", assertion) != nil {
		return nil, errors.New("REVIEW_ASSERTION_UNAVAILABLE")
	}
	if assertion.Value != nil || assertion.Web != nil || assertion.NetworkRequest != nil {
		return nil, errors.New("REVIEW_SOURCE_UNSUPPORTED")
	}
	_, guard, e := o.workspaceBoundary(ctx, workspace)
	if e != nil {
		return nil, e
	}

	// Report roots retain all raw dependencies. Only this server-selected,
	// current-policy-approved subset may cross the model egress boundary.
	refs := []string{}
	kinds, seen := map[string]bool{}, map[string]bool{}
	baseline, actualFrame := false, false
	for _, id := range check.EvidenceRefs {
		if seen[id] {
			continue
		}
		seen[id] = true
		kind, err := func() (string, error) {
			body, item, release, err := o.Evidence.ReadModelOwned(ctx, id, workspace)
			if release != nil {
				defer release()
			}
			if err != nil || !model.ReviewEvidenceKind(item.Kind) {
				return "", nil
			}
			if assertion.UI != nil && item.Kind != "tree" && item.Kind != "native-condition" || assertion.Network != nil && item.Kind != "network_flow" || assertion.Backend != nil && item.Kind != "backend_response" || (assertion.Agent != nil || assertion.Visual != nil) && item.Kind != "screenshot" {
				return "", nil
			}
			if item.Kind == "native-condition" {
				bound := a
				bound.Checks = []contracts.CheckResult{*check}
				if !nativeAuthorEvidence(body, item.Kind, bound) {
					return "", nil
				}
			}
			if assertion.Network != nil && item.Kind == "network_flow" {
				var flow contracts.Flow
				if contracts.DecodeJSON(body, &flow) != nil || flow.BindingID != a.BindingID || flow.RuleID != assertion.Network.Rule || flow.DeviceID != a.DeviceID {
					return "", nil
				}
			}
			if assertion.Visual != nil && item.Kind == "screenshot" {
				if id == assertion.Visual.EvidenceID {
					if item.Hash != assertion.Visual.Hash {
						return "", errors.New("REVIEW_BASELINE_HASH_MISMATCH")
					}
					baseline = true
				} else {
					actualFrame = true
				}
			}
			return item.Kind, nil
		}()
		if err != nil {
			return nil, err
		}
		if kind != "" {
			refs = append(refs, id)
			kinds[kind] = true
		}
	}
	adequate := assertion.UI != nil && (kinds["tree"] || kinds["native-condition"]) || assertion.Network != nil && kinds["network_flow"] || assertion.Backend != nil && kinds["backend_response"] || assertion.Agent != nil && kinds["screenshot"] || assertion.Visual != nil && baseline && actualFrame
	var paired *contracts.ExecutedAgentObservationEvidenceRoles
	if assertion.Agent != nil && assertion.Agent.Observations.Current.ObservationID != "" {
		paired = &assertion.Agent.EvidenceRoles
		adequate = contains(refs, paired.Current.ScreenshotRef) && contains(refs, paired.Reference.ScreenshotRef)
	}
	if !adequate {
		return nil, errors.New("REVIEW_CONTEXT_UNAVAILABLE")
	}
	if e = o.checkWorkspaceRevision(ctx, guard); e != nil {
		return nil, e
	}
	if gateway == nil {
		return nil, errors.New("MODEL_GATEWAY_UNAVAILABLE")
	}
	capability := model.GenerateCapability
	if kinds["screenshot"] {
		capability = model.VisionCapability
	}
	config, session, e := gateway.Start(ctx, workspace, capability)
	if e != nil {
		return nil, e
	}
	rawAssertion, _ := json.Marshal(assertion)
	goal := "Read-only review of this exact executed author assertion, not an inferred or collection-time static expectation. Judge only its declared semantics against the supplied evidence. A visual assertion identifies the expected frozen screenshot by evidenceId/hash; other screenshots are actual observations. A network assertion requires a completed non-incomplete flow matching its rule and required sourceStrength (target-app requires verified App identity). Do not replace an expected value with observations or a prior verdict. If the evidence cannot establish the assertion, return unverified. Executed assertion: " + string(rawAssertion)
	if paired != nil {
		goal += " The agent assertion's evidenceRoles identify CURRENT and historical REFERENCE screenshots. Compare those exact roles and cite both screenshot refs for pass or fail; neither image alone establishes the paired assertion."
	}
	result, e := gateway.Review(ctx, workspace, attemptID, config, session, refs, goal)
	if e != nil {
		return nil, e
	}
	var review contracts.ModelReview
	raw, err := json.Marshal(result)
	if err != nil || contracts.DecodeJSON(raw, &review) != nil || len(review.EvidenceRefs) == 0 {
		return nil, errors.New("MODEL_REVIEW_OUTPUT_UNVERIFIED")
	}
	if paired != nil && (review.Status == "pass" || review.Status == "fail") &&
		(!contains(review.EvidenceRefs, paired.Current.ScreenshotRef) || !contains(review.EvidenceRefs, paired.Reference.ScreenshotRef)) {
		return nil, errors.New("MODEL_REVIEW_OUTPUT_UNVERIFIED")
	}
	_, currentGuard, e := o.workspaceBoundary(ctx, workspace)
	if e != nil {
		return nil, e
	}

	annotation := map[string]any{"obligationId": obligationID, "method": "model_review", "result": result, "changesSealedVerdict": false}
	if e = o.Store.Batch(ctx, []store.Doc{currentGuard}, "model.readonly_review", attemptID, annotation); e != nil {
		return nil, e
	}
	return result, nil
}
