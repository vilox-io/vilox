package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"errors"
	"net"
	"testing"
)

func TestRetirementClaimCanAdvanceOnlyAfterUnexecutedInput(t *testing.T) {
	for _, settlement := range []string{"not_sent", "dispatching-not-sent", "rejected_before_effect", "interrupted", "settled_error", "settled_ok"} {
		t.Run(settlement, func(t *testing.T) {
			n := setupNet(t)
			s := openMock(t, n, "manual")
			ctx := context.Background()
			if _, err := n.Borrow(ctx, "w", s.SessionID, s.DeviceID, "run"); err != nil {
				t.Fatal(err)
			}
			startEndpoint(t, n, s, "run", "attempt", "body")
			if _, err := n.ClaimRetirementInput(ctx, "w", "run", s.DeviceID, "original"); err != nil {
				t.Fatal(err)
			}
			input := contracts.NativeInput{InputID: "original", OwnerID: "run", DeviceID: s.DeviceID, Operation: "terminate", CertaintyMode: "native_rpc", SessionID: "session", Settlement: settlement,
				Execution: contracts.NativeExecutionReply{RequestID: "original", SessionID: "session", Status: "rejected", Code: "NATIVE_EXECUTOR_BUSY"}}
			if settlement == "not_sent" || settlement == "dispatching-not-sent" {
				input.Settlement, input.StudioState, input.Execution = "not_sent", "planned", contracts.NativeExecutionReply{}
				if settlement == "dispatching-not-sent" {
					input.StudioState = "dispatching"
				}
			}
			if err := n.DB.Put(ctx, "input", input.InputID, "w", input); err != nil {
				t.Fatal(err)
			}
			id, err := n.ClaimRetirementInput(ctx, "w", "run", s.DeviceID, "new")
			want := "original"
			if settlement == "rejected_before_effect" || settlement == "not_sent" {
				want = "new"
			}
			if err != nil || id != want {
				t.Fatal(id, err)
			}
			var original contracts.NativeInput
			if _, err := n.DB.Get(ctx, "input", input.InputID, &original); err != nil || original.Settlement != input.Settlement || original.StudioState != input.StudioState {
				t.Fatal("original result changed", original, err)
			}
		})
	}
}

func TestAttemptEndpointFailedClosureBlocksNextAttempt(t *testing.T) {
	n, s, d, probe := routeNet(t)
	prepareDirect(t, n, s, d)
	ctx := context.Background()
	if _, err := n.Borrow(ctx, "w", s.SessionID, s.DeviceID, "run"); err != nil {
		t.Fatal(err)
	}
	b, endpoint := startEndpoint(t, n, s, "run", "first", "first")
	probe.closing = func() error { return errors.New("fixture-unconfirmed-carrier-close") }
	if err := n.CloseAttempt(ctx, "w", s.SessionID, s.DeviceID, "run", "first"); err == nil {
		t.Fatal("failed route closure was accepted")
	}
	if _, err := n.ActivateRun(ctx, "w", s.DeviceID, "run", s.SessionID, "second", endpointTestClient(), "", nil, contracts.NetworkEnvironment{}); err == nil {
		t.Fatal("replacement admitted after unresolved closure")
	}
	var stored contracts.NetworkAttemptEndpoint
	if _, err := n.DB.Get(ctx, "network_endpoint", b.EndpointID, &stored); err != nil || stored.State != "unresolved" || stored.RetirementStatus == "reclaimable" {
		t.Fatal(stored, err)
	}
	if c, err := net.Dial("tcp", endpoint.ProxyAddress); err == nil {
		c.Close()
		t.Fatal("failed closure left listener accepting traffic")
	}
	probe.closing = nil
	if err := n.CloseAttempt(ctx, "w", s.SessionID, s.DeviceID, "run", "first"); err != nil {
		t.Fatal("same owner could not reconcile its closure", err)
	}
}

