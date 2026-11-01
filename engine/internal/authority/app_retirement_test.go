package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/store"
	"fmt"
	"reflect"
	"testing"
)

// External producer closure facts are test fixtures here. Input admission,
// frozen/current App authorization, native dispatch and ledger are real.
func cancelledNetworkFixture(t *testing.T) (*Authority, *appScopeProvider, contracts.Hold, contracts.NetworkAttemptEndpoint) {
	t.Helper()
	a, p, h, _ := inputScopeFixture(t, nil, nil, inputScopePrimary, true)
	ctx := context.Background()
	execution := lifecycle.DeviceExecutionResource(h)
	execution.Status, execution.ProofRef = "closed", "fixture:execution-returned"
	if err := a.Store.Put(ctx, "closure", execution.ResourceID, "w", execution); err != nil {
		t.Fatal(err)
	}
	var r contracts.Run
	if _, err := a.Store.Get(ctx, "run", h.OwnerID, &r); err != nil {
		t.Fatal(err)
	}
	r.CancelRequested = true
	if err := a.Store.Put(ctx, "run", r.RunID, "w", r); err != nil {
		t.Fatal(err)
	}
	e := contracts.NetworkAttemptEndpoint{EndpointID: "endpoint", WorkspaceID: "w", SessionID: "session", DeviceID: h.DeviceID, RunID: r.RunID, AttemptID: "attempt", PlatformIdentityRef: "test-native", Kind: "reverse", HostAddress: "127.0.0.1:49152", ProxyAddress: "127.0.0.1:49152", State: "closed", AppID: inputScopePrimary, DefinitionHash: r.DefinitionHash, ClientGeneration: h.HoldID, Delivered: true, RetirementStatus: "reserved", RetirementInputID: "retire", CreatedAt: store.Now(), ClosedAt: store.Now()}
	if err := a.Store.Put(ctx, "network_endpoint", e.EndpointID, "w", e); err != nil {
		t.Fatal(err)
	}
	for _, proof := range []struct{ id, kind string }{{e.EndpointID, "network_endpoint"}, {"attempt:worker", "worker_context"}, {"attempt:operations", "attempt_operations"}} {
		c := contracts.ResourceClosure{ResourceID: proof.id, Kind: proof.kind, OwnerScope: "attempt", OwnerID: e.AttemptID, DeviceID: h.DeviceID, Critical: true, Status: "closed", ProofRef: "fixture-proof:" + proof.id}
		if err := a.Store.Put(ctx, "closure", c.ResourceID, "w", c); err != nil {
			t.Fatal(err)
		}
	}
	plan := lifecycle.AppRetirement{WorkspaceID: "w", RunID: r.RunID, DeviceID: h.DeviceID, HoldID: h.HoldID, DefinitionHash: r.DefinitionHash, AppID: inputScopePrimary, InputID: "retire"}
	if err := a.Store.Put(ctx, "app_retirement", h.HoldID, "w", plan); err != nil {
		t.Fatal(err)
	}
	return a, p, h, e
}

func TestCancelledNetworkRetirementUsesOriginalInputLedgerOnce(t *testing.T) {
	for _, cancel := range []string{"run", "device"} {
		t.Run(cancel, func(t *testing.T) {
			a, p, h, _ := cancelledNetworkFixture(t)
			ctx := context.Background()
			if cancel == "device" {
				var r contracts.Run
				a.Store.Get(ctx, "run", h.OwnerID, &r)
				r.CancelRequested, r.CancelledDeviceIDs = false, []string{h.DeviceID}
				if err := a.Store.Put(ctx, "run", r.RunID, "w", r); err != nil {
					t.Fatal(err)
				}
			}
			for i := 0; i < 2; i++ {
				input, err := a.RetireRunApp(ctx, "w", h.HoldID, "retire", inputScopePrimary)
				if err != nil || input.Settlement != "settled_ok" || input.OwnerID != h.OwnerID || input.Epoch != h.Epoch {
					t.Fatal(input, err)
				}
			}
			if len(p.commands) != 1 || p.commands[0].Operation != "terminate" {
				t.Fatal("retirement was replayed", p.commands)
			}
		})
	}
}

