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
	if device.Platform == "ios" && device.Kind == "simulator" {
		return s.ensureMacProxySession(ctx, workspace)
	}
	address, source, _, err := s.deviceProxy(ctx, device)
	if err != nil {
		return "", err
	}
	listen := address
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
	case device.Kind == "simulator" && (device.Platform == "android" || device.Platform == "harmony"):
		_, portText, err := net.SplitHostPort(address)
		if err != nil {
			return fail(err)
		}
		port, err := strconv.Atoi(portText)
		if err != nil {
			return fail(err)
		}
		if _, err := s.Net.PrepareProxyRoute(ctx, workspace, session.SessionID, device, contracts.ProxyRouteRequest{Kind: "reverse", DevicePort: int64(port)}); err != nil {
			return fail(err)
		}
	}
	if device.Platform == "android" {
		if err := s.Authority.SetDeviceProxy(ctx, device, address); err != nil {
			return fail(err)
		}
	}
	return session.SessionID, nil
}

// ensureMacProxySession returns the session the Mac system proxy points at.
// iOS simulators and the Mac host share this one listener, so the session
// never carries a device; each run decides its device when it borrows.
func (s *Server) ensureMacProxySession(ctx context.Context, workspace string) (string, error) {
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(netplane.MacProxyPort))
	if owner, sessionID, ok := s.Net.ListenerAt(address); ok {
		if owner == workspace {
			return sessionID, nil
		}
		if err := s.Net.CloseSession(ctx, owner, sessionID); err != nil {
			return "", err
		}
	}
	session, err := s.Net.Open(ctx, netplane.Session{WorkspaceID: workspace,
		Owner:         contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: authz.Operator().ID},
		Address:       address,
		SourceAddress: "127.0.0.1",
		Rules:         []netplane.Rule{}})
	if err != nil {
		return "", err
	}
	fail := func(cause error) (string, error) {
		return "", errors.Join(cause, s.Net.CloseSession(ctx, workspace, session.SessionID))
	}
	w, err := s.workspace(ctx, workspace)
	if err != nil {
		return fail(err)
	}
	s.Net.SetDecryptHosts(session.SessionID, decryptHosts(w.Policy))
	if err := netplane.EnableMacSystemProxy(ctx, s.Store.Root, netplane.MacProxyPort); err != nil {
		return fail(err)
	}
	return session.SessionID, nil
}

// deviceProxy returns the fixed address a device uses to reach Vilox.
func (s *Server) deviceProxy(ctx context.Context, device contracts.Device) (address, source, mode string, err error) {
	iosSimulator := device.Platform == "ios" && device.Kind == "simulator"
	port := netplane.MacProxyPort
	if !iosSimulator {
		if port, err = netplane.DevicePort(s.Store.Root, device.PlatformIdentityRef); err != nil {
			return "", "", "", err
		}
	}
	host, source := "127.0.0.1", "127.0.0.1"
	if device.Kind == "physical" {
		lan, err := netplane.ProbeHostRouteSource(ctx, netip.MustParseAddr("223.5.5.5"), 0)
		if err != nil {
			return "", "", "", err
		}
		host, source = lan.String(), ""
	}
	switch device.Platform {
	case "android":
		mode = "automatic"
	case "ios":
		if device.Kind == "simulator" {
			mode = "mac_system"
		} else {
			mode = "manual"
		}
	default:
		mode = "manual"
	}
	return net.JoinHostPort(host, strconv.Itoa(port)), source, mode, nil
}

func (s *Server) withDeviceProxy(ctx context.Context, device contracts.Device) contracts.Device {
	address, _, mode, err := s.deviceProxy(ctx, device)
	if err != nil {
		return device
	}
	device.Proxy = contracts.DeviceProxy{Address: address, Mode: mode}
	return device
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
