package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	testdevice "dev.vilox/engine/internal/testsupport/device"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

const inputScopePrimary = "dev.vilox.fixture"
const inputScopeSecondary = "dev.vilox.collaborator"

type appScopeProvider struct {
	*testdevice.Provider
	app      string
	commands []contracts.NativeCommand
}

func (p *appScopeProvider) Observe(ctx context.Context, d contracts.Device, projection contracts.ObservationProjection, options providers.CaptureOptions) (providers.RawObservation, error) {
	observation, err := p.Provider.Observe(ctx, d, projection, options)
	observation.AppContext = p.app
	return observation, err
}

func (p *appScopeProvider) Execute(ctx context.Context, d contracts.Device, command contracts.NativeCommand) (contracts.NativeExecutionReply, error) {
	p.commands = append(p.commands, command)
	if RequiresObservation(command.Operation) && command.Params["app"] != command.Observation.AppContext {
		return contracts.NativeExecutionReply{}, errors.New("test native capture and target disagree")
	}
	return p.Provider.Execute(ctx, d, command)
}

func inputScopeFixture(t *testing.T, live, frozen []string, captured string, useFrozen bool) (*Authority, *appScopeProvider, contracts.Hold, contracts.Observation) {
	t.Helper()
	a, base, hold := setup(t)
	ctx := context.Background()
	var workspace contracts.Workspace
	if _, err := a.Store.Get(ctx, "workspace", "w", &workspace); err != nil {
		t.Fatal(err)
	}
	workspace.AllowedApps = map[string][]string{"android": live}
	if err := a.Store.Put(ctx, "workspace", "w", "w", workspace); err != nil {
		t.Fatal(err)
	}
	if useFrozen {
		hold.OwnerKind = "run"
		hold.OwnerID = "run_app_scope"
		definition := map[string]any{"workspaceId": "w", "config": map[string]any{"workspaceSnapshot": map[string]any{"apps": workspace.Apps, "allowedApps": map[string][]string{"android": frozen}}}}
		if err := a.Store.Batch(ctx, []store.Doc{
			{Kind: "hold", ID: hold.HoldID, Workspace: "w", Value: hold},
			{Kind: "run", ID: hold.OwnerID, Workspace: "w", Value: contracts.Run{RunID: hold.OwnerID, WorkspaceID: "w", Kind: "regression", DefinitionHash: "definition_app_scope"}},
			{Kind: "definition", ID: "definition_app_scope", Workspace: "w", Value: definition},
		}, "test.app_scope", hold.DeviceID, nil); err != nil {
			t.Fatal(err)
		}
	}
	p := &appScopeProvider{Provider: base, app: captured}
	a.providers[base.Platform()] = p
	observation, err := a.Observe(ctx, "w", hold.HoldID, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
	if err != nil {
		t.Fatal(err)
	}
	return a, p, hold, observation
}

func TestObservedInputUsesItsAuthorizedAppWithoutChangingRequestIdentity(t *testing.T) {
	for _, mode := range []string{"settled", "unknown", "authored-settled", "authored-unknown"} {
		t.Run(mode, func(t *testing.T) {
			a, p, hold, observation := inputScopeFixture(t, []string{inputScopeSecondary}, nil, inputScopeSecondary, false)
			ctx := context.Background()
			unknown := mode == "unknown" || mode == "authored-unknown"
			authored := mode == "authored-settled" || mode == "authored-unknown"
			if unknown {
				if err := p.SetInputFault("captured-app", "disconnect"); err != nil {
					t.Fatal(err)
				}
			}
			params := map[string]any{"app": inputScopePrimary, "selector": map[string]any{"id": "login"}}
			original, _ := json.Marshal(params)
			requestBytes, _ := json.Marshal(map[string]any{"operation": "tap", "params": params, "observationId": observation.ObsID})
			requestDigest := digest.Hash(requestBytes)
			var err error
			request := map[string]any{"operation": "agent.targetInput", "targetId": "capture-target", "operationKind": "click"}
			var first contracts.NativeInput
			if authored {
				first, err = a.InputForRequest(ctx, "w", hold.HoldID, "", "captured-app", "tap", params, observation.ObsID, request)
			} else {
				first, err = a.Input(ctx, "w", hold.HoldID, "", "captured-app", "tap", params, observation.ObsID)
			}
			if unknown {
				var failure *Error
				if !errors.As(err, &failure) || failure.Code != "NATIVE_EXECUTION_INTERRUPTED" {
					t.Fatal(first, err)
				}
			} else if err != nil || first.Settlement != "settled_ok" {
				t.Fatal(first, err)
			}
			if len(p.commands) != 1 || p.commands[0].Params["app"] != inputScopeSecondary || p.commands[0].Observation.AppContext != inputScopeSecondary || p.commands[0].RequestID != first.InputID {
				t.Fatal("native command lost its actual captured App", p.commands)
			}
			if first.PayloadHash != requestDigest {
				t.Fatal("App resolution changed the original request hash")
			}
			audit, ok := first.Payload.(map[string]any)
			if !ok || audit["app"] != inputScopeSecondary {
				t.Fatal("audit and actual target diverged", first.Payload)
			}
			after, _ := json.Marshal(params)
			if string(after) != string(original) {
				t.Fatal("App resolution mutated caller params")
			}
			// No new capture is read to answer the original ID, including an
			// unknown dispatch. The original observation is no longer usable.
			if err := a.Store.Put(ctx, "observation", observation.ObsID, "w", contracts.Observation{ObsID: observation.ObsID, Projection: "combined"}); err != nil {
				t.Fatal(err)
			}
			var again contracts.NativeInput
			if authored {
				again, err = a.InputForRequest(ctx, "w", hold.HoldID, "", "captured-app", "tap", params, "unavailable-new-capture", request)
			} else {
				again, err = a.Input(ctx, "w", hold.HoldID, "", "captured-app", "tap", params, observation.ObsID)
			}
			if unknown {
				var failure *Error
				if !errors.As(err, &failure) || failure.Code != "NATIVE_EXECUTION_INTERRUPTED" {
					t.Fatal(again, err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if again.PayloadHash != first.PayloadHash || again.AuthoredRequestHash != first.AuthoredRequestHash || again.Settlement != first.Settlement || len(p.commands) != 1 {
				t.Fatal("query changed or replayed the original input", again, first)
			}
		})
	}
}

func TestObservedInputRequiresBothLiveAndFrozenAppScopeBeforeAdmission(t *testing.T) {
	for _, test := range []struct {
		name, captured string
		live, frozen   []string
		allowed        bool
	}{
		{"intersection", inputScopeSecondary, []string{inputScopeSecondary}, []string{inputScopeSecondary}, true},
		{"live-only", inputScopeSecondary, []string{inputScopeSecondary}, nil, false},
		{"frozen-only", inputScopeSecondary, nil, []string{inputScopeSecondary}, false},
		{"undeclared", "dev.vilox.unlisted", []string{inputScopeSecondary}, []string{inputScopeSecondary}, false},
		{"unknown", "unknown", []string{inputScopeSecondary}, []string{inputScopeSecondary}, false},
		{"empty", "", []string{inputScopeSecondary}, []string{inputScopeSecondary}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			captured := test.captured
			if captured == "" {
				captured = inputScopeSecondary
			}
			a, p, hold, observation := inputScopeFixture(t, test.live, test.frozen, captured, true)
			ctx := context.Background()
			if test.captured == "" {
				observation.AppContext = ""
				if err := a.Store.Put(ctx, "observation", observation.ObsID, "w", observation); err != nil {
					t.Fatal(err)
				}
			}
			input, err := a.Input(ctx, "w", hold.HoldID, "", "frozen-app", "tap", map[string]any{"app": inputScopePrimary, "selector": map[string]any{"id": "login"}}, observation.ObsID)
			if test.allowed {
				if err != nil || input.Settlement != "settled_ok" || len(p.commands) != 1 || p.commands[0].Params["app"] != inputScopeSecondary {
					t.Fatal(input, err, p.commands)
				}
				return
			}
			if err == nil || err.Error() != "APP_CONTEXT_OUT_OF_SCOPE" || len(p.commands) != 0 {
				t.Fatal("unauthorized captured App reached native input", input, err, p.commands)
			}
			if _, err := a.Store.Get(ctx, "input", "frozen-app", &input); !errors.Is(err, store.ErrNotFound) {
				t.Fatal("unauthorized captured App acquired an input record", input, err)
			}
			if commands := p.Commands(); len(commands) != 0 {

				t.Fatal("unexpected native dispatch count", commands)

			}
		})
	}
}

func TestLifecycleAppStaysPrimaryAndBackgroundCannotRetargetItsLaunchMetadata(t *testing.T) {
	for _, operation := range []string{"launch", "terminate", "install", "reset", "background"} {
		policy := contracts.Workspace{Apps: map[string]string{"android": inputScopePrimary}, AllowedApps: map[string][]string{"android": {inputScopeSecondary}}}
		if _, err := authorizeInputAppScope(policy, "android", operation, inputScopeSecondary, ""); err == nil {
			t.Fatal("secondary lifecycle target was implicitly selected", operation)
		}
	}
	a, p, hold, observation := inputScopeFixture(t, []string{inputScopeSecondary}, nil, inputScopeSecondary, false)
	d, err := a.Device(context.Background(), hold.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	d.Capabilities["background"] = contracts.Capability{Operation: "background", Status: "available", CertaintyMode: "native_rpc"}
	if err = a.Store.Put(context.Background(), "device", d.DeviceID, "", d); err != nil {
		t.Fatal(err)
	}
	input, err := a.Input(context.Background(), "w", hold.HoldID, "", "secondary-background", "background", map[string]any{"app": inputScopePrimary}, observation.ObsID)
	if err == nil || err.Error() != "APP_CONTEXT_MISMATCH" || len(p.commands) != 0 {
		t.Fatal("primary launch metadata was retargeted to another App", input, err, p.commands)
	}
}

func TestCapturedAppScopeSelectionIsPlatformIndependent(t *testing.T) {
	for _, platform := range []string{"android", "ios", "harmony"} {
		policy := contracts.Workspace{Apps: map[string]string{platform: inputScopePrimary}, AllowedApps: map[string][]string{platform: {inputScopeSecondary}}}
		for _, operation := range []string{"tap", "type", "key", "swipe", "gesture", "drag", "pinch", "web.click", "web.fill", "web.scroll"} {
			observation := contracts.Observation{AppContext: inputScopeSecondary, Projection: "combined"}
			before := observation
			app, err := authorizeInputAppScope(policy, platform, operation, inputScopePrimary, observation.AppContext)
			if err != nil || app != inputScopeSecondary || !reflect.DeepEqual(observation, before) {
				t.Fatal(platform, operation, app, err)
			}
		}
	}
}
