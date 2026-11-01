package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	uiselect "dev.vilox/engine/internal/selector"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"
)

func selectorBool(value bool) *bool { return &value }

type selectorInputProvider struct {
	providers.Provider
	commands []contracts.NativeCommand
	complete *bool
}

func (p *selectorInputProvider) Observe(ctx context.Context, device contracts.Device, projection contracts.ObservationProjection, options providers.CaptureOptions) (providers.RawObservation, error) {
	observation, err := p.Provider.Observe(ctx, device, projection, options)
	if err != nil {
		return observation, err
	}
	observation.TreeComplete = p.complete
	var capture contracts.NativeCaptureEvidence
	if err := contracts.DecodeJSON(observation.Capture, &capture); err != nil {
		return observation, err
	}
	for _, tree := range [][]contracts.UINode{observation.Tree, capture.PeerTree} {
		for index := range tree {
			tree[index].NodeID = "capture:" + observation.CaptureSeq + ":" + tree[index].ID
		}
	}
	observation.Capture, err = json.Marshal(capture)
	return observation, err
}
func (p *selectorInputProvider) Execute(ctx context.Context, device contracts.Device, command contracts.NativeCommand) (contracts.NativeExecutionReply, error) {
	p.commands = append(p.commands, command)
	return p.Provider.Execute(ctx, device, command)
}

func TestInputResolvesOnlyFirstAdmissionAndNarrowsNativeTarget(t *testing.T) {
	for _, unknown := range []bool{false, true} {
		t.Run(fmt.Sprint("unknown=", unknown), func(t *testing.T) {
			a, base, hold := setup(t)
			provider := &selectorInputProvider{Provider: base, complete: selectorBool(true)}
			a.providers[base.Platform()] = provider
			ctx := context.Background()
			observation, err := a.Observe(ctx, "w", hold.HoldID, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
			if err != nil {
				t.Fatal(err)
			}
			if unknown {
				if err := base.SetInputFault("selector-input", "disconnect"); err != nil {
					t.Fatal(err)
				}
			}
			selector := map[string]any{"kind": "and", "locators": []any{map[string]any{"id": "login"}, map[string]any{"text": map[string]any{"mode": "regex", "pattern": "^登录$"}}}}
			params := map[string]any{"app": "dev.vilox.fixture", "selector": selector}
			before, _ := json.Marshal(params)
			input, err := a.Input(ctx, "w", hold.HoldID, "", "selector-input", "tap", params, observation.ObsID)
			if unknown {
				var failure *Error
				if !errors.As(err, &failure) || failure.Code != "NATIVE_EXECUTION_INTERRUPTED" {
					t.Fatal(input, err)
				}
			} else if err != nil || input.Settlement != "settled_ok" {
				t.Fatal(input, err)
			}
			if len(provider.commands) != 1 {
				t.Fatal(provider.commands)
			}
			wire := provider.commands[0].Params["selector"].(map[string]any)
			if len(wire) != 1 || wire["nodeId"] != "capture:"+observation.CaptureSeq+":login" {
				t.Fatal("native received author expression or a different capture", wire)
			}
			after, _ := json.Marshal(params)
			if string(before) != string(after) {
				t.Fatal("author params mutated")
			}
			originalHash := input.PayloadHash
			audit, _ := json.Marshal(input.Payload)
			if string(audit) != string(before) {
				t.Fatal("native narrowing changed the authored audit payload", string(audit))
			}
			// Make a fresh resolution impossible. A repeated inputId is a query of
			// the original fact, even after observation expiry or an unknown fence.
			observation.Tree = nil
			observation.TreeComplete = nil
			observation.TreeStructure = ""
			if err := a.Store.Put(ctx, "observation", observation.ObsID, "w", observation); err != nil {
				t.Fatal(err)
			}
			again, err := a.Input(ctx, "w", hold.HoldID, "", "selector-input", "tap", params, observation.ObsID)
			if unknown {
				var failure *Error
				if !errors.As(err, &failure) || failure.Code != "NATIVE_EXECUTION_INTERRUPTED" {
					t.Fatal(again, err)
				}
			} else if err != nil || !reflect.DeepEqual(again.Execution, input.Execution) {
				t.Fatal(again, err)
			}
			if again.PayloadHash != originalHash || len(provider.commands) != 1 {
				t.Fatal("input was resolved/dispatched again", again, provider.commands)
			}
		})
	}
}

type selectorCompletenessProvider struct {
	providers.Provider
	values []*bool
	reads  int
}

func (p *selectorCompletenessProvider) Observe(ctx context.Context, device contracts.Device, projection contracts.ObservationProjection, options providers.CaptureOptions) (providers.RawObservation, error) {
	observation, err := p.Provider.Observe(ctx, device, projection, options)
	if err != nil {
		return observation, err
	}
	observation.TreeComplete = p.values[p.reads%len(p.values)]
	p.reads++
	return observation, nil
}

func TestObservationPreservesProducerCompletenessWithoutDefault(t *testing.T) {
	for _, values := range [][]*bool{{nil, nil}, {selectorBool(false), selectorBool(false)}, {selectorBool(true), selectorBool(true)}, {selectorBool(true), selectorBool(false)}, {nil, selectorBool(true)}} {
		a, base, hold := setup(t)
		provider := &selectorCompletenessProvider{Provider: base, values: values}
		a.providers[base.Platform()] = provider
		for index, want := range values {
			observation, err := a.Observe(context.Background(), "w", hold.HoldID, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
			if err != nil || (observation.TreeComplete == nil) != (want == nil) || want != nil && *observation.TreeComplete != *want {
				t.Fatal("independent capture lost its own completeness", index, observation, err)
			}
			var saved contracts.Observation
			if _, err := a.Store.GetInWorkspace(context.Background(), "observation", observation.ObsID, "w", &saved); err != nil || (saved.TreeComplete == nil) != (want == nil) || want != nil && *saved.TreeComplete != *want {
				t.Fatal(saved, err)
			}
		}
		if provider.reads != len(values) {
			t.Fatal("completeness caused hidden extra capture", provider.reads)
		}
	}
}

func TestInputUnavailableSelectorIsRejectedBeforeAdmission(t *testing.T) {
	a, base, hold := setup(t)
	provider := &selectorInputProvider{Provider: base}
	a.providers[base.Platform()] = provider
	ctx := context.Background()
	observation, err := a.Observe(ctx, "w", hold.HoldID, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
	if err != nil {
		t.Fatal(err)
	}
	input, err := a.Input(ctx, "w", hold.HoldID, "", "unavailable-target", "tap", map[string]any{"app": "dev.vilox.fixture", "selector": map[string]any{"id": "login"}}, observation.ObsID)
	var failure *Error
	if !errors.As(err, &failure) || !failure.NotAdmitted || failure.Code != uiselect.ErrFactsUnavailable.Error() || input.InputID != "" || len(provider.commands) != 0 {
		t.Fatal(input, err, provider.commands)
	}
	inputs, err := a.Inputs(ctx, hold.OwnerID)
	if err != nil || len(inputs) != 0 {
		t.Fatal("unavailable selector created an input fact", inputs, err)
	}
}
