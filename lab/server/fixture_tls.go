package main

import (
	"bytes"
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
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// FixtureTLS is public preparation material. No private key leaves the fresh
// material directory except the Lab leaf key. Engine owns the Vilox CA key.
type FixtureTLS struct {
	Version             string   `json:"version"`
	Instance            string   `json:"instance"`
	PID                 int      `json:"pid"`
	CADERBase64         string   `json:"caDerBase64"`
	CASHA256            string   `json:"caSha256"`
	LeafSHA256          string   `json:"leafSha256"`
	NotAfter            string   `json:"notAfter"`
	HTTPOrigins         []string `json:"httpOrigins"`
	TLSOrigins          []string `json:"tlsOrigins"`
	UntrustedTLSOrigins []string `json:"untrustedTlsOrigins"`
}

type labCertificateResponse struct {
	CertificatePEM string `json:"certificatePem"`
	CAPEM          string `json:"caPem"`
	CADERBase64    string `json:"caDerBase64"`
	CASHA256       string `json:"caSha256"`
	LeafSHA256     string `json:"leafSha256"`
	NotAfter       string `json:"notAfter"`
}

func fixtureCertificates(directory, instance string, ips []string, httpPort, tlsPort, untrustedTLSPort string, operatorSockets ...string) (*FixtureTLS, error) {
	if directory == "" || len(ips) == 0 {
		return nil, errors.New("fixture TLS requires a new material directory and explicit certificate IPs")
	}
	if len(operatorSockets) != 1 || operatorSockets[0] == "" || !filepath.IsAbs(operatorSockets[0]) {
		return nil, errors.New("fixture TLS requires an absolute Engine operator socket")
	}
	addresses := []net.IP{}
	canonicalAddresses := []string{}
	seen := map[string]bool{}
	for _, host := range ips {
		address := net.ParseIP(host)
		if address == nil || address.IsUnspecified() || address.IsMulticast() || seen[address.String()] {
			return nil, fmt.Errorf("invalid or duplicate fixture TLS IP: %q", host)
		}
		seen[address.String()] = true
		addresses = append(addresses, address)
		canonicalAddresses = append(canonicalAddresses, address.String())
	}
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	csr := &x509.CertificateRequest{
		Subject:     pkix.Name{CommonName: "Vilox Lab", Organization: []string{"Vilox"}},
		DNSNames:    []string{"lab.vilox.test"},
		IPAddresses: addresses,
	}
	csrDER, err := x509.CreateCertificateRequest(rand.Reader, csr, leafKey)
	if err != nil {
		return nil, err
	}
	issued, err := engineLabCertificate(context.Background(), operatorSockets[0], csrDER, canonicalAddresses)
	if err != nil {
		return nil, err
	}
	leaf, leafDER, caDER, err := validateLabCertificate(issued, &leafKey.PublicKey, addresses)
	if err != nil {
		return nil, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(leafKey)
	if err != nil {
		return nil, err
	}
	if err := os.Mkdir(directory, 0700); err != nil {
		return nil, err
	}
	for name, value := range map[string][]byte{
		"ca.der": caDER, "ca.pem": []byte(issued.CAPEM),
		"server.pem":     []byte(issued.CertificatePEM),
		"server-key.pem": pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}),
	} {
		if err = os.WriteFile(filepath.Join(directory, name), value, 0600); err != nil {
			return nil, err
		}
	}
	caHash, leafHash := sha256.Sum256(caDER), sha256.Sum256(leafDER)
	receipt := &FixtureTLS{Version: "vilox-lab-fixture-tls-2", Instance: instance, PID: os.Getpid(),
		CADERBase64: base64.StdEncoding.EncodeToString(caDER), CASHA256: hex.EncodeToString(caHash[:]),
		LeafSHA256: hex.EncodeToString(leafHash[:]), NotAfter: leaf.NotAfter.UTC().Format(time.RFC3339)}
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

func engineLabCertificate(ctx context.Context, socket string, csrDER []byte, addresses []string) (labCertificateResponse, error) {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return labCertificateResponse{}, err
	}
	body, err := json.Marshal(struct {
		Method      string         `json:"method"`
		WorkspaceID string         `json:"workspaceId"`
		RequestID   string         `json:"requestId"`
		Params      map[string]any `json:"params"`
	}{
		Method: "network.labCertificate", RequestID: fmt.Sprintf("%d:%x", time.Now().UnixMilli(), nonce[:]),
		Params: map[string]any{"csrDer": base64.StdEncoding.EncodeToString(csrDER), "addresses": addresses},
	})
	if err != nil {
		return labCertificateResponse{}, err
	}
	client := &http.Client{Transport: &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", socket)
		},
		DisableKeepAlives: true,
	}, Timeout: 15 * time.Second}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://vilox/rpc", bytes.NewReader(body))
	if err != nil {
		return labCertificateResponse{}, err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return labCertificateResponse{}, fmt.Errorf("LAB_CERTIFICATE_ENGINE_UNAVAILABLE: %w", err)
	}
	defer response.Body.Close()
	var envelope struct {
		Result json.RawMessage `json:"result"`
		Error  json.RawMessage `json:"error"`
		AsOf   string          `json:"asOf"`
	}
	decoder := json.NewDecoder(io.LimitReader(response.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&envelope); err != nil || decoder.Decode(new(any)) != io.EOF {
		return labCertificateResponse{}, errors.New("LAB_CERTIFICATE_ENGINE_RESPONSE_INVALID")
	}
	if len(envelope.Error) != 0 && !bytes.Equal(envelope.Error, []byte("null")) {
		var failure struct {
			Code string `json:"code"`
		}
		if json.Unmarshal(envelope.Error, &failure) != nil || failure.Code == "" {
			return labCertificateResponse{}, errors.New("LAB_CERTIFICATE_ENGINE_RESPONSE_INVALID")
		}
		return labCertificateResponse{}, fmt.Errorf("LAB_CERTIFICATE_ENGINE_REJECTED: %s", failure.Code)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 || len(envelope.Result) == 0 {
		return labCertificateResponse{}, errors.New("LAB_CERTIFICATE_ENGINE_RESPONSE_INVALID")
	}
	var result labCertificateResponse
	resultDecoder := json.NewDecoder(bytes.NewReader(envelope.Result))
	resultDecoder.DisallowUnknownFields()
	if err := resultDecoder.Decode(&result); err != nil || resultDecoder.Decode(new(any)) != io.EOF {
		return labCertificateResponse{}, errors.New("LAB_CERTIFICATE_ENGINE_RESPONSE_INVALID")
	}
	return result, nil
}

func parseSingleCertificatePEM(raw string) (*x509.Certificate, []byte, error) {
	block, rest := pem.Decode([]byte(raw))
	if block == nil || block.Type != "CERTIFICATE" || strings.TrimSpace(string(rest)) != "" {
		return nil, nil, errors.New("LAB_CERTIFICATE_PEM_INVALID")
	}
	certificate, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, nil, errors.New("LAB_CERTIFICATE_PEM_INVALID")
	}
	return certificate, block.Bytes, nil
}

