package netplane

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"

	"dev.vilox/engine/internal/contracts"
)

// Recover runs once at Engine start. Capture sessions are live state: a
// listener and its device-side forward cannot survive a new process, so every
// leftover session is closed instead of resumed.
func (n *Netplane) Recover(ctx context.Context) error {
	n.mu.Lock()
	if len(n.listeners) != 0 {
		n.mu.Unlock()
		return errors.New("NETWORK_RECOVERY_REQUIRES_STARTUP")
	}
	n.mu.Unlock()
	// Repair TEXT endpoint bodies before any read can trip the durability gate.
	if err := n.DB.RepairNetworkEndpointBodies(ctx); err != nil {
		return err
	}
	routes, err := n.DB.List(ctx, "proxy_route", "")
	if err != nil {
		slog.Warn("list proxy routes left by previous run", "error", err)
	}
	for _, raw := range routes {
		var route contracts.ProxyRoute
		if err := contracts.DecodeJSON(raw, &route); err != nil {
			slog.Warn("decode proxy route left by previous run", "error", err)
			continue
		}
		if route.State == "closed" {
			continue
		}
		if n.Routes == nil {
			slog.Warn("close proxy route left by previous run", "routeId", route.RouteID, "error", "PROXY_ROUTE_MANAGER_UNAVAILABLE")
			continue
		}
		persist, cancel := capturePersistence(ctx)
		_, routeErr := n.Routes.Close(persist, route.WorkspaceID, route.RouteID)
		cancel()
		if routeErr != nil {
			slog.Warn("close proxy route left by previous run", "routeId", route.RouteID, "error", routeErr)
		}
	}
	rows, err := n.DB.List(ctx, "network_session", "")
	if err != nil {
		slog.Warn("list sessions left by previous run", "error", err)
	}
	for _, raw := range rows {
		var session Session
		if err = json.Unmarshal(raw, &session); err != nil {
			slog.Warn("decode session left by previous run", "error", err)
			continue
		}
		if session.State == "ended" {
			continue
		}
		if err = n.closeSession(ctx, session.WorkspaceID, session.SessionID, true); err != nil {
			slog.Warn("close session left by previous run", "sessionId", session.SessionID, "error", err)
		}
	}
	endpoints, err := n.DB.List(ctx, "network_endpoint", "")
	if err != nil {
		slog.Warn("list endpoints left by previous run", "error", err)
	}
	for _, raw := range endpoints {
		var endpoint contracts.NetworkAttemptEndpoint
		if err := contracts.DecodeJSON(raw, &endpoint); err != nil {
			slog.Warn("decode endpoint left by previous run", "error", err)
			continue
		}
		if endpoint.State == "closed" {
			continue
		}
		if endpoint.RouteID != "" && n.Routes != nil {
			persist, cancel := capturePersistence(ctx)
			_, routeErr := n.Routes.Close(persist, endpoint.WorkspaceID, endpoint.RouteID)
			cancel()
			if routeErr != nil {
				slog.Warn("close attempt route left by previous run", "endpointId", endpoint.EndpointID, "error", routeErr)
			}
		} else if endpoint.RouteID != "" {
			slog.Warn("close attempt route left by previous run", "endpointId", endpoint.EndpointID, "error", "PROXY_ROUTE_MANAGER_UNAVAILABLE")
		}
	}
	n.mu.Lock()
	n.shuttingDown = false
	n.mu.Unlock()
	return nil
}
