package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"time"
)

// A stopped local listener does not prove removal of a remote reverse mapping.
// This function records uncertainty without dispatching a platform operation.
func (n *Netplane) interruptProxyRoute(session Session, reason string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var route contracts.ProxyRoute
	revision, err := n.DB.GetInWorkspace(ctx, "proxy_route", session.RouteID, session.WorkspaceID, &route)
	if err != nil || route.SessionID != session.SessionID || route.DeviceID != session.DeviceID {
		return errors.Join(errors.New("PROXY_ROUTE_RECOVERY_OWNER_UNCONFIRMED"), err)
	}
	if route.State == "closed" && route.ProofRef != "" {
		return nil
	}
	var closure contracts.ResourceClosure
	closureRevision, err := n.DB.GetInWorkspace(ctx, "closure", route.ResourceID, session.WorkspaceID, &closure)
	if err != nil || closure.OwnerID != session.SessionID && (route.EndpointID == "" || closure.OwnerID != route.AttemptID) || closure.DeviceID != session.DeviceID || closure.Kind != "proxy_route" {
		return errors.Join(errors.New("PROXY_ROUTE_RECOVERY_RESOURCE_UNCONFIRMED"), err)
	}
	route.State, route.ErrorCode, route.UpdatedAt = "unresolved", reason, store.Now()
	closure.Status, closure.Reason = "unresolved", reason
	return n.DB.Batch(ctx, []store.Doc{{Kind: "proxy_route", ID: route.RouteID, Workspace: session.WorkspaceID, Value: route, Expected: &revision},
		{Kind: "closure", ID: route.ResourceID, Workspace: session.WorkspaceID, Value: closure, Expected: &closureRevision}}, "network.route_interrupted", route.RouteID, nil)
}

// Called only at host startup after acquiring the UID singleton: old TCP listeners and Go handlers no longer exist.
// Remote business effects and missing capture buffers are not declared settled by this local transport proof.
func (n *Netplane) Recover(ctx context.Context) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.listeners) != 0 {
		return errors.New("NETWORK_RECOVERY_REQUIRES_STARTUP")
	}
	if err := n.interruptRecordings(ctx); err != nil {
		return err
	}
	if err := n.interruptHostRouteAttempts(ctx); err != nil {
		return err
	}
	rows, err := n.DB.List(ctx, "network_session", "")
	if err != nil {
		return err
	}
	for _, raw := range rows {
		var session Session
		if err = json.Unmarshal(raw, &session); err != nil {
			return err
		}
		if session.State == "ended" {
			continue
		}
		if err := n.interruptHostRouteCapture(ctx, session); err != nil {
			return err
		}
		if session.RouteID != "" {
			// Even a direct route must be explicitly prepared against the new
			// listener. Reverse routes may still exist on their remote carrier.
			if err := n.interruptProxyRoute(session, "PROXY_ROUTE_HOST_INTERRUPTED"); err != nil {
				return err
			}
		}
		session.State = "paused"
		docs := []store.Doc{{Kind: "network_session", ID: session.SessionID, Workspace: session.WorkspaceID, Value: session}}
		bindings, err := n.DB.SessionBindingsForRecovery(ctx, session.WorkspaceID, session.SessionID)
		if err != nil {
			return err
		}
		for _, raw := range bindings {
			var binding contracts.Binding
			if err = json.Unmarshal(raw, &binding); err != nil {
				return err
			}
			if binding.SessionID != session.SessionID || binding.State == "sealed" {
				continue
			}
			binding.State = "sealed"
			binding.Ready = false
			binding.ClosedAt = store.Now()
			docs = append(docs, store.Doc{Kind: "binding", ID: binding.BindingID, Workspace: session.WorkspaceID, Value: binding})
			resource := bindingResource(binding)
			resource.Status = "closed"
			resource.ProofRef = "host-restarted-transport-closed:" + binding.BindingID
			docs = append(docs, store.Doc{Kind: "closure", ID: resource.ResourceID, Workspace: session.WorkspaceID, Value: resource})
		}
		if err = n.DB.Batch(ctx, docs, "network.host_interrupted", session.SessionID, map[string]any{"captureMayBeIncomplete": true, "manualResumeRequired": true}); err != nil {
			return err
		}
	}
	endpoints, err := n.DB.List(ctx, "network_endpoint", "")
	if err != nil {
		return err
	}
	for _, raw := range endpoints {
		var endpoint contracts.NetworkAttemptEndpoint
		if err := contracts.DecodeJSON(raw, &endpoint); err != nil {
			return err
		}
		if endpoint.State == "closed" {
			continue
		}
		if endpoint.RouteID != "" {
			if err := n.interruptProxyRoute(Session{WorkspaceID: endpoint.WorkspaceID, SessionID: endpoint.SessionID, DeviceID: endpoint.DeviceID, RouteID: endpoint.RouteID}, "PROXY_ENDPOINT_HOST_INTERRUPTED"); err != nil {
				return err
			}
		}
		endpoint.State = "unresolved"
		resource := endpointResource(endpoint)
		resource.Status, resource.Reason = "unresolved", "host transport stopped; attempt route closure and client retirement still require proof"
		if err := n.DB.Batch(ctx, []store.Doc{{Kind: "network_endpoint", ID: endpoint.EndpointID, Workspace: endpoint.WorkspaceID, Value: endpoint}, {Kind: "closure", ID: resource.ResourceID, Workspace: endpoint.WorkspaceID, Value: resource}}, "network.endpoint_interrupted", endpoint.EndpointID, nil); err != nil {
			return err
		}
	}
	flows, err := n.DB.NetworkFlowsForRecovery(ctx)
	if err != nil {
		return err
	}
	for _, source := range flows {
		var flow contracts.Flow
		if err := contracts.DecodeJSON(source.Body, &flow); err != nil {
			return err
		}
		if flow.Lifecycle != "open" {
			continue
		}
		flow.Lifecycle = "interrupted"
		flow.Incomplete = true
		flow.Error = "host_interrupted_capture"
		if source.Workspace == "" {
			return errors.New("FLOW_SCOPE_REQUIRED")
		}
		if err := n.DB.Put(ctx, "flow", flow.FlowID, source.Workspace, flow); err != nil {
			return err
		}
	}
	n.shuttingDown = false
	return nil
}
