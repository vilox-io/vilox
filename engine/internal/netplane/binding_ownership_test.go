package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"testing"
	"time"
)

func TestActivationIsOwnedBeforeDrainAndClosureRejectsNewHandlers(t *testing.T) {
	n := setupNet(t)
	session := openMock(t, n, "manual")
	if _, err := n.Borrow(context.Background(), "w", session.SessionID, "device", "run"); err != nil {
		t.Fatal(err)
	}
	if _, err := n.ActivateRun(context.Background(), "w", "device", "run", session.SessionID, "initial", endpointTestClient(), "", nil, contracts.NetworkEnvironment{}); err != nil {
		t.Fatal(err)
	}
	n.mu.Lock()
	old := n.listeners[session.SessionID].current
	n.mu.Unlock()
	if !old.enter() {
		t.Fatal("initial binding was closed")
	}
	left := false
	defer func() {
		if !left {
			old.Active.Add(-1)
		}
	}()
	finished := make(chan error, 1)
	go func() {
		_, err := n.ActivateRun(context.Background(), "w", "device", "run", session.SessionID, "initial", endpointTestClient(), "", nil, contracts.NetworkEnvironment{})
		finished <- err
	}()
	deadline := time.After(time.Second)
	var planned contracts.ResourceClosure
	for planned.ResourceID == "" {
		wake := n.DB.Wake()
		rows, err := n.DB.List(context.Background(), "closure", "w")
		if err != nil {
			t.Fatal(err)
		}
		for _, raw := range rows {
			var c contracts.ResourceClosure
			if json.Unmarshal(raw, &c) == nil && c.OwnerID == "initial" && c.Kind == "transport_binding" {
				planned = c
			}
		}
		if planned.ResourceID != "" {
			break
		}
		select {
		case <-wake:
		case <-deadline:
			t.Fatal("activation had no durable owner before draining")
		}
	}
	if !planned.Critical || planned.Status != "pending" {
		t.Fatal(planned)
	}
	select {
	case err := <-finished:
		t.Fatal("activation completed with an old producer active", err)
	default:
	}
	old.Active.Add(-1)
	left = true
	select {
	case err := <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("activation did not finish after drain")
	}
	n.mu.Lock()
	current := n.listeners[session.SessionID].current
	n.mu.Unlock()
	if _, err := n.CloseRun(context.Background(), "w", session.SessionID, "device", "run"); err != nil {
		t.Fatal(err)
	}
	if current.enter() {
		current.Active.Add(-1)
		t.Fatal("a handler entered a closed binding")
	}
	var closed contracts.ResourceClosure
	if _, err := n.DB.Get(context.Background(), "closure", planned.ResourceID, &closed); err != nil || closed.Status != "closed" || closed.ProofRef == "" {
		t.Fatal(closed, err)
	}
}
