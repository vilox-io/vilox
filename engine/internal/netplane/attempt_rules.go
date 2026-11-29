package netplane

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

// Applications retain their own state counters. Effective snapshots compose
// them without cloning or resetting an older registration's sequence.
type attemptRuleApplication struct {
	MockID       string                          `json:"mockId"`
	BindingID    string                          `json:"bindingId"`
	AttemptID    string                          `json:"attemptId"`
	RuleRevision string                          `json:"ruleRevision"`
	RulesHash    string                          `json:"rulesHash"`
	MockStates   []contracts.NetworkMockStatePin `json:"mockStates"`
}

type attemptRuleSnapshot struct {
	Version      string   `json:"version"`
	BindingID    string   `json:"bindingId"`
	AttemptID    string   `json:"attemptId"`
	BaseRevision string   `json:"baseRevision"`
	Applications []string `json:"applications"`
	RulesHash    string   `json:"rulesHash"`
	CreatedAt    string   `json:"createdAt"`
}

type attemptRuleHead struct {
	Version  string `json:"version"`
	ClosedAt string `json:"closedAt,omitempty"`
}

type attemptRulePart struct {
	application attemptRuleApplication
	plan        *rulePlan
	users       int
	retired     bool
}

type admittedRules struct {
	plan    *rulePlan
	version string
	hash    string
	origins map[string]*attemptRulePart
	parts   []*attemptRulePart
}

type attemptRuleRuntime struct {
	parts    []*attemptRulePart
	current  *admittedRules
	closed   bool
	knownIDs map[string]bool
}

// Both acquisition and mutation use binding admission. A request retains every
// component of its entry snapshot until its final evidence has been published.
func (b *runtimeBinding) acquireRules() (*admittedRules, func(), error) {
	b.admission.Lock()
	defer b.admission.Unlock()
	if b.ctx.Err() != nil {
		return nil, nil, errors.New("NETWORK_BINDING_SEALED")
	}
	if b.dynamic == nil {
		return &admittedRules{plan: b.plan, hash: b.baseRulesHash}, func() {}, nil
	}
	selected := b.dynamic.current
	for _, part := range selected.parts {
		part.users++
	}
	return selected, func() {
		b.admission.Lock()
		defer b.admission.Unlock()
		for _, part := range selected.parts {
			part.users--
			if part.retired && part.users == 0 {
				part.plan.close()
			}
		}
	}, nil
}

func (b *runtimeBinding) stopAttemptRules() {
	if b.dynamic == nil || b.dynamic.closed {
		return
	}
	b.dynamic.closed = true
	for _, part := range b.dynamic.parts {
		part.retired = true
		if part.users == 0 {
			part.plan.close()
		}
	}
}

func (n *Netplane) lockAttemptBinding(ctx context.Context, workspace, bindingID string) (*runtimeBinding, []store.Doc, error) {
	return n.lockAttemptBindingForRules(ctx, workspace, bindingID, false)
}

func (n *Netplane) lockAttemptBindingForRules(ctx context.Context, workspace, bindingID string, removeRule bool) (*runtimeBinding, []store.Doc, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	n.mu.Lock()
	var binding *runtimeBinding
	for _, listener := range n.listeners {
		if listener.workspaceID != workspace || listener.closing || listener.retiring {
			continue
		}
		if (isHostRouteCapture(listener.session) || isExplicitProxyCapture(listener.session)) && listener.current != nil && listener.current.Info.BindingID == bindingID && listener.current.Info.OwnerScope == "run" {
			binding = listener.current
		}
		for _, endpoint := range listener.endpoints {
			candidate := endpoint.current
			if !endpoint.closing && candidate != nil && candidate.Info.BindingID == bindingID && candidate.Info.OwnerScope == "run" && candidate.Info.AttemptID == endpoint.info.AttemptID {
				binding = candidate
				break
			}
		}
	}
	if binding == nil {
		n.mu.Unlock()
		return nil, nil, errors.New("NETWORK_ATTEMPT_BINDING_UNAVAILABLE")
	}
	binding.admission.Lock()
	n.mu.Unlock()
	guards, err := n.attemptBindingGuards(ctx, workspace, binding, removeRule)
	if err != nil || binding.admissionClosed || binding.ctx.Err() != nil || binding.Info.State != "active" || !binding.Info.Ready {
		binding.admission.Unlock()
		if err == nil {
			err = errors.New("NETWORK_BINDING_SEALED")
		}
		return nil, nil, err
	}
	return binding, guards, nil
}

