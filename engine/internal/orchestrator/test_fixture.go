package orchestrator

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/workersup"
	"golang.org/x/net/http2"
)

type fixtureRoute struct {
	RouteID       string `json:"routeId"`
	RouteProofRef string `json:"routeProofRef"`
	Origin        string `json:"origin"`
}

// A route proves reachability and ownership. A fresh handshake separately
// proves the declared application transport on that exact service.
func (o *Orchestrator) verifyTestFixture(ctx context.Context, def workersup.Definition, device contracts.Device, transport, protocol string) error {
	if (transport != "tls" && transport != "h2c") || (protocol != "" && protocol != "http2") {
		return errors.New("NETWORK_FIXTURE_REQUIREMENT_INVALID")
	}
	if o.Net == nil || o.Net.HostRoutes == nil {
		return errors.New("NETWORK_FIXTURE_ROUTE_REQUIRED")
	}
	var preparation struct {
		ServerInstance string `json:"serverInstance"`
		Devices        map[string]struct {
			RouteID      string `json:"routeId"`
			DeviceOrigin string `json:"deviceOrigin"`
			ProofRef     string `json:"proofRef"`
		} `json:"devices"`
	}
	prepared, err := json.Marshal(def.Config["labPreparation"])
	if err != nil || json.Unmarshal(prepared, &preparation) != nil || preparation.ServerInstance == "" {
		return errors.New("NETWORK_FIXTURE_ROUTE_REQUIRED")
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	if transport == "h2c" {
		selected := preparation.Devices[device.DeviceID]
		route, err := o.fixtureRoute(ctx, def.WorkspaceID, device, fixtureRoute{selected.RouteID, selected.ProofRef, selected.DeviceOrigin}, "http")
		if err != nil {
			return err
		}
		if protocol == "" {
			return nil
		}
		return verifyCleartextHTTP2(ctx, route.HostOrigin, preparation.ServerInstance)
	}
	var fixture struct {
		Version     string                  `json:"version"`
		Instance    string                  `json:"instance"`
		CADERBase64 string                  `json:"caDerBase64"`
		CASHA256    string                  `json:"caSha256"`
		LeafSHA256  string                  `json:"leafSha256"`
		Devices     map[string]fixtureRoute `json:"devices"`
	}
	raw, err := json.Marshal(def.Config["tlsFixture"])
	if err != nil || json.Unmarshal(raw, &fixture) != nil || fixture.Version != "vilox-lab-fixture-tls-2" ||
		fixture.Instance != preparation.ServerInstance || fixture.Devices[device.DeviceID].RouteID == "" {
		return errors.New("NETWORK_TLS_FIXTURE_REQUIRED")
	}
	route, err := o.fixtureRoute(ctx, def.WorkspaceID, device, fixture.Devices[device.DeviceID], "https")
	if err != nil {
		return err
	}
	anchor, err := base64.StdEncoding.DecodeString(fixture.CADERBase64)
	ca, caErr := netplane.ReadHostCA(o.Store)
	if err != nil || caErr != nil || ca == nil || !bytes.Equal(anchor, ca.Cert.Raw) || digest.Hash(anchor) != fixture.CASHA256 {
		return errors.New("NETWORK_FIXTURE_VILOX_CA_MISMATCH")
	}
	origin, err := url.Parse(route.HostOrigin)
	if err != nil || origin.Hostname() == "" || origin.Port() == "" {
		return errors.New("NETWORK_TLS_FIXTURE_NOT_READY")
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca.Cert)
	config := &tls.Config{RootCAs: roots, ServerName: origin.Hostname(), MinVersion: tls.VersionTLS12,
		NextProtos: []string{"h2", "http/1.1"}}
	conn, err := (&tls.Dialer{Config: config}).DialContext(ctx, "tcp", origin.Host)
	if err != nil {
		return errors.New("NETWORK_TLS_FIXTURE_NOT_READY")
	}
	defer conn.Close()
	state := conn.(*tls.Conn).ConnectionState()
	if len(state.PeerCertificates) == 0 || digest.Hash(state.PeerCertificates[0].Raw) != fixture.LeafSHA256 {
		return errors.New("NETWORK_TLS_FIXTURE_LEAF_CHANGED")
	}
	if protocol == "http2" && state.NegotiatedProtocol != "h2" {
		return errors.New("NETWORK_TLS_FIXTURE_HTTP2_NOT_NEGOTIATED")
	}
	return nil
}

func (o *Orchestrator) fixtureRoute(ctx context.Context, workspace string, device contracts.Device, selected fixtureRoute, scheme string) (contracts.HostServiceRoute, error) {
	if selected.RouteID == "" || selected.RouteProofRef == "" || selected.Origin == "" {
		return contracts.HostServiceRoute{}, errors.New("NETWORK_FIXTURE_ROUTE_REQUIRED")
	}
	route, err := o.Net.HostRoutes.Get(ctx, workspace, selected.RouteID)
	origin, parseErr := url.Parse(route.HostOrigin)
	if err != nil || parseErr != nil || origin.Scheme != scheme || route.State != "ready" ||
		route.RouteID != selected.RouteID || route.ProofRef != selected.RouteProofRef || route.DeviceOrigin != selected.Origin ||
		route.DeviceID != device.DeviceID || route.PlatformIdentityRef != device.PlatformIdentityRef ||
		route.BootIdentity != device.BootIdentity || route.ConnectionGeneration != device.ConnectionGeneration {
		return contracts.HostServiceRoute{}, errors.New("NETWORK_FIXTURE_ROUTE_NOT_READY")
	}
	return route, nil
}

func verifyCleartextHTTP2(ctx context.Context, origin, instance string) error {
	transport := &http2.Transport{AllowHTTP: true, DialTLSContext: func(ctx context.Context, network, addr string, _ *tls.Config) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}}
	defer transport.CloseIdleConnections()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/qa/preparation", nil)
	if err != nil {
		return err
	}
	response, err := transport.RoundTrip(request)
	if err != nil {
		return errors.New("NETWORK_FIXTURE_H2C_NOT_READY")
	}
	defer response.Body.Close()
	var declaration struct {
		Instance string `json:"instance"`
	}
	if response.ProtoMajor != 2 || response.StatusCode != http.StatusOK ||
		json.NewDecoder(http.MaxBytesReader(nil, response.Body, 64<<10)).Decode(&declaration) != nil || declaration.Instance != instance {
		return errors.New("NETWORK_FIXTURE_H2C_NOT_READY")
	}
	return nil
}
