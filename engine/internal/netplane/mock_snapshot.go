package netplane

import (
	"context"
	"errors"
	"sort"
	"strconv"

	"dev.vilox/engine/internal/contracts"
)

func (n *Netplane) mockSnapshot(ctx context.Context, workspace, id string, flows []contracts.Flow) (contracts.NetworkMockSnapshot, error) {
	result := contracts.NetworkMockSnapshot{BindingID: id, States: []contracts.NetworkMockCounterSnapshot{}}
	var binding contracts.Binding
	if _, err := n.DB.GetInWorkspace(ctx, "binding", id, workspace, &binding); err != nil {
		return result, err
	}
	return n.mockSnapshotProgram(ctx, workspace, binding, flows)
}

func (n *Netplane) mockSnapshotProgram(ctx context.Context, workspace string, binding contracts.Binding, flows []contracts.Flow) (contracts.NetworkMockSnapshot, error) {
	id := binding.BindingID
	result := contracts.NetworkMockSnapshot{BindingID: id, States: []contracts.NetworkMockCounterSnapshot{}}
	result.RuleRevision = binding.RuleRevision
	var revision RuleRevision
	if _, err := n.DB.GetInWorkspace(ctx, "network_rule_revision", binding.RuleRevision, workspace, &revision); err != nil {
		return result, err
	}
	if revision.Revision != binding.RuleRevision || revision.WorkspaceID != workspace || contracts.NetworkBindingScopeHash(revision.RulesHash, binding.Environment) != binding.ScopeHash || rulesHash(revision.Rules) != revision.RulesHash {
		return result, errors.New("NETWORK_RULE_REVISION_MISMATCH")
	}
	for _, pin := range binding.MockStates {
		view, err := n.DB.MockState(ctx, workspace, pin.StateRef, pin.Generation)
		if err != nil {
			return result, err
		}
		if view.State.ProgramHash != pin.ProgramHash || view.State.RuleRevision != binding.RuleRevision {
			return result, errors.New("NETWORK_MOCK_STATE_UNCONFIRMED")
		}
		count := 0
		for _, flow := range flows {
			if flow.MockState == nil || flow.MockState.RuleID != pin.RuleID || flow.MockState.RuleRevision != binding.RuleRevision {
				continue
			}
			decision := flow.MockState
			if flow.BindingID != id || decision.BindingID != id || decision.StateRef != pin.StateRef || decision.Generation != pin.Generation || decision.ProgramHash != pin.ProgramHash || decision.RuleRevision != binding.RuleRevision {
				return result, errors.New("NETWORK_MOCK_ALLOCATION_CHANGED")
			}
			count++
		}
		result.States = append(result.States, contracts.NetworkMockCounterSnapshot{RuleID: pin.RuleID, StateRef: pin.StateRef, Generation: pin.Generation, ProgramHash: pin.ProgramHash, Scope: view.State.Scope, GlobalAllocated: view.Generation.Allocated, BindingAllocated: strconv.Itoa(count)})
	}
	return result, nil
}

// A report freezes flow membership and generation counters from one SQLite
// read view. GlobalAllocated may include other shared bindings; BindingAllocated
// is counted only from this binding's immutable Flow decisions.
func (n *Netplane) FreezeMockSnapshots(ctx context.Context, workspace string, bindings []string) ([]string, []contracts.NetworkMockSnapshot, error) {
	refs := map[string]bool{}
	snapshots := []contracts.NetworkMockSnapshot{}
	_, asOf, err := n.DB.Snapshot(ctx, func(read context.Context) (any, error) {
		seen := map[string]bool{}
		for _, id := range bindings {
			if seen[id] {
				continue
			}
			seen[id] = true
			flows, err := n.storedFlows(read, workspace, id)
			if err != nil {
				return nil, err
			}
			snapshot, err := n.mockSnapshot(read, workspace, id, flows)
			if err != nil {
				return nil, err
			}
			refs[snapshot.RuleRevision] = true
			snapshots = append(snapshots, snapshot)
			applications, err := n.DB.NetworkRuleApplications(read, workspace, id)
			if err != nil {
				return nil, err
			}
			for _, raw := range applications {
				var application attemptRuleApplication
				if err := contracts.DecodeJSON(raw, &application); err != nil {
					return nil, err
				}
				program := contracts.Binding{BindingID: id, RuleRevision: application.RuleRevision, ScopeHash: contracts.NetworkBindingScopeHash(application.RulesHash, nil), MockStates: application.MockStates}
				version, err := n.mockSnapshotProgram(read, workspace, program, flows)
				if err != nil {
					return nil, err
				}
				refs[version.RuleRevision] = true
				snapshots = append(snapshots, version)
			}
		}
		return nil, nil
	})
	for i := range snapshots {
		snapshots[i].AsOf = asOf
	}
	revisions := []string{}
	for id := range refs {
		revisions = append(revisions, id)
	}
	sort.Strings(revisions)
	return revisions, snapshots, err
}

func (n *Netplane) freezeSnapshotFlows(ctx context.Context, workspace, binding string) ([]contracts.Flow, *contracts.NetworkMockSnapshot, contracts.Binding, error) {
	var flows []contracts.Flow
	var frozen *contracts.NetworkMockSnapshot
	var source contracts.Binding
	_, asOf, err := n.DB.Snapshot(ctx, func(read context.Context) (any, error) {
		var err error
		if _, err = n.DB.GetInWorkspace(read, "binding", binding, workspace, &source); err != nil {
			return nil, err
		}
		flows, err = n.storedFlows(read, workspace, binding)
		if err != nil {
			return nil, err
		}
		if len(source.MockStates) > 0 {
			snapshot, err := n.mockSnapshot(read, workspace, binding, flows)
			if err != nil {
				return nil, err
			}
			frozen = &snapshot
		}
		return nil, nil
	})
	if frozen != nil {
		frozen.AsOf = asOf
	}
	return flows, frozen, source, err
}
