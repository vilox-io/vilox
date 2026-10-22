package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/model"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
	"encoding/json"
	"errors"
	"sync"
	"time"
)

type ExplorationDefinition struct {
	Goal      string              `json:"goal"`
	Model     model.Config        `json:"model"`
	Workspace contracts.Workspace `json:"workspaceSnapshot"`
	DeviceIDs []string            `json:"deviceIds"`
	At        string              `json:"at"`
}

func (o *Orchestrator) Explore(ctx context.Context, workspace string, devices []string, goal string, budget map[string]any, gateway *model.Gateway) (contracts.Run, error) {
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
	if len(devices) == 0 || goal == "" || len(goal) > 4000 {
		return contracts.Run{}, errors.New("EXPLORATION_GOAL_AND_DEVICES_REQUIRED")
	}
	seen := map[string]bool{}
	for _, id := range devices {
		if seen[id] {
			return contracts.Run{}, errors.New("DUPLICATE_DEVICE")
		}
		seen[id] = true
	}
	config, _, e := gateway.Start(ctx, workspace, "planner")
	if e != nil {
		return contracts.Run{}, e
	}
	if e = restrictBudget(&config.Budget, budget); e != nil {
		return contracts.Run{}, e
	}
	w, e := o.Workspace(ctx, workspace)
	if e != nil {
		return contracts.Run{}, e
	}
	pc, guard, e := o.privacyBoundary(ctx, workspace)
	if e != nil {
		return contracts.Run{}, e
	}
	goal = pc.RedactValue(goal).(string)
	definition := ExplorationDefinition{Goal: goal, Model: config, Workspace: w, DeviceIDs: devices, At: store.Now()}
	raw, _ := json.Marshal(definition)
	hash := workersup.Hash(raw)
	if e = o.Store.Batch(ctx, []store.Doc{guard, {Kind: "exploration_definition", ID: hash, Workspace: workspace, Value: definition, CreateOnly: true}}, "exploration.definition_frozen", hash, nil); e != nil {
		return contracts.Run{}, e
	}
	r := contracts.Run{RunID: runID, WorkspaceID: workspace, DefinitionHash: hash, DeviceIDs: devices, Kind: "exploration", Lifecycle: "queued", AttemptIDs: []string{}, CreatedAt: store.Now(), Cleanup: []contracts.ResourceClosure{}}
	if e = o.Store.Batch(ctx, []store.Doc{{Kind: "run", ID: r.RunID, Workspace: workspace, Value: r, CreateOnly: true}, {Kind: "run_native_scope", ID: r.RunID, Workspace: workspace, Value: emptyNativeScope(r), CreateOnly: true}}, "run.queued", r.RunID, nil); e != nil {
		return r, e
	}
	launched = true
	go func() {
		defer finishRun()
		o.explore(runCtx, r, definition, gateway)
	}()
	return r, nil
}
func restrictBudget(b *model.Budget, values map[string]any) error {
	for name, target := range map[string]*int{"maxSteps": &b.MaxSteps, "maxTokens": &b.MaxTokens, "maxWallMs": &b.MaxWallMs} {
		if value, exists := values[name]; exists {
			n, ok := numericValue(value)
			if !ok || n < 1 || n != float64(int(n)) || int(n) > *target {
				return errors.New("REQUEST_BUDGET_CANNOT_EXPAND_PROJECT_POLICY")
			}
			*target = int(n)
		}
	}
	for name := range values {
		if name != "maxSteps" && name != "maxTokens" && name != "maxWallMs" {
			return errors.New("UNKNOWN_EXPLORATION_BUDGET_FIELD")
		}
	}
	return nil
}
func (o *Orchestrator) explore(ctx context.Context, r contracts.Run, definition ExplorationDefinition, gateway *model.Gateway) {
	session := &model.Session{Started: time.Now(), Budget: definition.Model.Budget}
	var group sync.WaitGroup
	var mu sync.Mutex
	verdicts := []contracts.Verdict{}
	latest, startErr := o.transitionRun(context.Background(), r.WorkspaceID, r.RunID, lifecycle.RunEvent{Kind: "start"})
	if startErr != nil {
		o.reportSealFailed(r)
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
			attempt := o.exploreDevice(deviceCtx, r, device, definition, gateway, session)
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
		o.reportSealFailed(r)
	}
}
func (o *Orchestrator) exploreDevice(ctx context.Context, r contracts.Run, device string, definition ExplorationDefinition, gateway *model.Gateway, session *model.Session) contracts.Attempt {
	a := contracts.Attempt{AttemptID: store.ID("attempt"), RunID: r.RunID, TestID: "exploration", DeviceID: device, DefinitionHash: r.DefinitionHash, Lifecycle: "running", StartedAt: store.Now(), Checks: []contracts.CheckResult{}, Inputs: []contracts.NativeInput{}, Obligations: []contracts.Obligation{}, Cleanup: []contracts.ResourceClosure{}, EvidenceRefs: []string{}, EvidenceComplete: true}
	if err := o.registerAttempt(ctx, r, a); err != nil {
		if cancelledRegistration(err) {
			a.Lifecycle = "cancelled"
			a.Verdict = Verdict(a)
			return a
		}
		return failedAttempt(a, "exploration_registration_failed")
	}
	hold, e := o.Authority.Acquire(ctx, r.WorkspaceID, device, r.RunID, "run")
	steps := []any{}
	history := publicActionHistory{}
	finished := false
	draftSource := ""
	if e != nil {
		a.Lifecycle = "prepare_failed"
	} else {
		defer o.retireDeviceExecution(context.Background(), r.WorkspaceID, hold)
		a.HoldID = hold.HoldID
		a.EpochAtStart = hold.Epoch
		if err := o.recordRunHold(context.Background(), r, hold); err != nil {
			a.Lifecycle = "prepare_failed"
			a.EvidenceComplete = false
		}
		if err := o.Store.Put(ctx, "attempt", a.AttemptID, r.WorkspaceID, a); err != nil {
			a.Lifecycle = "prepare_failed"
			a.EvidenceComplete = false
		}
		networkSession := ""
		if a.Lifecycle == "running" {
			networkSession, e = o.Net.Borrow(ctx, r.WorkspaceID, device, r.RunID, false)
		}
		if e != nil {
			a.Lifecycle = "prepare_failed"
		}
		if a.Lifecycle == "running" && networkSession != "" {
			binding, err := o.Net.ActivateRun(ctx, r.WorkspaceID, device, r.RunID, networkSession, a.AttemptID, contracts.NetworkEndpointClient{DefinitionHash: r.DefinitionHash, ClientGeneration: hold.Epoch}, nil)
			if err != nil {
				a.Lifecycle = "prepare_failed"
			} else {
				a.BindingID = binding.BindingID
			}
		}
		for step := 0; a.Lifecycle == "running" && step < definition.Model.Budget.MaxSteps; step++ {
			if o.Store.DispatchError() != nil {
				a.Lifecycle = "host_interrupted"
				break
			}
			if ctx.Err() != nil {
				a.Lifecycle = "cancelled"
				break
			}
			observation, err := o.Authority.Observe(ctx, r.WorkspaceID, hold.HoldID)
			if err != nil || observation.Mask != "masked" {
				a.Lifecycle = "observation_failed"
				break
			}
			a.EvidenceRefs = append(a.EvidenceRefs, observation.TreeRef, observation.ScreenshotRef)
			pc, _, err := o.privacyBoundary(ctx, r.WorkspaceID)
			if err != nil {
				a.Lifecycle = "model_unverified"
				break
			}
			action, err := gateway.Decide(ctx, r.WorkspaceID, a.AttemptID, definition.Model, session, "ModelAction", []string{observation.TreeRef, observation.ScreenshotRef}, history.Goal(definition.Goal, pc))
			if err != nil {
				if ctx.Err() != nil {
					a.Lifecycle = "cancelled"
				} else if err.Error() == "MODEL_BUDGET_EXHAUSTED" {
					a.Lifecycle = "budget_exhausted"
				} else {
					a.Lifecycle = "model_unverified"
				}
				break
			}
			if ctx.Err() != nil {
				a.Lifecycle = "cancelled"
				break
			}
			if err := validateAgentEvidenceRefs(action, nonEmptyRefs(observation.TreeRef, observation.ScreenshotRef)); err != nil {
				a.Lifecycle = "model_unverified"
				break
			}
			kind, _ := action["action"].(string)
			params, _ := action["params"].(map[string]any)
			if params == nil {
				params = map[string]any{}
			}
			if kind == "finish" {
				finished = true
				break
			}
			if kind == "wait" {
				select {
				case <-ctx.Done():
					a.Lifecycle = "cancelled"
				case <-time.After(300 * time.Millisecond):
					history.Wait(getString(action, "publicExplanation"), observation.TreeRef, observation.ScreenshotRef)
				}
				continue
			}
			fresh, rebound, err := o.refreshModelAction(ctx, r.WorkspaceID, a, observation, kind, params)
			if err != nil {
				a.Lifecycle = "model_unverified"
				break
			}
			params = rebound
			a.EvidenceRefs = append(a.EvidenceRefs, fresh.TreeRef, fresh.ScreenshotRef)
			d, err := o.Authority.Device(ctx, device)
			if err != nil {
				a.Lifecycle = "device_failed"
				break
			}
			params["app"] = definition.Workspace.Apps[d.Platform]
			input, err := o.Authority.Input(ctx, r.WorkspaceID, hold.HoldID, a.AttemptID, store.ID("input"), kind, params, fresh.ObsID)
			if input.InputID != "" {
				a.Inputs = append(a.Inputs, input)
			}
			history.Native(input, getString(action, "publicExplanation"), fresh.TreeRef, fresh.ScreenshotRef)
			if err != nil || input.Settlement != "settled_ok" {
				a.Lifecycle = "input_failed"
				o.stopOwnedDevice(context.Background(), r, device)
				break
			}
			// Capture-local node IDs are never frozen into replayable author code.
			recorded := explorationStep(kind, stableExplorationParams(kind, action["params"], observation, fresh, params))
			if recorded == nil {
				a.Lifecycle = "draft_recording_failed"
				break
			}
			steps = append(steps, recorded)
		}
		if !finished && a.Lifecycle == "running" {
			a.Lifecycle = "budget_exhausted"
		}
		if finished {
			a.Lifecycle = "completed"
			source, err := json.MarshalIndent(map[string]any{"case": definition.Goal, "requires": map[string]any{}, "steps": steps}, "", "  ")
			if err != nil {
				a.Lifecycle = "draft_recording_failed"
				a.EvidenceComplete = false
			} else {
				draftSource = string(source)
			}
		}

	}
	if err := o.retireAttemptOperations(context.Background(), r.WorkspaceID, a); err != nil {
		a.EvidenceComplete = false
	}
	if err := o.Net.CloseAttempt(context.Background(), r.WorkspaceID, a.DeviceID, r.RunID, a.AttemptID); err != nil {
		a.EvidenceComplete = false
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
	sealed, err := o.sealExplorationAttempt(context.Background(), r, a, definition.Goal, draftSource)
	if err != nil {
		return failedAttempt(a, "exploration_seal_failed")
	}
	return sealed
}

// The recorded source and its producing Attempt become visible together only
// after the exploration's actual inputs, evidence and cleanup facts are final.
func (o *Orchestrator) sealExplorationAttempt(ctx context.Context, r contracts.Run, a contracts.Attempt, goal, source string) (contracts.Attempt, error) {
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
	a.EvidenceComplete = a.EvidenceComplete && current.EvidenceComplete
	a.FinishedAt = store.Now()
	a.SealedAt = a.FinishedAt
	a.Verdict = Verdict(a)
	if a.Lifecycle == "completed" && a.EvidenceComplete && !runCleanupUnresolved(a.Cleanup) {
		uncertain := false
		for _, input := range a.Inputs {
			if input.Settlement == "unknown_in_flight" || input.Settlement == "unknown_maybe_dispatched" {
				uncertain = true
			}
		}
		if !uncertain {
			a.Verdict = contracts.Verdict{Headline: "explored", ExitCode: 0, Reasons: []string{"exploration_lifecycle_only"}, Flags: []string{}}
		}
	}
	docs := []store.Doc{}
	if source != "" {
		origin := contracts.ExplorationOrigin{RunID: r.RunID, AttemptID: a.AttemptID, DeviceID: a.DeviceID, DefinitionHash: a.DefinitionHash, RecordedRevision: 1, EvidenceRefs: append([]string{}, refs...)}
		draft, err := o.buildDraftLocked(ctx, r.WorkspaceID, "", goal+" · 探索草稿", source, "flow", nil, nil, nil, map[string]any{"explorationOrigin": origin})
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

func stableExplorationParams(kind string, value any, observation, current contracts.Observation, admitted map[string]any) map[string]any {
	params, _ := value.(map[string]any)
	result := map[string]any{}
	for key, v := range params {
		result[key] = v
	}
	if kind != "tap" && kind != "type" {
		return result
	}
	resolved, err := authority.ResolveSelector(observation, object(params, "selector"))
	if err != nil || !resolved.Complete || len(resolved.Nodes) != 1 || kind == "type" && resolved.Nodes[0].Sensitive {
		return nil
	}
	// The portable source must select the successful input's actual target.
	// An older model capture alone cannot prove that a relation or filtered row
	// kept its meaning while inference was running.
	target, err := authority.ResolveSelector(current, admitted["selector"])
	if err != nil || !target.Complete || len(target.Nodes) != 1 || kind == "type" && target.Nodes[0].Sensitive {
		return nil
	}
	node := resolved.Nodes[0]
	candidates := []map[string]any{}
	if node.ID != "" {
		candidates = append(candidates, map[string]any{"id": node.ID})
	}
	// Prefer a unique declared ID. Otherwise preserve the already-verified
	// portable expression before replacing its relation/filter with mutable text.
	original := object(params, "selector")
	if authority.ValidatePortableSelector(original) == nil {
		raw, err := json.Marshal(original)
		var portable map[string]any
		if err != nil || json.Unmarshal(raw, &portable) != nil {
			return nil
		}
		candidates = append(candidates, portable)
	}
	if node.Text != "" && !node.Sensitive {
		candidates = append(candidates, map[string]any{"text": node.Text})
		if node.ID != "" {
			candidates = append(candidates, map[string]any{"id": node.ID, "text": node.Text})
		}
	}
	for _, candidate := range candidates {
		resolved, err := authority.ResolveSelector(observation, candidate)
		if err != nil || !resolved.Complete || len(resolved.Nodes) != 1 {
			continue
		}
		replay, err := authority.ResolveSelector(current, candidate)
		if err == nil && replay.Complete && len(replay.Nodes) == 1 && replay.Nodes[0].NodeID == target.Nodes[0].NodeID {
			result["selector"] = candidate
			return result
		}
	}
	return nil
}

func explorationStep(kind string, params map[string]any) any {
	if params == nil {
		return nil
	}
	selector, _ := params["selector"].(map[string]any)
	switch kind {
	case "tap":
		if selector != nil {
			return map[string]any{"tap": selector}
		}
	case "type":
		text, ok := params["text"].(string)
		if ok && selector != nil {
			replace, _ := params["replace"].(bool)
			return map[string]any{"type": map[string]any{"selector": selector, "value": text, "replace": replace}}
		}
	case "key":
		return map[string]any{"key": params["key"]}
	case "swipe":
		return map[string]any{"swipe": map[string]any{"from": params["from"], "to": params["to"]}}
	}
	return nil
}
func (o *Orchestrator) ModelReview(ctx context.Context, workspace, attemptID, obligationID string, gateway *model.Gateway) (any, error) {
	var a contracts.Attempt
	if _, e := o.Store.GetInWorkspace(ctx, "attempt", attemptID, workspace, &a); e != nil {
		return nil, e
	}
	if _, e := o.Status(ctx, workspace, a.RunID); e != nil {
		return nil, e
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
	if assertion.Value != nil || assertion.Web != nil {
		return nil, errors.New("REVIEW_SOURCE_UNSUPPORTED")
	}
	pc, guard, e := o.privacyBoundary(ctx, workspace)
	if e != nil {
		return nil, e
	}
	if assertion.PrivacyFingerprint != pc.Fingerprint() || !equalAssertionJSON(assertion, pc.RedactValue(assertion)) {
		return nil, errors.New("REVIEW_ASSERTION_PRIVACY_CHANGED")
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
			body, item, release, err := o.Evidence.ReadModelOwned(ctx, id, workspace, pc)
			if release != nil {
				defer release()
			}
			if err != nil || item.Sensitive || item.Mask != "masked" || !model.ReviewEvidenceKind(item.Kind) {
				return "", nil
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
	adequate := assertion.UI != nil && kinds["tree"] || assertion.Network != nil && kinds["network_flow"] || assertion.Backend != nil && kinds["backend_response"] || assertion.Agent != nil && (kinds["tree"] || kinds["screenshot"]) || assertion.Visual != nil && baseline && actualFrame
	if !adequate {
		return nil, errors.New("REVIEW_CONTEXT_UNAVAILABLE")
	}
	if e = o.checkPrivacyRevision(ctx, guard); e != nil {
		return nil, e
	}
	if gateway == nil {
		return nil, errors.New("MODEL_GATEWAY_UNAVAILABLE")
	}
	config, session, e := gateway.Start(ctx, workspace, "reviewer")
	if e != nil {
		return nil, e
	}
	rawAssertion, _ := json.Marshal(assertion)
	goal := "Read-only review of this exact executed author assertion, not an inferred or collection-time static expectation. Judge only its declared semantics against the supplied evidence. A visual assertion identifies the expected frozen screenshot by evidenceId/hash; other screenshots are actual observations. A network assertion requires a completed non-incomplete flow matching its rule and required sourceStrength (target-app requires verified App identity). Do not replace an expected value with observations or a prior verdict. If the evidence cannot establish the assertion, return unverified. Executed assertion: " + string(rawAssertion)
	result, e := gateway.Review(ctx, workspace, attemptID, config, session, refs, goal, pc.Fingerprint())
	if e != nil {
		return nil, e
	}
	var review contracts.ModelReview
	raw, err := json.Marshal(result)
	if err != nil || contracts.DecodeJSON(raw, &review) != nil || len(review.EvidenceRefs) == 0 {
		return nil, errors.New("MODEL_REVIEW_OUTPUT_UNVERIFIED")
	}
	current, currentGuard, e := o.privacyBoundary(ctx, workspace)
	if e != nil {
		return nil, e
	}
	if current.Fingerprint() != pc.Fingerprint() {
		return nil, errors.New("MODEL_PRIVACY_POLICY_CHANGED")
	}
	result = current.RedactValue(review).(map[string]any)
	annotation := map[string]any{"obligationId": obligationID, "method": "model_review", "result": result, "changesSealedVerdict": false}
	if e = o.Store.Batch(ctx, []store.Doc{currentGuard, privacyAudit(workspace, "model.readonly_review", attemptID, annotation)}, "model.readonly_review", attemptID, annotation); e != nil {
		return nil, e
	}
	return o.protectedValue(ctx, workspace, review)
}
