package devicehostroute

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"

	"dev.vilox/engine/internal/contracts"
)

// UpstreamTLSConfig binds upstream trust and peer identity to the original
// service origin. A nil declaration retains normal system certificate trust.
func UpstreamTLSConfig(origin string, material *contracts.HostServiceTLS) (*tls.Config, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Hostname() == "" || u.Scheme != "http" && u.Scheme != "https" {
		return nil, Reject("DEVICE_ROUTE_ORIGIN_INVALID")
	}
	if u.Scheme != "https" {
		if material != nil {
			return nil, Reject("DEVICE_ROUTE_TLS_HTTPS_REQUIRED")
		}
		return nil, nil
	}
	config := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: u.Hostname()}
	if material == nil {
		return config, nil
	}
	der, err := base64.StdEncoding.Strict().DecodeString(material.CaDer)
	if err != nil || base64.StdEncoding.EncodeToString(der) != material.CaDer {
		return nil, Reject("DEVICE_ROUTE_TLS_CA_INVALID")
	}
	// ParseCertificate rejects trailing bytes, including another DER certificate.
	cert, err := x509.ParseCertificate(der)
	if err != nil || !cert.BasicConstraintsValid || !cert.IsCA || cert.KeyUsage != 0 && cert.KeyUsage&x509.KeyUsageCertSign == 0 {
		return nil, Reject("DEVICE_ROUTE_TLS_CA_INVALID")
	}
	config.RootCAs = x509.NewCertPool()
	config.RootCAs.AddCert(cert)
	return config, nil
}

// UpstreamTLSConfigFor binds one current direct route to an exact capture
// endpoint. Multiple ready routes for the same endpoint are an ownership
// ambiguity and must never be resolved by list order.
func (m *Manager) UpstreamTLSConfigFor(ctx context.Context, workspace, deviceID, address string) (*tls.Config, string, error) {
	rawRoutes, err := m.db.ListReadyDirectHostRoutes(ctx, workspace, deviceID, address)
	if err != nil {
		return nil, "", err
	}
	var selected *contracts.HostServiceRoute
	for _, raw := range rawRoutes {
		var stored record
		if err := json.Unmarshal(raw, &stored); err != nil {
			return nil, "", err
		}
		if selected != nil {
			return nil, "", errors.New("HOST_ROUTE_UPSTREAM_OWNER_CONFLICT")
		}
		route := stored.HostServiceRoute
		selected = &route
	}
	if selected == nil || selected.UpstreamTls.CaDer == "" {
		return nil, "", nil
	}
	unlock, err := m.lock(ctx, selected.RouteID)
	if err != nil {
		return nil, "", err
	}
	defer unlock()
	record, closure, _, _, err := m.load(ctx, workspace, selected.RouteID)
	if err != nil {
		return nil, "", err
	}
	route := record.HostServiceRoute
	if route.State != "ready" || route.ProofRef == "" || closure.Status != "pending" || closure.ProofRef != route.ProofRef ||
		route.WorkspaceID != workspace || route.DeviceID != deviceID || route.Kind != "direct" || route.DeviceAddress != address ||
		route.StudioInstance != m.studio {
		return nil, "", errors.New("HOST_ROUTE_UPSTREAM_OWNER_CHANGED")
	}
	config, err := UpstreamTLSConfig(route.HostOrigin, &route.UpstreamTls)
	if err != nil {
		return nil, "", err
	}
	return config, route.RouteID, nil
}
