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
	r := contracts.Run{RunID: store.ID("explore"), WorkspaceID: workspace, DefinitionHash: hash, DeviceIDs: devices, Kind: "exploration", Lifecycle: "queued", AttemptIDs: []string{}, CreatedAt: store.Now(), Cleanup: []contracts.ResourceClosure{}}
	if e = o.Store.Batch(ctx, []store.Doc{{Kind: "run", ID: r.RunID, Workspace: workspace, Value: r, CreateOnly: true}, {Kind: "run_native_scope", ID: r.RunID, Workspace: workspace, Value: emptyNativeScope(r), CreateOnly: true}}, "run.queued", r.RunID, nil); e != nil {
		return r, e
	}
	runCtx, cancel := context.WithCancel(context.Background())
	o.mu.Lock()
	o.active[r.RunID] = cancel
	o.mu.Unlock()
	go func() {
		defer cancel()
		defer func() { o.mu.Lock(); delete(o.active, r.RunID); o.mu.Unlock() }()
		o.explore(runCtx, r, definition, gateway)
	}()
	return r, nil
}
func restrictBudget(b *model.Budget, values map[string]any) error {
	for name, target := range map[string]*int{"maxSteps": &b.MaxSteps, "maxTokens": &b.MaxTokens, "maxWallMs": &b.MaxWallMs} {
		if value, exists := values[name]; exists {
			n, ok := value.(float64)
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
	latest, startErr := o.transitionRun(ctx, r.WorkspaceID, r.RunID, lifecycle.RunEvent{Kind: "start"})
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
	finished := false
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
		if a.Lifecycle == "running" {
			_, e = o.Net.Borrow(ctx, r.WorkspaceID, device, r.RunID, false)
		}
		if e != nil {
			a.Lifecycle = "prepare_failed"
		}
		if a.Lifecycle == "running" && o.Net.Configured(device) {
			binding, err := o.Net.Activate(ctx, device, r.RunID, "run", a.AttemptID, nil)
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
			action, err := gateway.Decide(ctx, r.WorkspaceID, a.AttemptID, definition.Model, session, "ModelAction", []string{observation.TreeRef, observation.ScreenshotRef}, definition.Goal)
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
				case <-time.After(300 * time.Millisecond):
				}
				continue
			}
			d, err := o.Authority.Device(ctx, device)
			if err != nil {
				a.Lifecycle = "device_failed"
				break
			}
			if observation.AppContext != definition.Workspace.Apps[d.Platform] && !contains(definition.Workspace.AllowedApps[d.Platform], observation.AppContext) {
				a.Lifecycle = "app_context_out_of_scope"
				break
			}
			params["app"] = definition.Workspace.Apps[d.Platform]
			input, err := o.Authority.Input(ctx, r.WorkspaceID, hold.HoldID, a.AttemptID, store.ID("input"), kind, params, observation.ObsID)
			if input.InputID != "" {
				a.Inputs = append(a.Inputs, input)
			}
			if err != nil || input.Settlement != "settled_ok" {
				a.Lifecycle = "input_failed"
				o.stopOwnedDevice(context.Background(), r, device)
				break
			}
			if recorded := explorationStep(kind, params); recorded != nil {
				steps = append(steps, recorded)
			}
		}
		if !finished && a.Lifecycle == "running" {
			a.Lifecycle = "budget_exhausted"
		}
		if finished {
			a.Lifecycle = "completed"
			source, _ := json.MarshalIndent(map[string]any{"case": definition.Goal, "requires": map[string]any{}, "steps": steps}, "", "  ")
			if _, err := o.SaveDraft(context.Background(), r.WorkspaceID, "", definition.Goal+" · 探索草稿", string(source), "flow", nil); err != nil {
				a.Lifecycle = "draft_save_failed"
				a.EvidenceComplete = false
			}
		}

	}
	if err := o.retireAttemptOperations(context.Background(), r.WorkspaceID, a); err != nil {
		a.EvidenceComplete = false
	}
	rows, readErr := o.Store.List(context.Background(), "closure", r.WorkspaceID)
	if readErr != nil {
		a.EvidenceComplete = false
	}
	for _, raw := range rows {
		var resource contracts.ResourceClosure
		if json.Unmarshal(raw, &resource) != nil {
			a.EvidenceComplete = false
			continue
		}
		if resource.OwnerID == a.AttemptID {
			a.Cleanup = append(a.Cleanup, resource)
		}
	}
	a.FinishedAt = store.Now()
	a.SealedAt = a.FinishedAt
	a.Verdict = Verdict(a)
	if a.Lifecycle == "completed" && !runCleanupUnresolved(a.Cleanup) {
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
	if err := o.Store.Put(context.Background(), "attempt", a.AttemptID, r.WorkspaceID, a); err != nil {
		return failedAttempt(a, "exploration_seal_failed")
	}
	return a
}
func explorationStep(kind string, params map[string]any) any {
	selector, _ := params["selector"].(map[string]any)
	switch kind {
	case "tap":
		if selector != nil {
			return map[string]any{"tap": selector}
		}
	case "type":
		text, ok := params["text"].(string)
		if ok && selector != nil {
			return map[string]any{"type": map[string]any{"selector": selector, "value": text}}
		}
	case "key":
		return map[string]any{"key": params["key"]}
	case "swipe":
		return map[string]any{"swipe": map[string]any{"from": params["from"], "to": params["to"]}}
	}
	return nil
}
func (o *Orchestrator) ModelReview(ctx context.Context, workspace, attemptID, obligationID string, refs []string, gateway *model.Gateway) (any, error) {
	var a contracts.Attempt
	if _, e := o.Store.Get(ctx, "attempt", attemptID, &a); e != nil {
		return nil, e
	}
	if _, e := o.Status(ctx, workspace, a.RunID); e != nil {
		return nil, e
	}
	text := ""
	allowed := map[string]bool{}
	for _, check := range a.Checks {
		if check.ObligationID == obligationID {
			text = check.ObligationID
			for _, id := range check.EvidenceRefs {
				allowed[id] = true
			}
		}
	}
	if text == "" {
		return nil, errors.New("CHECK_NOT_FROZEN")
	}
	for _, id := range refs {
		if !allowed[id] {
			return nil, errors.New("REVIEW_EVIDENCE_NOT_FROM_OBLIGATION")
		}
	}
	if len(refs) == 0 {
		return nil, errors.New("REVIEW_EVIDENCE_REQUIRED")
	}
	config, session, e := gateway.Start(ctx, workspace, "reviewer")
	if e != nil {
		return nil, e
	}
	result, e := gateway.Decide(ctx, workspace, attemptID, config, session, "ModelReview", refs, "只读复核固定检查项："+text)
	if e != nil {
		result = map[string]any{"status": "unverified", "publicExplanation": "复核不可用或输出不符合协议。", "evidenceRefs": refs}
	}
	pc, guard, e := o.privacyBoundary(ctx, workspace)
	if e != nil {
		return nil, e
	}
	result = pc.RedactValue(result).(map[string]any)
	annotation := pc.RedactValue(map[string]any{"obligationId": obligationID, "method": "model_review", "result": result, "changesSealedVerdict": false})
	if e = o.Store.Batch(ctx, []store.Doc{guard, privacyAudit(workspace, "model.readonly_review", attemptID, annotation)}, "model.readonly_review", attemptID, annotation); e != nil {
		return nil, e
	}
	return o.protectedValue(ctx, workspace, result)
}
