package netplane

import (
	"crypto/tls"
	"crypto/x509"
	"log/slog"

	"dev.vilox/engine/internal/devicehostroute"
	"dev.vilox/engine/internal/store"
)

// UpstreamRoots is the Engine's one upstream trust pool: system roots plus the
// single Vilox CA when it exists. Host routes and every capture binding use it,
// so trust is decided by the certificate chain itself, never by a parameter.
func UpstreamRoots(db *store.Store) (*x509.CertPool, error) {
	ca, err := ReadHostCA(db)
	if err != nil && err.Error() != "HOST_CA_NOT_CONFIGURED" {
		return nil, err
	}
	var anchor *x509.Certificate
	if ca != nil {
		anchor = ca.Cert
	}
	return devicehostroute.UpstreamRoots(anchor)
}

// upstreamTLSClientConfig is the single upstream TLS client configuration of a
// binding. Transparent, CONNECT, HTTP/2 and host-route paths all inherit it; no
// path scans routes by endpoint to supply trust.
func (n *Netplane) upstreamTLSClientConfig() *tls.Config {
	config := &tls.Config{MinVersion: tls.VersionTLS12}
	if n.DB == nil {
		return config
	}
	roots, err := UpstreamRoots(n.DB)
	if err != nil {
		// System trust still verifies every peer; a Vilox-issued origin then
		// fails verification (CA_NOT_TRUSTED), never insecurely.
		slog.Warn("network upstream trust pool unavailable", "error", err)
		return config
	}
	config.RootCAs = roots
	return config
}