func TestNetworkRetirementAdmissionDistinguishesOtherDeviceProgressFromGrantChanges(t *testing.T) {
	for _, mutation := range []string{"other-device-attempt", "definition", "producer", "plan", "workspace"} {
		t.Run(mutation, func(t *testing.T) {
			a, p, h, _ := cancelledNetworkFixture(t)
			ctx := context.Background()
			var change string
			switch mutation {
			case "other-device-attempt":
				change = fmt.Sprintf(`INSERT INTO docs(kind,id,workspace,body,revision,created) VALUES('attempt','other-device-attempt','w','{"attemptId":"other-device-attempt","runId":%q,"deviceId":"another-device"}',1,'fixture'); UPDATE docs SET body=json_set(body,'$.attemptIds',json('["other-device-attempt"]')),revision=revision+1 WHERE kind='run' AND id='%s';`, h.OwnerID, h.OwnerID)
			case "definition":
				change = fmt.Sprintf(`UPDATE docs SET body=json_set(body,'$.definitionHash','different-definition'),revision=revision+1 WHERE kind='run' AND id='%s';`, h.OwnerID)
			case "producer":
				change = `UPDATE docs SET body=json_set(body,'$.status','pending'),revision=revision+1 WHERE kind='closure' AND id='attempt:worker';`
			case "plan":
				change = fmt.Sprintf(`UPDATE docs SET body=json_set(body,'$.inputId','different-input'),revision=revision+1 WHERE kind='app_retirement' AND id='%s';`, h.HoldID)
			case "workspace":
				change = `UPDATE docs SET body=json_set(body,'$.apps.android','different-app'),revision=revision+1 WHERE kind='workspace' AND id='w';`
			}
			// Reproduce the real ordering: persist the unsubmitted termination,
			// then another device registers its next case before dispatch admission.
			if _, err := a.Store.DB.Exec(`CREATE TRIGGER retirement_admission_race AFTER INSERT ON docs WHEN NEW.kind='input' AND NEW.id='retire' BEGIN ` + change + ` END;`); err != nil {
				t.Fatal(err)
			}
			input, err := a.RetireRunApp(ctx, "w", h.HoldID, "retire", inputScopePrimary)
			if mutation == "other-device-attempt" {
				if err != nil || !contracts.CompletedInput(input) || len(p.commands) != 1 {
					t.Fatal("unrelated device progress blocked App retirement", input, err, len(p.commands))
				}
				if _, err := a.RetireRunApp(ctx, "w", h.HoldID, "retire", inputScopePrimary); err != nil || len(p.commands) != 1 {
					t.Fatal("queried retirement replayed its effect", err, p.commands)
				}
			} else {
				if err == nil || input.Settlement != "not_sent" || len(p.commands) != 0 {
					t.Fatal("changed retirement grant reached native input", input, err, p.commands)
				}
			}
		})
	}
}

func TestCancelledNetworkRetirementRejectsOrdinaryAndUnprovenInputs(t *testing.T) {
	for _, bad := range []string{"id", "operation", "app", "attempt", "epoch", "hold-epoch", "definition", "endpoint-state", "not-delivered", "execution-pending", "worker-pending", "worker-kind", "gate-owner", "gate-kind", "gate-device"} {
		t.Run(bad, func(t *testing.T) {
			a, p, h, endpoint := cancelledNetworkFixture(t)
			ctx := context.Background()
			id, op, attempt, app := "retire", "terminate", "", inputScopePrimary
			switch bad {
			case "id":
				id = "ordinary-input"
			case "operation":
				op = "launch"
			case "app":
				app = inputScopeSecondary
			case "attempt":
				attempt = "attempt"
				a.Store.Put(ctx, "attempt", attempt, "w", contracts.Attempt{AttemptID: attempt, RunID: h.OwnerID, DeviceID: h.DeviceID, HoldID: h.HoldID, DefinitionHash: endpoint.DefinitionHash})
			case "epoch":
				endpoint.ClientGeneration = "other-epoch"
			case "hold-epoch":
				h.Epoch = "other-epoch"
				a.Store.Put(ctx, "hold", h.HoldID, "w", h)
			case "definition":
				endpoint.DefinitionHash = "other-definition"
			case "endpoint-state":
				endpoint.State = "active"
			case "not-delivered":
				endpoint.Delivered = false
			default:
				resource := "attempt:operations"
				if bad == "worker-pending" || bad == "worker-kind" {
					resource = "attempt:worker"
				}
				if bad == "execution-pending" {
					resource = h.HoldID + ":execution"
				}
				var c contracts.ResourceClosure
				a.Store.Get(ctx, "closure", resource, &c)
				switch bad {
				case "worker-pending", "execution-pending":
					c.Status = "pending"
				case "worker-kind":
					c.Kind = "worker_process"
				case "gate-owner":
					c.OwnerScope = "run"
				case "gate-kind":
					c.Kind = "other-kind"
				case "gate-device":
					c.DeviceID = "other-device"
				}
				if err := a.Store.Put(ctx, "closure", resource, "w", c); err != nil {
					t.Fatal(err)
				}
			}
			if err := a.Store.Put(ctx, "network_endpoint", endpoint.EndpointID, "w", endpoint); err != nil {
				t.Fatal(err)
			}
			if _, err := a.input(ctx, "w", h.HoldID, attempt, id, op, map[string]any{"app": app}, "", "", nil, true); err == nil {
				t.Fatal("cancelled input admitted without retirement proof")
			}
			if len(p.commands) != 0 {
				t.Fatal("rejected input reached native provider")
			}
			inputs, err := a.Inputs(ctx, h.OwnerID)
			if err != nil || len(inputs) != 0 {
				t.Fatal(inputs, err)
			}
		})
	}
}

