package devicehostroute

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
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
