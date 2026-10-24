package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/store"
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
	for _, proof := range []struct{ id, kind string }{{e.EndpointID, "network_endpoint"}, {"attempt:worker", "worker_process"}, {"attempt:operations", "attempt_operations"}} {
		c := contracts.ResourceClosure{ResourceID: proof.id, Kind: proof.kind, OwnerScope: "attempt", OwnerID: e.AttemptID, DeviceID: h.DeviceID, Critical: true, Status: "closed", ProofRef: "fixture-proof:" + proof.id}
		if err := a.Store.Put(ctx, "closure", c.ResourceID, "w", c); err != nil {
			t.Fatal(err)
		}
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
				input, err := a.RetireNetworkClient(ctx, "w", h.HoldID, "retire", inputScopePrimary)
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

func TestCancelledNetworkRetirementRejectsOrdinaryAndUnprovenInputs(t *testing.T) {
	for _, bad := range []string{"id", "operation", "app", "attempt", "epoch", "hold-epoch", "definition", "endpoint-state", "not-delivered", "execution-pending", "worker-pending", "gate-owner", "gate-kind", "gate-device"} {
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
				if bad == "worker-pending" {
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
	if _, err := a.RetireNetworkClient(ctx, "w", h.HoldID, "retire", inputScopePrimary); err == nil || err.Error() != "NETWORK_CLIENT_SESSION_NOT_READY" || len(p.commands) != 0 {
		t.Fatal("stopped session admitted network cleanup input", err, p.commands)
	}
	d, err = a.ResumeExecution(ctx, "w", d)
	if err != nil {
		t.Fatal(err)
	}
	input, err := a.RetireNetworkClient(ctx, "w", h.HoldID, "retire", inputScopePrimary)
	if err != nil || input.Settlement != "settled_ok" || input.Epoch != d.Epoch || len(p.commands) != 1 {
		t.Fatal(input, err, p.commands)
	}
	after, err := a.Device(ctx, h.DeviceID)
	if err != nil || after.Fenced || after.HoldID != h.HoldID {
		t.Fatal(after, err)
	}
	if _, err := a.RetireNetworkClient(ctx, "w", h.HoldID, "retire", inputScopePrimary); err != nil || len(p.commands) != 1 {
		t.Fatal("termination repeated", err)
	}
}
