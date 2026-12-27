package netplane

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
)

// Only TLS's typed peer verification failure proves certificate rejection.
// An alert, a closed port or the absence of a response cannot establish it.
func upstreamFailure(err error, handshakeFailed bool) string {
	var verification *tls.CertificateVerificationError
	if errors.As(err, &verification) {
		return "upstream_tls_certificate_rejected"
	}
	if handshakeFailed {
		return "upstream_tls_handshake_failed"
	}
	return "upstream_error"
}

// upstreamTLSClientConfig trusts system roots plus the workspace's explicit
// upstream CA files.
func upstreamTLSClientConfig(environment *networkEnvironment) (*tls.Config, error) {
	if environment != nil && environment.trust != nil {
		return environment.trust.Clone(), nil
	}
	roots, err := x509.SystemCertPool()
	if err != nil {
		return nil, err
	}
	if environment != nil {
		for _, path := range environment.upstreamCAs {
			raw, err := os.ReadFile(path)
			if err != nil {
				return nil, err
			}
			found := false
			for len(raw) > 0 {
				block, rest := pem.Decode(raw)
				if block == nil {
					return nil, errors.New("NETWORK_UPSTREAM_CA_INVALID")
				}
				if block.Type != "CERTIFICATE" {
					return nil, errors.New("NETWORK_UPSTREAM_CA_INVALID")
				}
				certificate, err := x509.ParseCertificate(block.Bytes)
				if err != nil {
					return nil, fmt.Errorf("NETWORK_UPSTREAM_CA_INVALID: %w", err)
				}
				roots.AddCert(certificate)
				found = true
				raw = rest
			}
			if !found {
				return nil, errors.New("NETWORK_UPSTREAM_CA_INVALID")
			}
		}
	}
	return &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}, nil
}
