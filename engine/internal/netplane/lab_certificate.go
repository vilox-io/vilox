package netplane

import (
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"time"
)

const LabHostname = "lab.vilox.test"

const labLeafLifetime = 365 * 24 * time.Hour

// IssueLabServer signs only a same-user, private lab's leaf. The requester's
// leaf key stays in that process; the product CA key never leaves Engine.
func (c *CA) IssueLabServer(csrDER []byte, addresses []string) ([]byte, time.Time, error) {
	request, err := x509.ParseCertificateRequest(csrDER)
	if err != nil || request.CheckSignature() != nil || request.PublicKeyAlgorithm != x509.ECDSA {
		return nil, time.Time{}, errors.New("LAB_CERTIFICATE_CSR_INVALID")
	}
	key, ok := request.PublicKey.(*ecdsa.PublicKey)
	if !ok || key.Curve.Params().Name != "P-256" {
		return nil, time.Time{}, errors.New("LAB_CERTIFICATE_KEY_INVALID")
	}
	if len(addresses) == 0 || len(addresses) > 8 {
		return nil, time.Time{}, errors.New("LAB_CERTIFICATE_ADDRESSES_INVALID")
	}
	seen := map[string]bool{}
	var ips []net.IP
	local, err := localInterfaceAddresses()
	if err != nil {
		return nil, time.Time{}, err
	}
	for _, address := range addresses {
		ip := net.ParseIP(address)
		if ip == nil || ip.IsUnspecified() || ip.IsMulticast() || seen[ip.String()] || !containsIP(local, ip) {
			return nil, time.Time{}, errors.New("LAB_CERTIFICATE_ADDRESSES_INVALID")
		}
		seen[ip.String()] = true
		ips = append(ips, ip)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, time.Time{}, err
	}
	now := time.Now().UTC().Truncate(time.Second)
	expires := now.Add(labLeafLifetime)
	template := &x509.Certificate{SerialNumber: serial,
		Subject:   pkix.Name{CommonName: "Vilox Lab", Organization: []string{"Vilox"}},
		NotBefore: now.Add(-time.Minute), NotAfter: expires, DNSNames: []string{LabHostname}, IPAddresses: ips,
		BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, template, c.Cert, key, c.Key)
	if err != nil {
		return nil, time.Time{}, err
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil || !sameIPs(leaf.IPAddresses, ips) ||
		!leaf.NotAfter.Equal(expires) || !hasServerAuth(leaf.ExtKeyUsage) {
		return nil, time.Time{}, errors.New("LAB_CERTIFICATE_ISSUE_FAILED")
	}
	roots := x509.NewCertPool()
	roots.AddCert(c.Cert)
	if _, err := leaf.Verify(x509.VerifyOptions{
		Roots: roots, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}); err != nil {
		return nil, time.Time{}, errors.New("LAB_CERTIFICATE_CHAIN_INVALID")
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), expires, nil
}

func localInterfaceAddresses() ([]net.IP, error) {
	raw, err := net.InterfaceAddrs()
	if err != nil {
		return nil, errors.New("LAB_CERTIFICATE_LOCAL_ADDRESSES_UNAVAILABLE")
	}
	addresses := make([]net.IP, 0, len(raw))
	for _, value := range raw {
		ip, _, err := net.ParseCIDR(value.String())
		if err == nil && ip != nil {
			addresses = append(addresses, ip)
		}
	}
	if len(addresses) == 0 {
		return nil, errors.New("LAB_CERTIFICATE_LOCAL_ADDRESSES_UNAVAILABLE")
	}
	return addresses, nil
}

func containsIP(addresses []net.IP, wanted net.IP) bool {
	for _, address := range addresses {
		if address.Equal(wanted) {
			return true
		}
	}
	return false
}

func sameIPs(left, right []net.IP) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if !left[index].Equal(right[index]) {
			return false
		}
	}
	return true
}

func hasServerAuth(usages []x509.ExtKeyUsage) bool {
	for _, usage := range usages {
		if usage == x509.ExtKeyUsageServerAuth {
			return true
		}
	}
	return false
}
