package netplane

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/store"
)

type compiledState struct {
	hash       string
	responses  []Rule
	compiled   []*compiledRule
	counts     []int64
	exhaustion string
}

type rulePublication struct {
	WorkspaceID  string                                     `json:"workspaceId"`
	RuleRevision string                                     `json:"ruleRevision"`
	RulesHash    string                                     `json:"rulesHash"`
	StatePins    map[string][]contracts.NetworkMockStatePin `json:"statePins"`
}

func (n *Netplane) applicationMockStates(ctx context.Context, workspace string, saved RuleRevision, sessions []string, selections []contracts.NetworkMockStateSelection) (map[string][]contracts.NetworkMockStatePin, error) {
	bySession := map[string]map[string]contracts.NetworkMockStatePin{}
	for _, id := range sessions {
		bySession[id] = map[string]contracts.NetworkMockStatePin{}
	}
	rules := map[string]Rule{}
	shared := map[string]contracts.NetworkMockStatePin{}
	for _, rule := range saved.Rules {
		rules[rule.ID] = rule
		if rule.State == nil || rule.State.StateID == "" {
			continue
		}
		pin, exists := shared[rule.State.StateID]
		if !exists {
			raw, _ := json.Marshal([]string{workspace, "shared", saved.Revision, rule.State.StateID})
			head, err := n.DB.EnsureMockState(ctx, contracts.NetworkMockState{StateRef: "mockstate_" + digest.Hash(raw), WorkspaceID: workspace, Scope: "shared", StateID: rule.State.StateID, RuleRevision: saved.Revision, ProgramHash: stateProgramHash(rule.State)})
			if err != nil {
				return nil, err
			}
			pin = contracts.NetworkMockStatePin{StateRef: head.StateRef, Generation: head.HeadGeneration, ProgramHash: head.ProgramHash}
			shared[rule.State.StateID] = pin
		}
		pin.RuleID = rule.ID
		for _, pins := range bySession {
			pins[rule.ID] = pin
		}
	}
	seen := map[string]bool{}
	for _, selection := range selections {
		key := selection.SessionID + "\x00" + selection.RuleID
		rule, exists := rules[selection.RuleID]
		pins, target := bySession[selection.SessionID]
		if seen[key] || !exists || !target || rule.State == nil {
			return nil, store.ErrMockState
		}
		seen[key] = true
		view, err := n.DB.MockState(ctx, workspace, selection.StateRef, selection.Generation)
		if err != nil {
			return nil, err
		}
		head := view.State
		if head.RuleRevision != saved.Revision || head.ProgramHash != stateProgramHash(rule.State) || head.HeadGeneration != selection.Generation ||
			rule.State.StateID != "" && (head.Scope != "shared" || head.StateID != rule.State.StateID || shared[rule.State.StateID].Generation != selection.Generation) ||
			rule.State.StateID == "" && (head.Scope != "binding" || head.OriginSessionID != selection.SessionID || head.RuleID != rule.ID) {
			return nil, store.ErrMockState
		}
		pins[rule.ID] = contracts.NetworkMockStatePin{RuleID: rule.ID, StateRef: head.StateRef, Generation: selection.Generation, ProgramHash: head.ProgramHash}
	}
	result := map[string][]contracts.NetworkMockStatePin{}
	for session, pins := range bySession {
		for _, rule := range saved.Rules {
			if pin, ok := pins[rule.ID]; ok {
				result[session] = append(result[session], pin)
			}
		}
	}
	return result, nil
}

func (n *Netplane) mockHeadGuards(ctx context.Context, workspace string, pins []contracts.NetworkMockStatePin) ([]store.Doc, error) {
	guards := []store.Doc{}
	for _, pin := range pins {
		var head contracts.NetworkMockState
		revision, err := n.DB.GetInWorkspace(ctx, "network_mock_state", pin.StateRef, workspace, &head)
		if err != nil {
			return nil, err
		}
		if head.HeadGeneration != pin.Generation || head.ProgramHash != pin.ProgramHash {
			return nil, store.ErrConflict
		}
		guards = append(guards, store.Doc{Kind: "network_mock_state", ID: pin.StateRef, Workspace: workspace, Expected: &revision, ReadOnly: true})
	}
	return guards, nil
}

