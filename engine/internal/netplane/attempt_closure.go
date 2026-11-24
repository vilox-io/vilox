package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"errors"
	"net"
	"time"
)

// CloseAttempt fences admission before retiring its native capture, listener
// and producers in that order. Accept
// always refers to this exact endpoint, including sockets returned just before
// this fence. No registry lookup can retag them with a later attempt.
func (n *Netplane) CloseAttempt(ctx context.Context, workspace, sessionID, device, run, attempt string) (resultErr error) {
	if handled, err := n.closeHostRouteAttempt(ctx, workspace, sessionID, device, run, attempt); handled || err != nil {
		return err
	}
	n.mu.Lock()
	l := n.listeners[sessionID]
	if l == nil {
		n.mu.Unlock()
		return n.closeRecoveredRunEndpoints(ctx, workspace, sessionID, device, run, attempt)
	}
	if isExplicitProxyCapture(l.session) {
		if l.session.WorkspaceID != workspace || l.session.DeviceID != device {
			n.mu.Unlock()
			return errors.New("NETWORK_SESSION_OWNER_CHANGED")
		}
		n.mu.Unlock()
		_, err := n.closeSelectedBindings(ctx, l, run, func(b *runtimeBinding) bool {
			return b != nil && b.Info.OwnerScope == "run" && b.Info.OwnerID == run && b.Info.AttemptID == attempt
		})
		return err
	}
	e := l.endpoints[attempt]
	if e == nil {
		n.mu.Unlock()
		return nil
	}
	if e.info.WorkspaceID != workspace || e.info.RunID != run || e.info.DeviceID != device {
		n.mu.Unlock()
		return errors.New("NETWORK_ENDPOINT_OWNER_CHANGED")
	}
	if completion := e.closeResult; completion != nil {
		n.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-completion.done:
			return completion.err
		}
	}
	completion := &sessionClose{done: make(chan struct{})}
	e.closeResult = completion
	endpointID := e.info.EndpointID
	identity := e.info
	e.closing = true
	// Existing keepalive/H2 connections bypass the listener's Accept fence.
	// Block their next request before capture retirement, without cancelling
	// admitted flows or releasing their original rule snapshots/producers.
	for _, binding := range append([]*runtimeBinding{e.current, l.current}, l.pending...) {
		if binding != nil && binding.Info.EndpointID == endpointID {
			binding.fenceAdmission()
		}
	}
	n.mu.Unlock()
	defer func() {
		n.mu.Lock()
		completion.err = resultErr
		close(completion.done)
		e.closeResult = nil
		n.mu.Unlock()
	}()
	// Capture retirement is evidence-bearing, but it must never prevent the
	// host-owned admission gate, listener, producers and route from closing.
	// A capture failure is retained as closure uncertainty while every local
	// effect is still cut below.
	_, iosErr := n.detachIOSAttemptCapture(ctx, workspace, identity)
	var evidenceErr error
	var closureErr error
	if iosErr != nil {
		evidenceErr = errors.Join(evidenceErr, iosErr)
	}
	_, captureErr := n.closeAttemptCapture(ctx, workspace, identity)
	if captureErr != nil {
		var unconfirmed *attemptCaptureClosureUnconfirmed
		if errors.As(captureErr, &unconfirmed) {
			closureErr = errors.Join(closureErr, captureErr)
		} else {
			evidenceErr = errors.Join(evidenceErr, captureErr)
		}
	}
	if err := e.net.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
		closureErr = errors.Join(closureErr, err)
	}
	if err := e.server.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
		closureErr = errors.Join(closureErr, err)
	}
	select {
	case <-e.done:
	case <-ctx.Done():
		closureErr = errors.Join(closureErr, errors.New("NETWORK_ENDPOINT_LISTENER_UNCONFIRMED"))
	}
	_, producerErr := n.closeSelectedBindings(ctx, l, run, func(b *runtimeBinding) bool { return b != nil && b.Info.EndpointID == endpointID })
	closureErr = errors.Join(closureErr, producerErr)
	n.mu.Lock()
	routeID := e.info.RouteID
	n.mu.Unlock()
	if routeID != "" {
		if n.Routes == nil {
			closureErr = errors.Join(closureErr, errors.New("PROXY_ENDPOINT_ROUTE_CLOSE_UNCONFIRMED"))
		} else {
			routeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			_, err := n.Routes.Close(routeCtx, workspace, routeID)
			cancel()
			closureErr = errors.Join(closureErr, err)
		}
	}
	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	n.mu.Lock()
	defer n.mu.Unlock()
	var stored contracts.NetworkAttemptEndpoint
	revision, err := n.DB.GetInWorkspace(persist, "network_endpoint", e.info.EndpointID, workspace, &stored)
	if err != nil {
		return errors.Join(closureErr, err)
	}
	resource := endpointResource(stored)
	if closureErr == nil {
		stored.State, stored.ClosedAt = "closed", store.Now()
		resource.Status, resource.ProofRef = "closed", "endpoint-producers-closed:"+stored.EndpointID
		if evidenceErr != nil {
			resource.Reason = evidenceErr.Error()
			resource.Metadata = map[string]any{"evidenceGap": evidenceErr.Error()}
		}
		if !stored.Delivered {
			stored.RetirementStatus, stored.RetirementProofRef = "reclaimable", "unexposed-endpoint-closed:"+stored.EndpointID
		}
	} else {
		stored.State = "unresolved"
		resource.Status, resource.Reason = "unresolved", closureErr.Error()
	}
	event := map[string]any{"closed": closureErr == nil}
	if evidenceErr != nil {
		event["evidenceGap"] = evidenceErr.Error()
	}
	err = n.DB.Batch(persist, []store.Doc{{Kind: "network_endpoint", ID: stored.EndpointID, Workspace: workspace, Value: stored, Expected: &revision}, {Kind: "closure", ID: resource.ResourceID, Workspace: workspace, Value: resource}}, "network.endpoint_closed", stored.EndpointID, event)
	if err == nil {
		e.info = stored
	}
	if closureErr == nil && err == nil {
		delete(l.endpoints, attempt)
	}
	return errors.Join(closureErr, err)
}

