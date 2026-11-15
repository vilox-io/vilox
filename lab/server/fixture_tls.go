package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"time"
)

// FixtureTLS is public preparation material. No private key leaves the fresh
// local directory, and neither the server nor clients install a trust anchor.
type FixtureTLS struct {
	Version     string   `json:"version"`
	Instance    string   `json:"instance"`
	PID         int      `json:"pid"`
	CADERBase64 string   `json:"caDerBase64"`
	CASHA256    string   `json:"caSha256"`
	LeafSHA256  string   `json:"leafSha256"`
	NotAfter    string   `json:"notAfter"`
	HTTPOrigins []string `json:"httpOrigins"`
	TLSOrigins  []string `json:"tlsOrigins"`
}

func fixtureCertificates(directory, instance string, ips []string, httpPort, tlsPort string) (*FixtureTLS, error) {
	if directory == "" || len(ips) == 0 {
		return nil, errors.New("fixture TLS requires a new material directory and explicit certificate IPs")
	}
	addresses := []net.IP{}
	seen := map[string]bool{}
	for _, host := range ips {
		address := net.ParseIP(host)
		if address == nil || address.IsUnspecified() || address.IsMulticast() || seen[address.String()] {
			return nil, fmt.Errorf("invalid or duplicate fixture TLS IP: %q", host)
		}
		seen[address.String()] = true
		addresses = append(addresses, address)
	}
	if err := os.Mkdir(directory, 0700); err != nil {
		return nil, err
	}
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial := func() (*big.Int, error) { return rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128)) }
	caSerial, err := serial()
	if err != nil {
		return nil, err
	}
	leafSerial, err := serial()
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	ca := &x509.Certificate{SerialNumber: caSerial, Subject: pkix.Name{CommonName: "Vilox Lab fixture " + instance},
		NotBefore: now.Add(-time.Minute), NotAfter: now.Add(12 * time.Hour), IsCA: true,
		BasicConstraintsValid: true, MaxPathLen: 0, MaxPathLenZero: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		return nil, err
	}
	// CreateCertificate derives the CA's SubjectKeyId in the encoded certificate,
	// without updating the template. Use that signed issuer so the leaf receives
	// its AuthorityKeyId and remains valid under strict chain verification.
	issuer, err := x509.ParseCertificate(caDER)
	if err != nil {
		return nil, err
	}
	leaf := &x509.Certificate{SerialNumber: leafSerial, Subject: pkix.Name{CommonName: "Vilox Lab TLS fixture"},
		NotBefore: ca.NotBefore, NotAfter: ca.NotAfter, IPAddresses: addresses,
		BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, issuer, &leafKey.PublicKey, caKey)
	if err != nil {
		return nil, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(leafKey)
	if err != nil {
		return nil, err
	}
	for name, value := range map[string][]byte{
		"ca.der": caDER, "ca.pem": pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}),
		"server.pem":     pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER}),
		"server-key.pem": pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}),
	} {
		if err = os.WriteFile(filepath.Join(directory, name), value, 0600); err != nil {
			return nil, err
		}
	}
	caHash, leafHash := sha256.Sum256(caDER), sha256.Sum256(leafDER)
	receipt := &FixtureTLS{Version: "vilox-lab-fixture-tls-1", Instance: instance, PID: os.Getpid(),
		CADERBase64: base64.StdEncoding.EncodeToString(caDER), CASHA256: hex.EncodeToString(caHash[:]),
		LeafSHA256: hex.EncodeToString(leafHash[:]), NotAfter: leaf.NotAfter.Format(time.RFC3339)}
	for _, ip := range addresses {
		receipt.HTTPOrigins = append(receipt.HTTPOrigins, "http://"+net.JoinHostPort(ip.String(), httpPort))
		receipt.TLSOrigins = append(receipt.TLSOrigins, "https://"+net.JoinHostPort(ip.String(), tlsPort))
	}
	raw, err := json.MarshalIndent(receipt, "", "  ")
	if err != nil {
		return nil, err
	}
	if err = os.WriteFile(filepath.Join(directory, "receipt.json"), append(raw, '\n'), 0600); err != nil {
		return nil, err
	}
	return receipt, nil
}

func serveFixture(ctx context.Context, lab *Lab, addresses, tlsAddresses []string, directory string, ips []string) (err error) {
	httpPlan, err := parseListenAddresses(addresses)
	if err != nil {
		return err
	}
	tlsPlan, err := parseListenAddresses(tlsAddresses)
	if err != nil {
		return err
	}
	for _, plan := range []listenPlan{httpPlan, tlsPlan} {
		if len(plan.hosts) != len(ips) {
			return errors.New("fixture IPs must exactly match HTTP and TLS listener IPs")
		}
		for _, host := range plan.hosts {
			ip := net.ParseIP(host)
			if ip == nil || ip.IsUnspecified() || ip.IsMulticast() {
				return errors.New("fixture listeners require explicit IPs")
			}
		}
		for _, host := range ips {
			found := false
			for _, listenerHost := range plan.hosts {
				found = found || net.ParseIP(listenerHost).Equal(net.ParseIP(host))
			}
			if !found {
				return errors.New("fixture IPs must exactly match HTTP and TLS listener IPs")
			}
		}
	}
	host, hostPort, err := httpPlan.open(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, closeListeners(host)) }()
	secure, tlsPort, err := tlsPlan.open(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, closeListeners(secure)) }()
	receipt, err := fixtureCertificates(directory, lab.instance, ips, hostPort, tlsPort)
	if err != nil {
		return err
	}
	lab.tlsFixture = receipt
	certificate, err := tls.LoadX509KeyPair(filepath.Join(directory, "server.pem"), filepath.Join(directory, "server-key.pem"))
	if err != nil {
		return err
	}
	return serveListeners(ctx, lab, host, secure, &certificate, func() error {
		return json.NewEncoder(os.Stdout).Encode(receipt)
	})
}
