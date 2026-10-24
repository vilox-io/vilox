package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"errors"
	"net"
	"time"
)

// CloseAttempt retires the listener before selecting its producers. Accept
// always refers to this exact endpoint, including sockets returned just before
// this fence. No registry lookup can retag them with a later attempt.
func (n *Netplane) CloseAttempt(ctx context.Context, workspace, sessionID, device, run, attempt string) (resultErr error) {
	n.mu.Lock()
	l := n.listeners[sessionID]
	if l == nil {
		n.mu.Unlock()
		return nil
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
	e.closing = true
	n.mu.Unlock()
	defer func() {
		n.mu.Lock()
		completion.err = resultErr
		close(completion.done)
		e.closeResult = nil
		n.mu.Unlock()
	}()
	var closureErr error
	if err := e.net.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
		closureErr = err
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
		if closureErr != nil || n.Routes == nil {
			closureErr = errors.Join(closureErr, errors.New("PROXY_ENDPOINT_ROUTE_CLOSE_UNCONFIRMED"))
		} else {
			persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			_, err := n.Routes.Close(persist, workspace, routeID)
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
		if !stored.Delivered {
			stored.RetirementStatus, stored.RetirementProofRef = "reclaimable", "unexposed-endpoint-closed:"+stored.EndpointID
		}
	} else {
		stored.State = "unresolved"
		resource.Status, resource.Reason = "unresolved", closureErr.Error()
	}
	err = n.DB.Batch(persist, []store.Doc{{Kind: "network_endpoint", ID: stored.EndpointID, Workspace: workspace, Value: stored, Expected: &revision}, {Kind: "closure", ID: resource.ResourceID, Workspace: workspace, Value: resource}}, "network.endpoint_closed", stored.EndpointID, map[string]any{"closed": closureErr == nil})
	e.info = stored
	if closureErr == nil && err == nil {
		delete(l.endpoints, attempt)
	}
	return errors.Join(closureErr, err)
}

// ReclaimRunEndpoints consumes proof published by the run finalizer. Each
// producer is independently closed and every worker closure is a real Wait
// receipt. App termination proof is an exact native-ledger input id.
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
			if err != nil || worker.OwnerScope != "attempt" || worker.DeviceID != device || worker.OwnerID != e.AttemptID || worker.Kind != "worker_process" || worker.Status != "closed" || worker.ProofRef == "" {
				return errors.New("NETWORK_WORKER_RETIREMENT_UNCONFIRMED")
			}
			var gate contracts.ResourceClosure
			gr, err := n.DB.GetInWorkspace(ctx, "closure", e.AttemptID+":operations", workspace, &gate)
			if err != nil || gate.OwnerScope != "attempt" || gate.Kind != "attempt_operations" || gate.DeviceID != device || gate.OwnerID != e.AttemptID || gate.Status != "closed" || gate.ProofRef == "" {
				return errors.New("NETWORK_WORKER_GATE_UNCONFIRMED")
			}
			proof = "managed-worker-retired:" + worker.ProofRef + ":" + gate.ProofRef

			var input contracts.NativeInput
			ir, err := n.DB.GetInWorkspace(ctx, "input", inputID, workspace, &input)
			if err != nil || input.OwnerID != run || input.DeviceID != device || input.Settlement != "settled_ok" || input.Receipt.InputID != input.InputID || input.Receipt.Outcome != "native_settled_ok" || input.Receipt.Epoch != input.Epoch || input.Receipt.ProviderInstance != input.ProviderInstance || input.Receipt.JournalInstanceID != input.JournalInstanceID || input.Receipt.PayloadHash != input.PayloadHash {
				return errors.New("NETWORK_APP_RETIREMENT_UNCONFIRMED")
			}
			if input.Epoch != e.ClientGeneration {
				// Cancellation advances the native fence, while the original hold
				// still owns its endpoint clients. Accept its scoped termination
				// only on that current fenced executor, before releasing the hold.
				var current contracts.Device
				dr, err := n.DB.Get(ctx, "device", device, &current)
				if err != nil || !current.Fenced || current.HoldID == "" || current.ActiveInputID != "" || current.Epoch != input.Epoch || current.ProviderInstance != input.ProviderInstance {
					return errors.New("NETWORK_APP_RETIREMENT_UNCONFIRMED")
				}
				switch input.CertaintyMode {
				case "device_journal":
					if current.JournalInstanceID != input.JournalInstanceID {
						return errors.New("NETWORK_APP_RETIREMENT_UNCONFIRMED")
					}
				case "verified_tool_receipt":
					if input.JournalInstanceID != "" {
						return errors.New("NETWORK_APP_RETIREMENT_UNCONFIRMED")
					}
				default:
					return errors.New("NETWORK_APP_RETIREMENT_UNCONFIRMED")
				}
				var hold contracts.Hold
				hr, err := n.DB.GetInWorkspace(ctx, "hold", current.HoldID, workspace, &hold)
				if err != nil || hold.HoldID != current.HoldID || hold.OwnerKind != "run" || hold.OwnerID != run || hold.DeviceID != device || hold.Epoch != e.ClientGeneration || (hold.State != "active" && hold.State != "offline_hold" && hold.State != "needs_attention") {
					return errors.New("NETWORK_APP_RETIREMENT_UNCONFIRMED")
				}
				docs = append(docs, store.Doc{Kind: "device", ID: device, Expected: &dr, ReadOnly: true}, store.Doc{Kind: "hold", ID: hold.HoldID, Workspace: workspace, Expected: &hr, ReadOnly: true})
			}
			payload, ok := input.Payload.(map[string]any)
			if !ok || payload["app"] != e.AppID || input.Operation != "terminate" && !(input.Operation == "reset" && payload["mode"] == "reinstall") {
				return errors.New("NETWORK_APP_RETIREMENT_UNCONFIRMED")
			}
			// The finalizer has closed all run input gates before accepting this
			// receipt. A later launch/unknown input invalidates its process boundary.
			inputs, err := n.DB.ListOwned(ctx, "input", workspace, run)
			if err != nil {
				return err
			}
			for _, raw := range inputs {
				var other contracts.NativeInput
				if contracts.DecodeJSON(raw, &other) != nil {
					return errors.New("NETWORK_INPUT_HISTORY_INVALID")
				}
				if other.OwnerID == run && other.DeviceID == device && (other.Settlement == "unknown_in_flight" || other.Settlement == "unknown_maybe_dispatched") {
					return errors.New("NETWORK_APP_INPUT_UNCERTAIN")
				}
				if other.OwnerID == run && other.DeviceID == device && other.CreatedAt > input.CreatedAt && other.Settlement != "not_sent" && other.Settlement != "rejected_before_effect" {
					return errors.New("NETWORK_APP_RETIREMENT_STALE")
				}
			}
			if e.RetirementInputID != input.InputID {
				return errors.New("NETWORK_APP_RETIREMENT_OWNER_CHANGED")
			}
			proof = "managed-app-retired:" + input.InputID + ":" + proof
			docs = append(docs, store.Doc{Kind: "closure", ID: worker.ResourceID, Workspace: workspace, Expected: &wr, ReadOnly: true}, store.Doc{Kind: "closure", ID: gate.ResourceID, Workspace: workspace, Expected: &gr, ReadOnly: true})
			docs = append(docs, store.Doc{Kind: "input", ID: input.InputID, Workspace: workspace, Expected: &ir, ReadOnly: true})
		}
		var stored contracts.NetworkAttemptEndpoint
		er, err := n.DB.GetInWorkspace(ctx, "network_endpoint", e.EndpointID, workspace, &stored)
		if err != nil {
			return err
		}
		stored.RetirementStatus, stored.RetirementProofRef = "reclaimable", proof
		docs = append(docs, store.Doc{Kind: "network_endpoint", ID: stored.EndpointID, Workspace: workspace, Value: stored, Expected: &er})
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