// ReclaimRunEndpoints consumes proof published by the run finalizer. Each
// producer is independently closed, including the attempt's isolated worker
// context. App termination proof is an exact native-ledger input id.
func (n *Netplane) ReclaimRunEndpoints(ctx context.Context, workspace, run, device, inputID string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	endpoints, err := n.RunEndpoints(ctx, workspace, run, device)
	if err != nil {
		return err
	}
	docs := []store.Doc{}
	for _, e := range endpoints {
		if e.RetirementStatus == "reclaimable" {
			continue
		}
		if e.State != "closed" {
			return errors.New("NETWORK_ENDPOINT_NOT_CLOSED")
		}
		var transport contracts.ResourceClosure
		tr, err := n.DB.GetInWorkspace(ctx, "closure", e.EndpointID, workspace, &transport)
		if err != nil || transport.OwnerScope != "attempt" || transport.OwnerID != e.AttemptID || transport.DeviceID != device || transport.Kind != "network_endpoint" || transport.Status != "closed" || transport.ProofRef == "" {
			return errors.New("NETWORK_ENDPOINT_CLOSURE_UNCONFIRMED")
		}
		docs = append(docs, store.Doc{Kind: "closure", ID: transport.ResourceID, Workspace: workspace, Expected: &tr, ReadOnly: true})
		if e.RouteID != "" {
			var route contracts.ProxyRoute
			rr, err := n.DB.GetInWorkspace(ctx, "proxy_route", e.RouteID, workspace, &route)
			if err != nil || route.EndpointID != e.EndpointID || route.AttemptID != e.AttemptID || route.RunID != run || route.State != "closed" || route.ProofRef == "" {
				return errors.New("NETWORK_ENDPOINT_ROUTE_NOT_CLOSED")
			}
			var closure contracts.ResourceClosure
			cr, err := n.DB.GetInWorkspace(ctx, "closure", route.ResourceID, workspace, &closure)
			if err != nil || closure.OwnerScope != "attempt" || closure.Kind != "proxy_route" || closure.OwnerID != e.AttemptID || closure.DeviceID != device || closure.Status != "closed" || closure.ProofRef != route.ProofRef {
				return errors.New("NETWORK_ENDPOINT_ROUTE_NOT_CLOSED")
			}
			docs = append(docs, store.Doc{Kind: "proxy_route", ID: route.RouteID, Workspace: workspace, Expected: &rr, ReadOnly: true}, store.Doc{Kind: "closure", ID: closure.ResourceID, Workspace: workspace, Expected: &cr, ReadOnly: true})
		}
		proof := "unexposed-endpoint-closed:" + e.EndpointID
		if e.Delivered {
			var worker contracts.ResourceClosure
			wr, err := n.DB.GetInWorkspace(ctx, "closure", e.AttemptID+":worker", workspace, &worker)
			if err != nil || worker.OwnerScope != "attempt" || worker.DeviceID != device || worker.OwnerID != e.AttemptID || worker.Kind != "worker_context" || worker.Status != "closed" || worker.ProofRef == "" {
				return errors.New("NETWORK_WORKER_RETIREMENT_UNCONFIRMED")
			}
			var gate contracts.ResourceClosure
			gr, err := n.DB.GetInWorkspace(ctx, "closure", e.AttemptID+":operations", workspace, &gate)
			if err != nil || gate.OwnerScope != "attempt" || gate.Kind != "attempt_operations" || gate.DeviceID != device || gate.OwnerID != e.AttemptID || gate.Status != "closed" || gate.ProofRef == "" {
				return errors.New("NETWORK_WORKER_GATE_UNCONFIRMED")
			}
			proof = "managed-worker-retired:" + worker.ProofRef + ":" + gate.ProofRef
			boot, bootDocs, bootRetired, bootErr := n.endpointBootRetirement(ctx, e)
			if bootErr != nil {
				return bootErr
			}
			if bootRetired {
				proof += ":" + boot.ProofRef
				docs = append(docs, bootDocs...)
			} else {

				var input contracts.NativeInput
				ir, err := n.DB.GetInWorkspace(ctx, "input", inputID, workspace, &input)
				if err != nil || input.OwnerID != run || input.DeviceID != device || input.Operation != "terminate" || input.HoldID != e.ClientGeneration || !contracts.CompletedInput(input) {
					return errors.New("NETWORK_APP_RETIREMENT_UNCONFIRMED")
				}
				payload, ok := input.Payload.(map[string]any)
				if !ok || payload["app"] != e.AppID {
					return errors.New("NETWORK_APP_RETIREMENT_UNCONFIRMED")
				}
				state, err := n.DB.InputState(ctx, run, device)
				if err != nil || state.Pending || state.AfterInput != input.InputID {
					return errors.New("NETWORK_APP_RETIREMENT_UNCONFIRMED")
				}
				var current contracts.Device
				_, err = n.DB.Get(ctx, "device", device, &current)
				if err != nil || current.HoldID != input.HoldID || current.ActiveInputID != "" {
					return errors.New("NETWORK_APP_RETIREMENT_OWNER_CHANGED")
				}
				var hold contracts.Hold
				hr, err := n.DB.GetInWorkspace(ctx, "hold", input.HoldID, workspace, &hold)
				if err != nil || hold.OwnerKind != "run" || hold.OwnerID != run || hold.DeviceID != device || hold.State == "released" {
					return errors.New("NETWORK_APP_RETIREMENT_OWNER_CHANGED")
				}
				docs = append(docs, store.DeviceBindingGuard(current), store.Doc{Kind: "hold", ID: hold.HoldID, Workspace: workspace, Expected: &hr, ReadOnly: true})
				docs = append(docs, store.Doc{Kind: "input", ID: input.InputID, Workspace: workspace, Expected: &ir, ReadOnly: true})
			}
			docs = append(docs, store.Doc{Kind: "closure", ID: worker.ResourceID, Workspace: workspace, Expected: &wr, ReadOnly: true}, store.Doc{Kind: "closure", ID: gate.ResourceID, Workspace: workspace, Expected: &gr, ReadOnly: true})
		}
		var stored contracts.NetworkAttemptEndpoint
		er, err := n.DB.GetInWorkspace(ctx, "network_endpoint", e.EndpointID, workspace, &stored)
		if err != nil {
			return err
		}
		stored.RetirementStatus, stored.RetirementProofRef = "reclaimable", proof
		docs = append(docs, store.Doc{Kind: "network_endpoint", ID: stored.EndpointID, Workspace: workspace, Value: stored, Expected: &er})
	}
	// The endpoint owner closes its delivered-client obligation in the same
	// transaction as reclamation. App termination itself belongs to the common
	// run finalizer; a separate network finalizer must not dispatch it again.
	var clients contracts.ResourceClosure
	resourceID := run + ":" + device + ":network_clients"
	cr, err := n.DB.GetInWorkspace(ctx, "closure", resourceID, workspace, &clients)
	if err == nil {
		if clients.Kind != "managed_network_client" || clients.OwnerScope != "run" || clients.OwnerID != run || clients.DeviceID != device || !clients.Critical {
			return errors.New("NETWORK_CLIENT_OWNER_CHANGED")
		}
		clients.Status, clients.ProofRef, clients.Reason = "closed", "network-clients-reclaimed:"+run+":"+device, ""
		docs = append(docs, store.Doc{Kind: "closure", ID: resourceID, Workspace: workspace, Value: clients, Expected: &cr})
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	return n.DB.Batch(ctx, docs, "network.clients_retired", run, nil)
}

// Pin one native-input identity before the finalizer can dispatch. A later
// explicit cleanup sees the same uncertain input; it cannot create a retry.
func (n *Netplane) ClaimRetirementInput(ctx context.Context, workspace, run, device, candidate string) (string, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	endpoints, err := n.RunEndpoints(ctx, workspace, run, device)
	if err != nil {
		return "", err
	}
	id := ""
	for _, e := range endpoints {
		if e.Delivered && e.RetirementInputID != "" {
			if id != "" && id != e.RetirementInputID {
				return "", errors.New("NETWORK_RETIREMENT_INPUT_CONFLICT")
			}
			id = e.RetirementInputID
		}
	}
	if id == "" {
		id = candidate
	} else if id != candidate && candidate != "" {
		var priorInput contracts.NativeInput
		if _, err := n.DB.GetInWorkspace(ctx, "input", id, workspace, &priorInput); err != nil && !errors.Is(err, store.ErrNotFound) {
			return "", err
		}
		if contracts.NativeInputUnexecuted(priorInput) && priorInput.OwnerID == run && priorInput.DeviceID == device && priorInput.Operation == "terminate" {
			id = candidate
		}
	}
	if id == "" {
		return "", errors.New("NETWORK_RETIREMENT_INPUT_REQUIRED")
	}
	docs := []store.Doc{}
	for _, e := range endpoints {
		if !e.Delivered || e.RetirementStatus == "reclaimable" {
			continue
		}
		var current contracts.NetworkAttemptEndpoint
		revision, err := n.DB.GetInWorkspace(ctx, "network_endpoint", e.EndpointID, workspace, &current)
		if err != nil {
			return "", err
		}
		current.RetirementInputID = id
		docs = append(docs, store.Doc{Kind: "network_endpoint", ID: e.EndpointID, Workspace: workspace, Value: current, Expected: &revision})
	}
	if err := n.DB.Batch(ctx, docs, "network.retirement_input_claimed", run, nil); err != nil {
		return "", err
	}
	return id, nil
}

func (n *Netplane) MarkClientRetirementUnresolved(ctx context.Context, workspace, run, device string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	endpoints, err := n.RunEndpoints(ctx, workspace, run, device)
	if err != nil {
		return err
	}
	docs := []store.Doc{}
	for _, e := range endpoints {
		if !e.Delivered || e.RetirementStatus == "reclaimable" {
			continue
		}
		revision, err := n.DB.GetInWorkspace(ctx, "network_endpoint", e.EndpointID, workspace, &e)
		if err != nil {
			return err
		}
		e.RetirementStatus = "unresolved"
		docs = append(docs, store.Doc{Kind: "network_endpoint", ID: e.EndpointID, Workspace: workspace, Value: e, Expected: &revision})
	}
	if len(docs) == 0 {
		return nil
	}
	return n.DB.Batch(ctx, docs, "network.client_retirement_unresolved", run, nil)
}
