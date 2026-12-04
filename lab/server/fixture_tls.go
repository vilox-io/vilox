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

// FixtureTLS records generated listener and certificate facts. Its CA and leaf
// public material are local files for Vilox upstream trust configuration, never
// launch material for the Lab App.
type FixtureTLS struct {
	CADERBase64         string   `json:"caDerBase64"`
	CASHA256            string   `json:"caSha256"`
	LeafSHA256          string   `json:"leafSha256"`
	NotAfter            string   `json:"notAfter"`
	HTTPOrigins         []string `json:"httpOrigins"`
	TLSOrigins          []string `json:"tlsOrigins"`
	UntrustedTLSOrigins []string `json:"untrustedTlsOrigins"`
}

func fixtureCertificates(directory string, ips []string, httpPort, tlsPort, untrustedTLSPort string) (*FixtureTLS, error) {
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

	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	caSerial, err := fixtureSerial()
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC().Truncate(time.Second)
	caTemplate := &x509.Certificate{
		SerialNumber:          caSerial,
		Subject:               pkix.Name{CommonName: "Vilox Lab Fixture CA", Organization: []string{"Vilox Lab"}},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(365 * 24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		return nil, err
	}
	caCertificate, err := x509.ParseCertificate(caDER)
	if err != nil {
		return nil, err
	}

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	leafSerial, err := fixtureSerial()
	if err != nil {
		return nil, err
	}
	leafTemplate := &x509.Certificate{
		SerialNumber:          leafSerial,
		Subject:               pkix.Name{CommonName: "Vilox Lab", Organization: []string{"Vilox"}},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(365 * 24 * time.Hour),
		DNSNames:              []string{"lab.vilox.test"},
		IPAddresses:           addresses,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTemplate, caCertificate, &leafKey.PublicKey, caKey)
	if err != nil {
		return nil, err
	}
	leaf, err := x509.ParseCertificate(leafDER)
	if err != nil {
		return nil, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(leafKey)
	if err != nil {
		return nil, err
	}
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	leafPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER})
	if err := os.Mkdir(directory, 0700); err != nil {
		return nil, err
	}
	for name, value := range map[string][]byte{
		"ca.der": caDER, "ca.pem": caPEM,
		"server.pem":     leafPEM,
		"server-key.pem": pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}),
	} {
		if err = os.WriteFile(filepath.Join(directory, name), value, 0600); err != nil {
			return nil, err
		}
	}
	caHash, leafHash := sha256.Sum256(caDER), sha256.Sum256(leafDER)
	receipt := &FixtureTLS{
		CADERBase64: base64.StdEncoding.EncodeToString(caDER),
		CASHA256:    hex.EncodeToString(caHash[:]),
		LeafSHA256:  hex.EncodeToString(leafHash[:]),
		NotAfter:    leaf.NotAfter.UTC().Format(time.RFC3339),
	}
	for _, ip := range addresses {
		receipt.HTTPOrigins = append(receipt.HTTPOrigins, "http://"+net.JoinHostPort(ip.String(), httpPort))
		receipt.TLSOrigins = append(receipt.TLSOrigins, "https://"+net.JoinHostPort(ip.String(), tlsPort))
		receipt.UntrustedTLSOrigins = append(receipt.UntrustedTLSOrigins, "https://"+net.JoinHostPort(ip.String(), untrustedTLSPort))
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

func fixtureSerial() (*big.Int, error) {
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, err
	}
	if serial.Sign() == 0 {
		serial.SetInt64(1)
	}
	return serial, nil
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
	untrustedAddresses := make([]string, 0, len(ips))
	for _, ip := range ips {
		untrustedAddresses = append(untrustedAddresses, net.JoinHostPort(ip, "0"))
	}
	untrustedPlan, err := parseListenAddresses(untrustedAddresses)
	if err != nil {
		return err
	}
	untrusted, untrustedTLSPort, err := untrustedPlan.open(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, closeListeners(untrusted)) }()
	untrustedCertificate, err := untrustedFixtureCertificate(ips)
	if err != nil {
		return err
	}
	receipt, err := fixtureCertificates(directory, ips, hostPort, tlsPort, untrustedTLSPort)
	if err != nil {
		return err
	}
	lab.tlsFixture = receipt
	certificate, err := tls.LoadX509KeyPair(filepath.Join(directory, "server.pem"), filepath.Join(directory, "server-key.pem"))
	if err != nil {
		return err
	}
	return serveListeners(ctx, lab, host, secure, &certificate, untrusted, untrustedCertificate, func() error {
		return json.NewEncoder(os.Stdout).Encode(receipt)
	})
}

func untrustedFixtureCertificate(ips []string) (*tls.Certificate, error) {
	addresses := make([]net.IP, 0, len(ips))
	for _, host := range ips {
		address := net.ParseIP(host)
		if address == nil {
			return nil, fmt.Errorf("invalid untrusted fixture TLS IP: %q", host)
		}
		addresses = append(addresses, address)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := fixtureSerial()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "Vilox Lab untrusted TLS"},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(12 * time.Hour),
		IPAddresses:           addresses,
		IsCA:                  false,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}