func attemptNetworkOwnerGuard(workspace string, attempt contracts.Attempt, binding contracts.Binding) store.Doc {
	return store.Doc{Kind: "attempt", ID: attempt.AttemptID, Workspace: workspace, ReadOnly: true, Check: func(raw json.RawMessage) error {
		var current contracts.Attempt
		if err := contracts.DecodeJSON(raw, &current); err != nil {
			return err
		}
		if current.AttemptID != attempt.AttemptID || current.BindingID != binding.BindingID || current.RunID != binding.OwnerID || current.DeviceID != binding.DeviceID || current.SealedAt != "" || current.Lifecycle != "running" || current.DefinitionHash != attempt.DefinitionHash || current.HoldID != attempt.HoldID || current.EpochAtStart != attempt.EpochAtStart || current.SessionIDAtStart != attempt.SessionIDAtStart || current.CellID != attempt.CellID || current.AssignmentRevision != attempt.AssignmentRevision {
			return errors.New("NETWORK_ATTEMPT_SEALED")
		}
		return nil
	}}
}

func (n *Netplane) attemptScopeGuards(ctx context.Context, workspace string, binding *runtimeBinding) ([]store.Doc, error) {
	return n.attemptBindingGuards(ctx, workspace, binding, false)
}

func (n *Netplane) attemptBindingGuards(ctx context.Context, workspace string, binding *runtimeBinding, removeRule bool) ([]store.Doc, error) {
	var attempt contracts.Attempt
	_, err := n.DB.GetInWorkspace(ctx, "attempt", binding.Info.AttemptID, workspace, &attempt)
	if err != nil {
		return nil, err
	}
	if attempt.BindingID != binding.Info.BindingID || attempt.RunID != binding.Info.OwnerID || attempt.DeviceID != binding.Info.DeviceID || attempt.SealedAt != "" || attempt.Lifecycle != "running" {
		return nil, errors.New("NETWORK_ATTEMPT_SEALED")
	}
	var run contracts.Run
	_, err = n.DB.GetInWorkspace(ctx, "run", attempt.RunID, workspace, &run)
	if err != nil {
		return nil, err
	}
	if run.CancelRequested || slices.Contains(run.CancelledDeviceIDs, attempt.DeviceID) {
		return nil, errors.New("ATTEMPT_CANCELLED")
	}
	// Other devices advance this Run while this binding owns its rule mutation.
	// Check the same live owner in the publication transaction; progress and
	// evidence updates are not changes to the admitted attempt or definition.
	docs := []store.Doc{
		attemptNetworkOwnerGuard(workspace, attempt, binding.Info),
		{Kind: "run", ID: attempt.RunID, Workspace: workspace, ReadOnly: true, Check: func(raw json.RawMessage) error {
			var current contracts.Run
			if err := contracts.DecodeJSON(raw, &current); err != nil {
				return err
			}
			if current.RunID != run.RunID || current.WorkspaceID != run.WorkspaceID || current.DefinitionHash != run.DefinitionHash || current.Kind != run.Kind || current.NetworkSessions[attempt.DeviceID] != run.NetworkSessions[attempt.DeviceID] || current.SealedAt != "" {
				return errors.New("NETWORK_ATTEMPT_SEALED")
			}
			if current.CancelRequested || slices.Contains(current.CancelledDeviceIDs, attempt.DeviceID) {
				return errors.New("ATTEMPT_CANCELLED")
			}
			return nil
		}},
	}
	if source, rev, e := n.hostRouteAttempt(ctx, workspace, attempt.AttemptID); e == nil {
		if source.State != "active" || source.BindingID != binding.Info.BindingID || source.RunID != attempt.RunID {
			return nil, errors.New("HOST_ROUTE_ATTEMPT_OWNER_CHANGED")
		}
		docs = append(docs, store.Doc{Kind: "host_route_attempt", ID: source.SourceID, Workspace: workspace, Expected: &rev, ReadOnly: true})
		if removeRule {
			docs = append(docs, n.HostRoutes.CaptureLeaseRemovalGuards(source.Selection, source.LeaseID)...)
		} else {
			docs = append(docs, n.HostRoutes.CaptureLeaseGuards(source.Selection, source.LeaseID)...)
		}
	} else if !errors.Is(e, store.ErrNotFound) {
		return nil, e
	}
	return docs, nil
}

