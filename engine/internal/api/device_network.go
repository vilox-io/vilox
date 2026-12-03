package api

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strconv"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/netplane"
)

// EnsureRunNetwork returns the device's long-lived proxy session, opening it
// on the device's fixed port the first time. Runs borrow it and return it.
func (s *Server) EnsureRunNetwork(ctx context.Context, workspace, deviceID, definitionHash string) (string, error) {
	device, err := s.Authority.Device(ctx, deviceID)
	if err != nil {
		return "", err
	}
	ca, err := netplane.ReadHostCA(s.Store)
	if err != nil {
		return "", err
	}
	if err := s.Authority.InstallDeviceCA(ctx, device, ca.PEM); err != nil {
		return "", err
	}
	iosSimulator := device.Platform == "ios" && device.Kind == "simulator"
	port := netplane.MacProxyPort
	if !iosSimulator {
		if port, err = netplane.DevicePort(s.Store.Root, device.PlatformIdentityRef); err != nil {
			return "", err
		}
	}
	host, source := "127.0.0.1", "127.0.0.1"
	if device.Platform == "ios" && device.Kind == "physical" {
		lan, err := netplane.ProbeHostRouteSource(ctx, netip.MustParseAddr("223.5.5.5"), 0)
		if err != nil {
			return "", err
		}
		host, source = lan.String(), ""
	}
	listen := net.JoinHostPort(host, strconv.Itoa(port))
	if owner, sessionID, ok := s.Net.ListenerAt(listen); ok {
		if owner == workspace {
			return sessionID, nil
		}
		if err := s.Net.CloseSession(ctx, owner, sessionID); err != nil {
			return "", err
		}
	}
	session, err := s.Net.Open(ctx, netplane.Session{WorkspaceID: workspace,
		Owner:    contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: authz.Operator().ID},
		DeviceID: deviceID, Address: listen, SourceAddress: source, Rules: []netplane.Rule{}})
	if err != nil {
		return "", err
	}
	fail := func(cause error) (string, error) {
		return "", errors.Join(cause, s.Net.CloseSession(ctx, workspace, session.SessionID))
	}
	switch {
	case iosSimulator:
		w, err := s.workspace(ctx, workspace)
		if err != nil {
			return fail(err)
		}
		s.Net.SetDecryptHosts(session.SessionID, decryptHosts(w.Policy))
		if err := netplane.EnableMacSystemProxy(ctx, s.Store.Root, port); err != nil {
			return fail(err)
		}
	case device.Platform == "android" || device.Platform == "harmony":
		if _, err := s.Net.PrepareProxyRoute(ctx, workspace, session.SessionID, device, contracts.ProxyRouteRequest{Kind: "reverse", DevicePort: int64(port)}); err != nil {
			return fail(err)
		}
		if err := s.Authority.SetDeviceProxy(ctx, device, port); err != nil {
			return fail(err)
		}
	}
	return session.SessionID, nil
}

// decryptHosts reads the workspace's Mac-proxy decryption list.
func decryptHosts(policy map[string]any) []string {
	hosts := []string{}
	values, _ := policy["decryptHosts"].([]any)
	for _, value := range values {
		if host, ok := value.(string); ok {
			hosts = append(hosts, host)
		}
	}
	return hosts
}
