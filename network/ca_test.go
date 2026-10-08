package network

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestConcurrentLoadCAUsesOneCertificate(t *testing.T) {
	dir := t.TempDir()
	const workers = 8
	certs := make([][]byte, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := range certs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ca, err := LoadCA(dir)
			errs[i] = err
			if err == nil {
				certs[i] = ca.Certificate[0]
			}
		}(i)
	}
	wg.Wait()
	for i := range certs {
		if errs[i] != nil {
			t.Fatalf("worker %d: %v", i, errs[i])
		}
		if !bytes.Equal(certs[0], certs[i]) {
			t.Fatalf("worker %d loaded a different CA", i)
		}
	}
}

func TestExistingCATrustIdentityIsNeverRotatedImplicitly(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		notAfter time.Time
		isCA     bool
		usage    x509.KeyUsage
		valid    bool
	}{
		{"near expiry", time.Now().Add(29 * 24 * time.Hour), true, x509.KeyUsageCertSign, true},
		{"expired", time.Now().Add(-time.Minute), true, x509.KeyUsageCertSign, false},
		{"not a CA", time.Now().Add(time.Hour), false, x509.KeyUsageDigitalSignature, false},
		{"cannot sign", time.Now().Add(time.Hour), true, x509.KeyUsageDigitalSignature, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			template := x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Installed test CA"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: tc.notAfter, IsCA: tc.isCA, BasicConstraintsValid: true, KeyUsage: tc.usage}
			der, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
			if err != nil {
				t.Fatal(err)
			}
			certBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
			keyBytes := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
			for name, value := range map[string][]byte{"ca.pem": certBytes, "ca-key.pem": keyBytes} {
				if err := os.WriteFile(filepath.Join(dir, name), value, 0600); err != nil {
					t.Fatal(err)
				}
			}
			loaded, err := LoadCA(dir)
			if tc.valid {
				if err != nil || !bytes.Equal(loaded.Certificate[0], der) {
					t.Fatalf("existing trust identity changed: %v", err)
				}
			} else if err == nil {
				t.Fatal("invalid CA was accepted")
			}
			for name, original := range map[string][]byte{"ca.pem": certBytes, "ca-key.pem": keyBytes} {
				actual, err := os.ReadFile(filepath.Join(dir, name))
				if err != nil || !bytes.Equal(actual, original) {
					t.Fatalf("%s was modified: %v", name, err)
				}
			}
		})
	}
}