func composeAttemptRules(binding *runtimeBinding, parts []*attemptRulePart) (*admittedRules, attemptRuleSnapshot) {
	plan := &rulePlan{compiled: map[string]*compiledRule{}, patterns: map[string]*regexp.Regexp{}}
	result := &admittedRules{plan: plan, origins: map[string]*attemptRulePart{}, parts: append([]*attemptRulePart{}, parts...)}
	snapshot := attemptRuleSnapshot{Version: store.ID("rulesnapshot"), BindingID: binding.Info.BindingID, AttemptID: binding.Info.AttemptID, BaseRevision: binding.Info.RuleRevision, Applications: []string{}, CreatedAt: store.Now()}
	for _, part := range parts {
		snapshot.Applications = append(snapshot.Applications, part.application.MockID)
		plan.rules = append(plan.rules, part.plan.rules...)
		plan.requestBody = plan.requestBody || part.plan.requestBody
		for id, compiled := range part.plan.compiled {
			plan.compiled[id], result.origins[id] = compiled, part
		}
		for pattern, compiled := range part.plan.patterns {
			plan.patterns[pattern] = compiled
		}
	}
	plan.rules = append(plan.rules, binding.plan.rules...)
	plan.requestBody = plan.requestBody || binding.plan.requestBody
	for id, compiled := range binding.plan.compiled {
		plan.compiled[id] = compiled
	}
	for pattern, compiled := range binding.plan.patterns {
		plan.patterns[pattern] = compiled
	}
	snapshot.RulesHash = rulesHash(plan.rules)
	result.version, result.hash = snapshot.Version, snapshot.RulesHash
	return result, snapshot
}

func (n *Netplane) RegisterAttemptMock(ctx context.Context, workspace, bindingID string, q contracts.AttemptNetMockParams) (contracts.NetworkMockRegistration, error) {
	var result contracts.NetworkMockRegistration
	plan, err := compileRulePlan(ctx, n.ruleMemory, workspace, q.Rules)
	if err != nil {
		return result, err
	}
	owned := false
	defer func() {
		if !owned {
			plan.close()
		}
	}()
	if err := ValidateRuleSelection(plan.rules); err != nil {
		return result, err
	}
	binding, guards, err := n.lockAttemptBinding(ctx, workspace, bindingID)
	if err != nil {
		return result, err
	}
	defer binding.admission.Unlock()
	parts := []*attemptRulePart{}
	if binding.dynamic != nil {
		parts = binding.dynamic.parts
	}
	for _, rule := range plan.rules {
		if binding.ruleIDs[rule.ID] {
			return result, errors.New("NETWORK_RULE_ID_ALREADY_REGISTERED")
		}
		for _, part := range parts {
			if part.plan.compiled[rule.ID] != nil {
				return result, errors.New("NETWORK_RULE_ID_ALREADY_REGISTERED")
			}
		}
	}
	revision, err := n.materializeRules(ctx, workspace, "attempt:"+binding.Info.AttemptID+":"+store.ID("registration"), plan.rules)
	if err != nil {
		return result, err
	}
	application := attemptRuleApplication{MockID: store.ID("mock"), BindingID: bindingID, AttemptID: binding.Info.AttemptID, RuleRevision: revision.Revision, RulesHash: revision.RulesHash}
	stateBinding := &runtimeBinding{Info: binding.Info, Rules: plan.rules, plan: plan, stateNamespace: application.MockID}
	stateBinding.Info.RuleRevision = application.RuleRevision
	application.MockStates, err = n.prepareMockStates(ctx, workspace, stateBinding, nil)
	if err != nil {
		return result, err
	}
	part := &attemptRulePart{application: application, plan: plan}
	nextParts := append([]*attemptRulePart{part}, parts...)
	next, snapshot := composeAttemptRules(binding, nextParts)
	if err := n.publishAttemptRuleSnapshot(ctx, workspace, binding, guards, snapshot, &application); err != nil {
		return result, err
	}
	known := map[string]bool{}
	if binding.dynamic != nil {
		for id := range binding.dynamic.knownIDs {
			known[id] = true
		}
	}
	for _, rule := range plan.rules {
		known[rule.ID] = true
	}
	binding.dynamic = &attemptRuleRuntime{parts: nextParts, current: next, knownIDs: known}
	owned = true
	return contracts.NetworkMockRegistration{MockID: application.MockID, BindingID: bindingID, Version: snapshot.Version, RulesHash: snapshot.RulesHash, RuleRevision: application.RuleRevision}, nil
}

