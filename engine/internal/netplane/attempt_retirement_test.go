package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"errors"
	"net"
	"testing"
)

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
	if _, err := n.ActivateRun(ctx, "w", s.DeviceID, "run", s.SessionID, "second", endpointTestClient(), "", nil); err == nil {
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
				bad.Epoch = "next-generation"
			case "app":
				bad.Payload = map[string]any{"app": "other-app"}
			case "unknown":
				bad.Settlement = "unknown_in_flight"
			case "receipt":
				bad.Receipt.InputID = "other-input"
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

func TestAttemptEndpointFencedRetirementRequiresOriginalHolderOnCurrentExecutor(t *testing.T) {
	for _, changed := range []string{"", "tool-receipt", "holder", "generation", "executor", "journal", "fence", "active-input"} {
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
			if _, err := n.DB.Get(ctx, "input", "retire", &input); err != nil {
				t.Fatal(err)
			}
			input.Epoch, input.Receipt.Epoch = "2", "2"
			input.CertaintyMode = "device_journal"
			input.JournalInstanceID, input.Receipt.JournalInstanceID = "journal", "journal"
			d := contracts.Device{DeviceID: s.DeviceID, HoldID: "original-hold", Epoch: "2", ProviderInstance: input.ProviderInstance, JournalInstanceID: "journal", Fenced: true}
			h := contracts.Hold{HoldID: d.HoldID, WorkspaceID: "w", DeviceID: d.DeviceID, OwnerKind: "run", OwnerID: "run", Epoch: "1", State: "needs_attention"}
			switch changed {
			case "tool-receipt":
				input.CertaintyMode, input.JournalInstanceID, input.Receipt.JournalInstanceID = "verified_tool_receipt", "", ""
			case "holder":
				h.OwnerID = "replacement-run"
			case "generation":
				h.Epoch = "replacement-generation"
			case "executor":
				d.ProviderInstance = "replacement-executor"
			case "journal":
				d.JournalInstanceID = "replacement-journal"
			case "fence":
				d.Fenced = false
			case "active-input":
				d.ActiveInputID = "in-flight"
			}
			for _, row := range []struct {
				kind, id, workspace string
				value               any
			}{{"input", input.InputID, "w", input}, {"device", d.DeviceID, "", d}, {"hold", h.HoldID, "w", h}} {
				if err := n.DB.Put(ctx, row.kind, row.id, row.workspace, row.value); err != nil {
					t.Fatal(err)
				}
			}
			err := n.ReclaimRunEndpoints(ctx, "w", "run", s.DeviceID, "retire")
			valid := changed == "" || changed == "tool-receipt"
			if valid && err != nil {
				t.Fatal(err)
			}
			if !valid && err == nil {
				t.Fatal("replacement/in-flight owner reclaimed original endpoint")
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
	b, err := n.ActivateRun(ctx, "w", s.DeviceID, "run", s.SessionID, "attempt", client, "", nil)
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