func TestAttemptEndpointReclaimRequiresExactProducerAndInputProofs(t *testing.T) {
	n := setupNet(t)
	s := openMock(t, n, "manual")
	ctx := context.Background()
	if _, err := n.Borrow(ctx, "w", s.SessionID, s.DeviceID, "run"); err != nil {
		t.Fatal(err)
	}
	b, _ := startEndpoint(t, n, s, "run", "attempt", "body")
	if err := n.CloseAttempt(ctx, "w", s.SessionID, s.DeviceID, "run", "attempt"); err != nil {
		t.Fatal(err)
	}
	storeRetirementFacts(t, n, "run", s.DeviceID, "attempt", "retire")
	if _, err := n.ClaimRetirementInput(ctx, "w", "run", s.DeviceID, "retire"); err != nil {
		t.Fatal(err)
	}
	var endpoint contracts.NetworkAttemptEndpoint
	n.DB.Get(ctx, "network_endpoint", b.EndpointID, &endpoint)
	var route contracts.ProxyRoute
	n.DB.Get(ctx, "proxy_route", endpoint.RouteID, &route)
	for _, id := range []string{endpoint.EndpointID, route.ResourceID, "attempt:worker", "attempt:operations"} {
		var original contracts.ResourceClosure
		if _, err := n.DB.Get(ctx, "closure", id, &original); err != nil {
			t.Fatal(err)
		}
		for _, field := range []string{"ownerScope", "ownerId", "kind", "deviceId", "status", "proofRef"} {
			t.Run(id+"/"+field, func(t *testing.T) {
				bad := original
				switch field {
				case "ownerScope":
					bad.OwnerScope = "run"
				case "ownerId":
					bad.OwnerID = "foreign"
				case "kind":
					bad.Kind = "foreign"
					if id == "attempt:worker" {
						bad.Kind = "worker_process"
					}
				case "deviceId":
					bad.DeviceID = "foreign"
				case "status":
					bad.Status = "pending"
				case "proofRef":
					bad.ProofRef = ""
				}
				if err := n.DB.Put(ctx, "closure", id, "w", bad); err != nil {
					t.Fatal(err)
				}
				if err := n.ReclaimRunEndpoints(ctx, "w", "run", s.DeviceID, "retire"); err == nil {
					t.Fatal("foreign/incomplete proof reclaimed endpoint")
				}
				if err := n.DB.Put(ctx, "closure", id, "w", original); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
	var input contracts.NativeInput
	n.DB.Get(ctx, "input", "retire", &input)
	for _, field := range []string{"owner", "device", "generation", "app", "unknown", "receipt"} {
		t.Run("input/"+field, func(t *testing.T) {
			bad := input
			switch field {
			case "owner":
				bad.OwnerID = "other-run"
			case "device":
				bad.DeviceID = "other-device"
			case "generation":
				bad.HoldID = "next-hold"
			case "app":
				bad.Payload = map[string]any{"app": "other-app"}
			case "unknown":
				bad.Settlement = "unknown_in_flight"
			case "receipt":
				bad.Execution.RequestID = "other-input"
			}
			if err := n.DB.Put(ctx, "input", "retire", "w", bad); err != nil {
				t.Fatal(err)
			}
			if err := n.ReclaimRunEndpoints(ctx, "w", "run", s.DeviceID, "retire"); err == nil {
				t.Fatal("invalid native proof reclaimed endpoint")
			}
			if err := n.DB.Put(ctx, "input", "retire", "w", input); err != nil {
				t.Fatal(err)
			}
		})
	}
	if err := n.ReclaimRunEndpoints(ctx, "w", "run", s.DeviceID, "retire"); err != nil {
		t.Fatal(err)
	}
}

func TestAttemptEndpointRestartPreservesReservationAndUnresolvedClosure(t *testing.T) {
	n := setupNet(t)
	s := openMock(t, n, "manual")
	ctx := context.Background()
	if _, err := n.Borrow(ctx, "w", s.SessionID, s.DeviceID, "run"); err != nil {
		t.Fatal(err)
	}
	b, _ := startEndpoint(t, n, s, "run", "attempt", "body")
	n.mu.Lock()
	l := n.listeners[s.SessionID]
	e := l.endpoints["attempt"]
	l.closing, e.closing = true, true
	n.mu.Unlock()
	l.net.Close()
	l.server.Close()
	e.net.Close()
	e.server.Close()
	<-l.serveDone
	<-e.done
	if _, err := n.closeBindings(ctx, l, ""); err != nil {
		t.Fatal(err)
	}
	n.mu.Lock()
	delete(n.listeners, s.SessionID)
	n.mu.Unlock()
	if err := n.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	var endpoint contracts.NetworkAttemptEndpoint
	if _, err := n.DB.Get(ctx, "network_endpoint", b.EndpointID, &endpoint); err != nil || endpoint.State != "unresolved" || endpoint.RetirementStatus != "reserved" {
		t.Fatal(endpoint, err)
	}
	var closure contracts.ResourceClosure
	if _, err := n.DB.Get(ctx, "closure", b.EndpointID, &closure); err != nil || closure.Status != "unresolved" || closure.ProofRef != "" {
		t.Fatal(closure, err)
	}
	if _, err := n.Routes.GetReady(ctx, "w", endpoint.RouteID, s.DeviceID); err == nil {
		t.Fatal("restart revived old endpoint route")
	}
	reserved, err := n.endpointReservations(ctx, "next-run")
	_, port, _ := net.SplitHostPort(endpoint.HostAddress)
	if err != nil || !reserved["host:"+port] {
		t.Fatal("restart discarded unretired client reservation", reserved, err)
	}
}

func TestAttemptEndpointRetirementUsesActualCompletionAndCurrentRunHolder(t *testing.T) {
	for _, changed := range []string{"", "tool-receipt", "holder", "hold-id", "session-reply", "interrupted", "active-input", "released"} {
		t.Run(changed, func(t *testing.T) {
			n := setupNet(t)
			s := openMock(t, n, "manual")
			ctx := context.Background()
			if _, err := n.Borrow(ctx, "w", s.SessionID, s.DeviceID, "run"); err != nil {
				t.Fatal(err)
			}
			startEndpoint(t, n, s, "run", "attempt", "body")
			if err := n.CloseAttempt(ctx, "w", s.SessionID, s.DeviceID, "run", "attempt"); err != nil {
				t.Fatal(err)
			}
			storeRetirementFacts(t, n, "run", s.DeviceID, "attempt", "retire")
			if _, err := n.ClaimRetirementInput(ctx, "w", "run", s.DeviceID, "retire"); err != nil {
				t.Fatal(err)
			}
			var input contracts.NativeInput
			var d contracts.Device
			var h contracts.Hold
			if _, err := n.DB.Get(ctx, "input", "retire", &input); err != nil {
				t.Fatal(err)
			}
			if _, err := n.DB.Get(ctx, "device", s.DeviceID, &d); err != nil {
				t.Fatal(err)
			}
			if _, err := n.DB.Get(ctx, "hold", d.HoldID, &h); err != nil {
				t.Fatal(err)
			}
			switch changed {
			case "tool-receipt":
				input.CertaintyMode = "verified_tool_receipt"
				input.Receipt = contracts.Receipt{InputID: input.InputID, SessionID: input.SessionID, PayloadHash: input.PayloadHash, Outcome: "native_settled_ok", Source: "verified_tool_receipt"}
			case "holder":
				h.OwnerID = "replacement-run"
			case "hold-id":
				input.HoldID = "replacement-hold"
			case "session-reply":
				input.Execution.SessionID = "other-session"
			case "interrupted":
				input.Execution.Status = "interrupted"
			case "active-input":
				d.ActiveInputID = "new-input"
			case "released":
				h.State = "released"
			}
			for _, row := range []store.Doc{{Kind: "input", ID: input.InputID, Workspace: "w", Value: input}, {Kind: "device", ID: d.DeviceID, Value: d}, {Kind: "hold", ID: h.HoldID, Workspace: "w", Value: h}} {
				if err := n.DB.Put(ctx, row.Kind, row.ID, row.Workspace, row.Value); err != nil {
					t.Fatal(err)
				}
			}
			err := n.ReclaimRunEndpoints(ctx, "w", "run", s.DeviceID, "retire")
			valid := changed == "" || changed == "tool-receipt"
			if (err == nil) != valid {
				t.Fatal("wrong retirement decision", changed, err)
			}
		})
	}
}

func TestAttemptEndpointRequiresManagedAppDeclaration(t *testing.T) {
	n := setupNet(t)
	s := openMock(t, n, "manual")
	ctx := context.Background()
	if _, err := n.Borrow(ctx, "w", s.SessionID, s.DeviceID, "run"); err != nil {
		t.Fatal(err)
	}
	client := endpointTestClient()
	client.AppID = ""
	b, err := n.ActivateRun(ctx, "w", s.DeviceID, "run", s.SessionID, "attempt", client, "", nil, contracts.NetworkEnvironment{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := n.ProxyEndpoint(ctx, "w", s.SessionID, s.DeviceID, "run", b.BindingID); err == nil || err.Error() != "NETWORK_MANAGED_APP_DECLARATION_REQUIRED" {
		t.Fatal(err)
	}
	if err := n.CloseAttempt(ctx, "w", s.SessionID, s.DeviceID, "run", "attempt"); err != nil {
		t.Fatal(err)
	}
}