func (n *Netplane) publishAttemptRuleSnapshot(ctx context.Context, workspace string, binding *runtimeBinding, guards []store.Doc, snapshot attemptRuleSnapshot, application *attemptRuleApplication) error {
	var head attemptRuleHead
	revision, err := n.DB.GetInWorkspace(ctx, "network_attempt_rule_head", binding.Info.BindingID, workspace, &head)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if head.ClosedAt != "" {
		return errors.New("NETWORK_ATTEMPT_SEALED")
	}
	doc := store.Doc{Kind: "network_attempt_rule_head", ID: binding.Info.BindingID, Workspace: workspace, Value: attemptRuleHead{Version: snapshot.Version}}
	if errors.Is(err, store.ErrNotFound) {
		doc.CreateOnly = true
	} else {
		doc.Expected = &revision
	}
	docs := append(guards, doc, store.Doc{Kind: "network_attempt_rule_snapshot", ID: snapshot.Version, Workspace: workspace, Value: snapshot, CreateOnly: true})
	if application != nil {
		docs = append(docs, store.Doc{Kind: "network_rule_application", ID: application.MockID, Workspace: workspace, Value: application, CreateOnly: true})
	}
	return n.DB.Batch(ctx, docs, "network.attempt_rules_changed", binding.Info.AttemptID, snapshot)
}

func (n *Netplane) RemoveAttemptMock(ctx context.Context, workspace, bindingID string, q contracts.AttemptNetUnmockParams) (contracts.NetworkMockMutation, error) {
	var result contracts.NetworkMockMutation
	binding, guards, err := n.lockAttemptBindingForRules(ctx, workspace, bindingID, true)
	if err != nil {
		return result, err
	}
	defer binding.admission.Unlock()
	if binding.dynamic == nil {
		return result, errors.New("NETWORK_MOCK_NOT_REGISTERED")
	}
	parts := append([]*attemptRulePart{}, binding.dynamic.parts...)
	index := slices.IndexFunc(parts, func(part *attemptRulePart) bool { return part.application.MockID == q.MockID })
	if index < 0 {
		return result, errors.New("NETWORK_MOCK_NOT_REGISTERED")
	}
	removed := parts[index]
	parts = append(parts[:index], parts[index+1:]...)
	next, snapshot := composeAttemptRules(binding, parts)
	if err := n.publishAttemptRuleSnapshot(ctx, workspace, binding, guards, snapshot, nil); err != nil {
		return result, err
	}
	binding.dynamic.parts, binding.dynamic.current = parts, next
	removed.retired = true
	if removed.users == 0 {
		removed.plan.close()
	}
	return contracts.NetworkMockMutation{BindingID: bindingID, Version: snapshot.Version, RulesHash: snapshot.RulesHash}, nil
}
