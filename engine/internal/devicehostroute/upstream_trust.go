package devicehostroute

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/url"

	"dev.vilox/engine/internal/contracts"
)

// UpstreamRoots is the single upstream trust decision for every HTTPS origin
// the Engine connects to for a device. It is never a caller, route or UI
// choice: ordinary servers verify against the system roots, while a leaf
// issued by the Engine-held Vilox CA (Lab fixtures, Vilox-issued services)
// verifies against that one CA. Hostname and full chain verification always
// apply; no certificate bytes are accepted from callers or stored on a route.
func UpstreamRoots(vilox *x509.Certificate) (*x509.CertPool, error) {
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		return nil, errors.Join(errors.New("UPSTREAM_SYSTEM_TRUST_UNAVAILABLE"), err)
	}
	if vilox != nil {
		pool.AddCert(vilox)
	}
	return pool, nil
}

// UpstreamTLSConfig binds the Engine trust pool and peer identity to the
// original service origin. HTTP origins carry no TLS configuration.
func UpstreamTLSConfig(origin string, roots *x509.CertPool) (*tls.Config, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Hostname() == "" || u.Scheme != "http" && u.Scheme != "https" {
		return nil, Reject("DEVICE_ROUTE_ORIGIN_INVALID")
	}
	if u.Scheme != "https" {
		return nil, nil
	}
	if roots == nil {
		return nil, Reject("UPSTREAM_SYSTEM_TRUST_UNAVAILABLE")
	}
	return &tls.Config{MinVersion: tls.VersionTLS12, ServerName: u.Hostname(), RootCAs: roots}, nil
}

// RouteTLSConfig resolves a stored route against the current Engine trust
// pool. It is the only path from a route to an upstream TLS configuration.
func (m *Manager) RouteTLSConfig(route contracts.HostServiceRoute) (*tls.Config, error) {
	return m.originTLSConfig(route.HostOrigin)
}

func (m *Manager) originTLSConfig(origin string) (*tls.Config, error) {
	if u, err := url.Parse(origin); err == nil && u.Scheme == "https" {
		if m == nil || m.Roots == nil {
			return nil, Reject("UPSTREAM_SYSTEM_TRUST_UNAVAILABLE")
		}
		roots, err := m.Roots()
		if err != nil {
			return nil, err
		}
		return UpstreamTLSConfig(origin, roots)
	}
	return UpstreamTLSConfig(origin, nil)
}

// upstreamVerifyCode maps a failed upstream TLS verification to the unified
// certificate codes; any other failure stays a host availability error.
func upstreamVerifyCode(err error) string {
	var unknown x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var invalid x509.CertificateInvalidError
	var verify *tls.CertificateVerificationError
	switch {
	case errors.As(err, &hostname):
		return "UPSTREAM_TLS_HOSTNAME_MISMATCH"
	case errors.As(err, &invalid):
		return "UPSTREAM_TLS_CERTIFICATE_INVALID"
	case errors.As(err, &unknown), errors.As(err, &verify):
		return "CA_NOT_TRUSTED"
	}
	return "DEVICE_ROUTE_HOST_UNAVAILABLE"
}
