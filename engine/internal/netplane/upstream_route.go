package netplane

import (
	"context"
	"errors"
	"net"

	"dev.vilox/engine/internal/devicehostroute"
)

type upstreamRouteOwnerKey struct{}

type upstreamRouteScope struct {
	owner   devicehostroute.UpstreamOwner
	request context.Context
}

// Only an actual admitted capture source supplies device-origin routing. A
// computer's ordinary proxy traffic retains its original host-network meaning.
func (n *Netplane) upstreamRouteContext(ctx context.Context, c *boundConn, b *runtimeBinding, flowID string) (context.Context, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	s := c.listener.session
	if c.sourceGrant != sourceGrant(s, b.Info) {
		return ctx, errors.New("NETWORK_CAPTURE_SOURCE_GRANT_CHANGED")
	}
	if c.sourceGrant.CaptureScope == "" {
		return ctx, nil
	}
	scope := s.Capture.Scope
	if s.Capture.ScopeHash != c.sourceGrant.CaptureScope || scope.WorkspaceID != c.sourceGrant.WorkspaceID || scope.SessionID != c.sourceGrant.SessionID || scope.DeviceID != c.sourceGrant.DeviceID {
		return ctx, errors.New("NETWORK_CAPTURE_SOURCE_SCOPE_CHANGED")
	}
	owner := devicehostroute.UpstreamOwner{WorkspaceID: scope.WorkspaceID, SessionID: scope.SessionID, BindingID: b.Info.BindingID, FlowID: flowID,
		DeviceID: scope.DeviceID, PlatformIdentityRef: scope.DeviceIdentity, BootIdentity: scope.BootIdentity}
	return context.WithValue(ctx, upstreamRouteOwnerKey{}, upstreamRouteScope{owner: owner, request: ctx}), nil
}

func (n *Netplane) dialUpstream(ctx context.Context, dialer *net.Dialer, network, address string) (net.Conn, bool, error) {
	if scope, ok := ctx.Value(upstreamRouteOwnerKey{}).(upstreamRouteScope); ok && n.HostRoutes != nil {
		// Transport may detach dialing from request cancellation. This route
		// admission still belongs to the original accepted capture request.
		dialCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		stop := context.AfterFunc(scope.request, cancel)
		defer stop()
		conn, selected, err := n.HostRoutes.DialUpstream(dialCtx, scope.owner, network, address)
		if selected {
			return conn, true, err
		}
	}
	conn, err := dialer.DialContext(ctx, network, address)
	return conn, false, err
}

func (n *Netplane) upstreamDial(environment *networkEnvironment, dialer *net.Dialer) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		effective, err := environment.effectiveAddress(address)
		if err != nil {
			return nil, err
		}
		conn, _, err := n.dialUpstream(ctx, dialer, network, effective)
		return conn, err
	}
}