func stateProgramHash(spec *contracts.NetworkMockStateSpec) string {
	raw, _ := json.Marshal([]any{spec.Sequence, spec.Exhaustion})
	return digest.Hash(raw)
}

func responseRule(parent Rule, response contracts.NetworkMockResponse) Rule {
	return Rule{ID: parent.ID, Method: parent.Method, Action: "mock", DelayMs: parent.DelayMs,
		Status: response.Status, Headers: response.Headers, Body: response.Body, BodyBase64: response.BodyBase64,
		MessageType: response.MessageType, SchemaSources: response.SchemaSources, SchemaRoots: response.SchemaRoots,
		Grpc: response.Grpc, Trailers: response.Trailers, GrpcTrailersOnly: response.GrpcTrailersOnly}
}

// Frozen definitions and initial manual publications use the same immutable
// asset as explicitly saved revisions. DefinitionHash is provenance, never a
// substitute for a persisted rules revision or permission to share by hash.
func (n *Netplane) materializeRules(ctx context.Context, workspace, origin string, rules []Rule) (RuleRevision, error) {
	key, _ := json.Marshal([]string{workspace, origin, rulesHash(rules)})
	revision := "rules_" + digest.Hash(key)
	var saved RuleRevision
	_, err := n.DB.GetInWorkspace(ctx, "network_rule_revision", revision, workspace, &saved)
	if errors.Is(err, store.ErrNotFound) {
		saved = RuleRevision{Revision: revision, WorkspaceID: workspace, Rules: rules, RulesHash: rulesHash(rules), CreatedAt: store.Now()}
		err = n.DB.Batch(ctx, []store.Doc{{Kind: "network_rule_revision", ID: revision, Workspace: workspace, Value: saved, CreateOnly: true}}, "network.rules_materialized", revision, map[string]any{"origin": origin})
		if errors.Is(err, store.ErrConflict) {
			_, err = n.DB.GetInWorkspace(ctx, "network_rule_revision", revision, workspace, &saved)
		}
	}
	if err == nil && (saved.Revision != revision || saved.WorkspaceID != workspace || saved.RulesHash != rulesHash(rules) || rulesHash(saved.Rules) != saved.RulesHash) {
		err = errors.New("NETWORK_RULE_REVISION_MISMATCH")
	}
	return saved, err
}

func (n *Netplane) checkRuleRevision(ctx context.Context, workspace, revision string, rules []Rule) error {
	var saved RuleRevision
	if _, err := n.DB.GetInWorkspace(ctx, "network_rule_revision", revision, workspace, &saved); err != nil {
		return err
	}
	if saved.Revision != revision || saved.WorkspaceID != workspace || saved.RulesHash != rulesHash(rules) || rulesHash(saved.Rules) != saved.RulesHash {
		return errors.New("NETWORK_RULE_REVISION_MISMATCH")
	}
	return nil
}

