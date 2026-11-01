package authz

import (
	"context"
	"errors"
	"sync"

	"dev.vilox/engine/internal/store"
)

type mcpGate struct {
	mu       sync.Mutex
	active   int
	draining bool
	closed   bool
	changed  chan struct{}
}

func (g *mcpGate) signal() { close(g.changed); g.changed = make(chan struct{}) }

// BeginMCPRequest keeps ordinary RPCs concurrent. Self-close fences the exact
// principal; its owner then revokes, drains and scans resources in that order.
// An already authenticated open cannot publish after the cleanup scan.
func (a *Auth) BeginMCPRequest(ctx context.Context, p Principal, closing bool) (func(), error) {
	if p.Kind != "mcp" && p.Kind != "mcp-device" {
		return func() {}, nil
	}
	value, _ := a.mcpGates.LoadOrStore(p.ID, &mcpGate{changed: make(chan struct{})})
	g := value.(*mcpGate)
	for {
		g.mu.Lock()
		if !g.draining {
			if closing {
				g.draining = true
			} else {
				g.active++
			}

			g.mu.Unlock()
			break
		}
		changed := g.changed
		g.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-changed:
		}
	}
	finish := func() {
		g.mu.Lock()
		if closing {
			g.draining = false
		} else {
			g.active--
		}

		if g.closed && g.active == 0 && !g.draining {
			a.mcpGates.Delete(p.ID)
		}
		g.signal()
		g.mu.Unlock()
	}
	var current Principal
	if _, err := a.Store.Get(ctx, "principal", p.ID, &current); err != nil {
		finish()
		return nil, err
	} else if current.Revoked {
		finish()
		return nil, errors.New("CREDENTIAL_REVOKED")
	}
	return finish, nil
}

// DrainMCPRequests joins calls admitted before self-close revoked its token.
func (a *Auth) DrainMCPRequests(ctx context.Context, p Principal) error {
	value, ok := a.mcpGates.Load(p.ID)
	if !ok {
		return errors.New("MCP_CLOSE_ADMISSION_REQUIRED")
	}
	g := value.(*mcpGate)
	for {
		g.mu.Lock()
		if !g.draining {
			g.mu.Unlock()
			return errors.New("MCP_CLOSE_ADMISSION_REQUIRED")
		}
		if g.active == 0 {
			g.mu.Unlock()
			return nil
		}
		changed := g.changed
		g.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}

// CloseMCP revokes only the authenticated connection identity. The API caller
// holds the principal's drain gate until all resource closure results are durable.
func (a *Auth) CloseMCP(ctx context.Context, p Principal) error {
	if p.Kind != "mcp" && p.Kind != "mcp-device" {
		return errors.New("FORBIDDEN")
	}
	var current Principal
	revision, err := a.Store.Get(ctx, "principal", p.ID, &current)
	if err != nil {
		return err
	}
	if current.Kind != p.Kind || current.TokenHash != p.TokenHash {
		return errors.New("FORBIDDEN")
	}
	current.Revoked = true
	workspace := ""
	if current.Kind == "mcp" && len(current.Workspaces) == 1 {
		workspace = current.Workspaces[0]
	}
	if err := a.Store.Batch(ctx, []store.Doc{{Kind: "principal", ID: current.ID, Workspace: workspace, Value: current, Expected: &revision}}, "auth.mcp_closed", current.ID, nil); err != nil {
		return err
	}
	if value, ok := a.mcpGates.Load(p.ID); ok {
		g := value.(*mcpGate)
		g.mu.Lock()
		g.closed = true
		g.mu.Unlock()
	}
	return nil
}