func TestPublicInputCannotUseInternalNetworkRetirementScope(t *testing.T) {
	a, p, h, _ := cancelledNetworkFixture(t)
	if _, err := a.Input(context.Background(), "w", h.HoldID, "", "retire", "terminate", map[string]any{"app": inputScopePrimary}, ""); err == nil || len(p.commands) != 0 {
		t.Fatal("public cancellation bypass", err, p.commands)
	}
}

func TestStoppedNetworkRetirementRequiresFreshSessionAndKeepsOwner(t *testing.T) {
	a, p, h, _ := cancelledNetworkFixture(t)
	ctx := context.Background()
	completedBindingFixture(t, a, h.DeviceID, "w")
	d, err := a.Device(ctx, h.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	d, err = a.Stop(ctx, "w", d)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.RetireRunApp(ctx, "w", h.HoldID, "retire", inputScopePrimary); err == nil || err.Error() != "APP_RETIREMENT_SESSION_NOT_READY" || len(p.commands) != 0 {
		t.Fatal("stopped session admitted network cleanup input", err, p.commands)
	}
	d, err = a.ResumeExecution(ctx, "w", d)
	if err != nil {
		t.Fatal(err)
	}
	input, err := a.RetireRunApp(ctx, "w", h.HoldID, "retire", inputScopePrimary)
	if err != nil || input.Settlement != "settled_ok" || input.Epoch != d.Epoch || len(p.commands) != 1 {
		t.Fatal(input, err, p.commands)
	}
	after, err := a.Device(ctx, h.DeviceID)
	if err != nil || after.Fenced || after.HoldID != h.HoldID {
		t.Fatal(after, err)
	}
	if _, err := a.RetireRunApp(ctx, "w", h.HoldID, "retire", inputScopePrimary); err != nil || len(p.commands) != 1 {
		t.Fatal("termination repeated", err)
	}
}

func TestInterruptedWebReleaseRequiresActualFrozenAppTermination(t *testing.T) {
	for _, bad := range []string{"", "app", "hold", "operation", "running", "worker", "worker-kind", "proof", "termination"} {
		t.Run(bad, func(t *testing.T) {
			a, p, h, _ := cancelledNetworkFixture(t)
			ctx := context.Background()
			var plan lifecycle.AppRetirement
			if _, err := a.Store.Get(ctx, "app_retirement", h.HoldID, &plan); err != nil {
				t.Fatal(err)
			}
			plan.WebInputs = []string{"web-original"}
			original := contracts.NativeInput{InputID: "web-original", HoldID: h.HoldID, OwnerID: h.OwnerID, DeviceID: h.DeviceID, AttemptID: "attempt", Operation: "web.fill", CertaintyMode: "verified_tool_receipt", Settlement: "interrupted", Payload: map[string]any{"app": inputScopePrimary}, SessionID: "old-session", ErrorCode: "NATIVE_EXECUTION_INTERRUPTED"}
			switch bad {
			case "app":
				original.Payload = map[string]any{"app": inputScopeSecondary}
			case "hold":
				original.HoldID = "other"
			case "operation":
				original.Operation = "launch"
			case "running":
				original.Settlement = "running"
			case "worker", "worker-kind":
				var c contracts.ResourceClosure
				a.Store.Get(ctx, "closure", "attempt:worker", &c)
				if bad == "worker" {
					c.Status = "pending"
				} else {
					c.Kind = "worker_process"
				}
				a.Store.Put(ctx, "closure", c.ResourceID, "w", c)
			}
			if err := a.Store.Put(ctx, "input", original.InputID, "w", original); err != nil {
				t.Fatal(err)
			}
			if err := a.Store.Put(ctx, "app_retirement", h.HoldID, "w", plan); err != nil {
				t.Fatal(err)
			}
			if a.releaseResolved(ctx, original) {
				t.Fatal("planned termination resolved past effects")
			}
			result, err := a.RetireRunApp(ctx, "w", h.HoldID, "retire", inputScopePrimary)
			if bad != "" && bad != "proof" && bad != "termination" {
				if err == nil || len(p.commands) != 0 {
					t.Fatal("unproven web source admitted cleanup", result, err, p.commands)
				}
				return
			}
			if err != nil || result.Settlement != "settled_ok" {
				t.Fatal(result, err)
			}
			closure := contracts.ResourceClosure{ResourceID: lifecycle.AppRetirementResourceID(h.HoldID), Kind: "managed_app_execution", OwnerScope: "run", OwnerID: h.OwnerID, DeviceID: h.DeviceID, Critical: true, Status: "closed", ProofRef: result.InputID}
			if bad == "proof" {
				closure.ProofRef = "other"
			}
			if bad == "termination" {
				result.Settlement = "interrupted"
				a.Store.Put(ctx, "input", result.InputID, "w", result)
			}
			if err := a.Store.Put(ctx, "closure", closure.ResourceID, "w", closure); err != nil {
				t.Fatal(err)
			}
			if a.releaseResolved(ctx, original) != (bad == "") {
				t.Fatal("release did not match actual source termination", bad)
			}
			var historical contracts.NativeInput
			a.Store.Get(ctx, "input", original.InputID, &historical)
			if !reflect.DeepEqual(original, historical) {
				t.Fatal("historical web outcome rewritten", historical)
			}
		})
	}
}

// Failed owner release keeps needs_attention even after a fresh native session
// opens. Only the pinned finalizer may terminate; ordinary input stays closed.
func TestAppRetirementKeepsNeedsAttentionOwnerUntilSourceClosure(t *testing.T) {
	a, p, h, _ := cancelledNetworkFixture(t)
	ctx := context.Background()
	h.State = "needs_attention"
	if err := a.Store.Put(ctx, "hold", h.HoldID, "w", h); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Input(ctx, "w", h.HoldID, "", "ordinary", "terminate", map[string]any{"app": inputScopePrimary}, ""); err == nil {
		t.Fatal("historical owner reopened ordinary input")
	}
	input, err := a.RetireRunApp(ctx, "w", h.HoldID, "retire", inputScopePrimary)
	if err != nil || input.Settlement != "settled_ok" || len(p.commands) != 1 {
		t.Fatal(input, err, p.commands)
	}
	after, err := a.Hold(ctx, h.HoldID, "w")
	if err != nil || after.State != "needs_attention" {
		t.Fatal("cleanup silently reopened owner", after, err)
	}
}

func TestExplorationRetiresItsOwnFrozenAppThroughTheSameLedger(t *testing.T) {
	for _, wrong := range []bool{false, true} {
		t.Run(fmt.Sprint(wrong), func(t *testing.T) {
			a, p, h, _ := cancelledNetworkFixture(t)
			ctx := context.Background()
			var run contracts.Run
			if _, err := a.Store.Get(ctx, "run", h.OwnerID, &run); err != nil {
				t.Fatal(err)
			}
			run.Kind = "exploration"
			if err := a.Store.Put(ctx, "run", run.RunID, "w", run); err != nil {
				t.Fatal(err)
			}
			app := inputScopePrimary
			if wrong {
				app = inputScopeSecondary
			}
			frozen := map[string]any{"workspaceSnapshot": contracts.Workspace{WorkspaceID: "w", Apps: map[string]string{"android": app}}}
			if err := a.Store.Put(ctx, "exploration_definition", run.DefinitionHash, "w", frozen); err != nil {
				t.Fatal(err)
			}
			input, err := a.RetireRunApp(ctx, "w", h.HoldID, "retire", inputScopePrimary)
			if wrong {
				if err == nil || len(p.commands) != 0 {
					t.Fatal("exploration escaped frozenApp", input, err, p.commands)
				}
				return
			}
			if err != nil || input.Settlement != "settled_ok" || len(p.commands) != 1 {
				t.Fatal("exploration required a different retirement owner", input, err, p.commands)
			}
		})
	}
}