// A pin continues only through the same manual publication, or an explicit
// state selection for that session. All actual producers remain binding-owned.
func (n *Netplane) prepareMockStates(ctx context.Context, workspace string, binding *runtimeBinding, pins []contracts.NetworkMockStatePin) ([]contracts.NetworkMockStatePin, error) {
	selected := map[string]contracts.NetworkMockStatePin{}
	for _, pin := range pins {
		if _, duplicate := selected[pin.RuleID]; duplicate {
			return nil, store.ErrMockState
		}
		selected[pin.RuleID] = pin
	}
	var out []contracts.NetworkMockStatePin
	shared := map[string]contracts.NetworkMockStatePin{}
	for _, rule := range binding.Rules {
		if rule.State == nil {
			continue
		}
		program := binding.plan.compiled[rule.ID].state
		pin, continuing := selected[rule.ID]
		if previous, ok := shared[rule.State.StateID]; rule.State.StateID != "" && ok && !continuing {
			previous.RuleID = rule.ID
			out = append(out, previous)
			continue
		}
		if continuing {
			view, err := n.DB.MockState(ctx, workspace, pin.StateRef, pin.Generation)
			if err != nil {
				return nil, err
			}
			head := view.State
			if pin.ProgramHash != program.hash || head.ProgramHash != program.hash || head.RuleRevision != binding.Info.RuleRevision ||
				rule.State.StateID != "" && (head.Scope != "shared" || head.StateID != rule.State.StateID) ||
				rule.State.StateID == "" && (head.Scope != "binding" || head.OriginSessionID != binding.Info.SessionID || head.RuleID != rule.ID || binding.Info.OwnerScope != "manual") {
				return nil, store.ErrMockState
			}
			delete(selected, rule.ID)
		} else {
			head := contracts.NetworkMockState{WorkspaceID: workspace, Scope: "binding", RuleRevision: binding.Info.RuleRevision, ProgramHash: program.hash, OriginBindingID: binding.Info.BindingID, OriginSessionID: binding.Info.SessionID, RuleID: rule.ID}
			key := []string{workspace, "binding", binding.Info.BindingID, rule.ID}
			if binding.stateNamespace != "" {
				key = append(key, binding.stateNamespace)
			}
			if rule.State.StateID != "" {
				head.Scope, head.StateID = "shared", rule.State.StateID
				head.OriginBindingID, head.OriginSessionID, head.RuleID = "", "", ""
				key = []string{workspace, "shared", binding.Info.RuleRevision, rule.State.StateID}
			}
			raw, _ := json.Marshal(key)
			head.StateRef = "mockstate_" + digest.Hash(raw)
			head, err := n.DB.EnsureMockState(ctx, head)
			if err != nil {
				return nil, err
			}
			pin = contracts.NetworkMockStatePin{RuleID: rule.ID, StateRef: head.StateRef, Generation: head.HeadGeneration, ProgramHash: program.hash}
		}
		if rule.State.StateID != "" {
			if previous, ok := shared[rule.State.StateID]; ok && (previous.StateRef != pin.StateRef || previous.Generation != pin.Generation || previous.ProgramHash != pin.ProgramHash) {
				return nil, store.ErrMockState
			}
			shared[rule.State.StateID] = pin
		}
		out = append(out, pin)
	}
	if len(selected) != 0 {
		return nil, store.ErrMockState
	}
	return out, nil
}

func (n *Netplane) MockState(ctx context.Context, workspace, ref, generation string) (contracts.NetworkMockStateView, error) {
	return n.DB.MockState(ctx, workspace, ref, generation)
}

func (n *Netplane) ResetMockState(ctx context.Context, workspace, ref, expected string) (contracts.NetworkMockStateView, error) {
	if err := n.DB.DispatchError(); err != nil {
		return contracts.NetworkMockStateView{}, err
	}
	return n.DB.ResetMockState(ctx, workspace, ref, expected)
}

func compileState(ctx context.Context, pool *captureMemory, workspace string, rule Rule) (*compiledState, *rulePlan, error) {
	responses := make([]Rule, len(rule.State.Sequence))
	for i, step := range rule.State.Sequence {
		responses[i] = responseRule(rule, step.Response)
		responses[i].ID = "state-response-" + strconv.Itoa(i)
	}
	plan, err := compileRulePlan(ctx, pool, workspace, responses)
	if err != nil {
		return nil, nil, err
	}
	state := &compiledState{hash: stateProgramHash(rule.State), exhaustion: rule.State.Exhaustion}
	for i, response := range plan.rules {
		state.compiled = append(state.compiled, plan.compiled[response.ID])
		response.ID = rule.ID
		state.responses = append(state.responses, response)
		state.counts = append(state.counts, rule.State.Sequence[i].Count)
	}
	return state, plan, nil
}
