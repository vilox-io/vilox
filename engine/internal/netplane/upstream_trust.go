package netplane

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/vilox-io/vilox/engine/internal/digest"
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
	config, _, err := loadUpstreamTrust(environment)
	return config, err
}

// The reviewed identities come from the certificates admitted into this
// exact pool, even if the PEM files change before dispatch.
func loadUpstreamTrust(environment *networkEnvironment) (*tls.Config, []string, error) {
	roots, err := x509.SystemCertPool()
	if err != nil {
		return nil, nil, err
	}
	var certificates []string
	if environment != nil {
		for _, path := range environment.upstreamCAs {
			raw, err := os.ReadFile(path)
			if err != nil {
				return nil, nil, err
			}
			found := false
			for len(raw) > 0 {
				block, rest := pem.Decode(raw)
				if block == nil || block.Type != "CERTIFICATE" {
					return nil, nil, errors.New("NETWORK_UPSTREAM_CA_INVALID")
				}
				certificate, err := x509.ParseCertificate(block.Bytes)
				if err != nil {
					return nil, nil, fmt.Errorf("NETWORK_UPSTREAM_CA_INVALID: %w", err)
				}
				roots.AddCert(certificate)
				certificates = append(certificates, digest.Hash(certificate.Raw))
				found = true
				raw = rest
			}
			if !found {
				return nil, nil, errors.New("NETWORK_UPSTREAM_CA_INVALID")
			}
		}
	}
	slices.Sort(certificates)
	return &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}, slices.Compact(certificates), nil
}