func validateLabCertificate(issued labCertificateResponse, publicKey *ecdsa.PublicKey, addresses []net.IP) (*x509.Certificate, []byte, []byte, error) {
	leaf, leafDER, err := parseSingleCertificatePEM(issued.CertificatePEM)
	if err != nil {
		return nil, nil, nil, err
	}
	ca, caPEMDER, err := parseSingleCertificatePEM(issued.CAPEM)
	if err != nil {
		return nil, nil, nil, err
	}
	caDER, err := base64.StdEncoding.Strict().DecodeString(issued.CADERBase64)
	if err != nil || base64.StdEncoding.EncodeToString(caDER) != issued.CADERBase64 || !bytes.Equal(caDER, ca.Raw) || !bytes.Equal(caPEMDER, ca.Raw) {
		return nil, nil, nil, errors.New("LAB_CERTIFICATE_CA_INVALID")
	}
	caHash := sha256.Sum256(caDER)
	leafHash := sha256.Sum256(leafDER)
	if issued.CASHA256 != hex.EncodeToString(caHash[:]) || issued.LeafSHA256 != hex.EncodeToString(leafHash[:]) {
		return nil, nil, nil, errors.New("LAB_CERTIFICATE_HASH_MISMATCH")
	}
	if !ca.BasicConstraintsValid || !ca.IsCA || ca.KeyUsage != 0 && ca.KeyUsage&x509.KeyUsageCertSign == 0 || ca.CheckSignatureFrom(ca) != nil {
		return nil, nil, nil, errors.New("LAB_CERTIFICATE_CA_INVALID")
	}
	leafKey, ok := leaf.PublicKey.(*ecdsa.PublicKey)
	if !ok || !leafKey.Equal(publicKey) {
		return nil, nil, nil, errors.New("LAB_CERTIFICATE_KEY_MISMATCH")
	}
	if leaf.IsCA || len(leaf.DNSNames) != 1 || leaf.DNSNames[0] != "lab.vilox.test" || !sameIPs(leaf.IPAddresses, addresses) ||
		leaf.KeyUsage&x509.KeyUsageDigitalSignature == 0 ||
		len(leaf.ExtKeyUsage) != 1 || leaf.ExtKeyUsage[0] != x509.ExtKeyUsageServerAuth {
		return nil, nil, nil, errors.New("LAB_CERTIFICATE_SCOPE_INVALID")
	}
	notAfter, err := time.Parse(time.RFC3339, issued.NotAfter)
	if err != nil || !notAfter.Equal(leaf.NotAfter) || !notAfter.After(time.Now()) || notAfter.Sub(time.Now()) > 365*24*time.Hour+time.Minute {
		return nil, nil, nil, errors.New("LAB_CERTIFICATE_VALIDITY_INVALID")
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	if _, err := leaf.Verify(x509.VerifyOptions{
		Roots: roots, CurrentTime: time.Now(), KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}); err != nil {
		return nil, nil, nil, errors.New("LAB_CERTIFICATE_CHAIN_INVALID")
	}
	if err := leaf.VerifyHostname("lab.vilox.test"); err != nil {
		return nil, nil, nil, errors.New("LAB_CERTIFICATE_HOSTNAME_INVALID")
	}
	for _, address := range addresses {
		if err := leaf.VerifyHostname(address.String()); err != nil {
			return nil, nil, nil, errors.New("LAB_CERTIFICATE_HOSTNAME_INVALID")
		}
	}
	return leaf, leafDER, caDER, nil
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

func serveFixture(ctx context.Context, lab *Lab, addresses, tlsAddresses []string, directory string, ips []string, engineOperatorSocket string) (err error) {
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
	receipt, err := fixtureCertificates(directory, lab.instance, ips, hostPort, tlsPort, untrustedTLSPort, engineOperatorSocket)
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
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, err
	}
	if serial.Sign() == 0 {
		serial.SetInt64(1)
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
