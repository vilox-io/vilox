package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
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

const fixtureHost = "lab.vilox.test"

func serveFixture(ctx context.Context, lab *Lab, directory, httpPort, tlsPort string) (err error) {
	open := func(port string) ([]*ownedListener, string, error) {
		plan, err := parseListenAddresses([]string{net.JoinHostPort("127.0.0.1", port)})
		if err != nil {
			return nil, "", err
		}
		return plan.open(ctx)
	}
	plain, httpPort, err := open(httpPort)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, closeListeners(plain)) }()
	secure, tlsPort, err := open(tlsPort)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, closeListeners(secure)) }()
	untrusted, untrustedPort, err := open("0")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, closeListeners(untrusted)) }()

	authority, caPath, err := fixtureAuthority(directory)
	if err != nil {
		return err
	}
	certificate, err := fixtureLeaf(&authority)
	if err != nil {
		return err
	}
	untrustedCertificate, err := fixtureLeaf(nil)
	if err != nil {
		return err
	}
	lab.deviceOrigin = "https://" + net.JoinHostPort(fixtureHost, tlsPort)
	lab.untrustedTLSOrigin = "https://" + net.JoinHostPort(fixtureHost, untrustedPort)
	return serveListeners(ctx, lab, plain, secure, &certificate, untrusted, &untrustedCertificate, func() error {
		return json.NewEncoder(os.Stdout).Encode(map[string]string{
			"deviceOrigin":  lab.deviceOrigin,
			"controlOrigin": "http://" + net.JoinHostPort("127.0.0.1", httpPort),
			"upstreamCA":    caPath,
		})
	})
}

func fixtureAuthority(directory string) (tls.Certificate, string, error) {
	if err := os.MkdirAll(directory, 0700); err != nil {
		return tls.Certificate{}, "", err
	}
	authorityPath := filepath.Join(directory, "authority.pem")
	caPath := filepath.Join(directory, "ca.pem")
	material, err := os.ReadFile(authorityPath)
	if errors.Is(err, os.ErrNotExist) {
		if _, publicErr := os.Stat(caPath); publicErr == nil {
			return tls.Certificate{}, "", fmt.Errorf("existing Lab CA has no signing identity at %s", authorityPath)
		} else if !errors.Is(publicErr, os.ErrNotExist) {
			return tls.Certificate{}, "", publicErr
		}
		material, err = newFixtureAuthority()
		if err == nil {
			err = writeFixtureMaterial(authorityPath, material, os.Link)
		}
	}
	if err != nil {
		return tls.Certificate{}, "", err
	}
	authority, err := tls.X509KeyPair(material, material)
	if err != nil {
		return tls.Certificate{}, "", fmt.Errorf("load Lab CA %s: %w", authorityPath, err)
	}
	if !authority.Leaf.IsCA || !time.Now().Before(authority.Leaf.NotAfter) {
		return tls.Certificate{}, "", fmt.Errorf("invalid or expired Lab CA at %s", authorityPath)
	}
	publicPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: authority.Leaf.Raw})
	if err := writeFixtureMaterial(caPath, publicPEM, os.Rename); err != nil {
		return tls.Certificate{}, "", err
	}
	return authority, caPath, nil
}

func newFixtureAuthority() ([]byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := fixtureSerial()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	root := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "Vilox Lab Fixture CA", Organization: []string{"Vilox Lab"}},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.AddDate(10, 0, 0),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, root, root, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	publicPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	return append(publicPEM, keyPEM...), nil
}

func writeFixtureMaterial(path string, material []byte, publish func(string, string) error) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".tls-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(material)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return publish(file.Name(), path)
}

func fixtureLeaf(authority *tls.Certificate) (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	serial, err := fixtureSerial()
	if err != nil {
		return tls.Certificate{}, err
	}
	now := time.Now()
	leaf := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: fixtureHost},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(24 * time.Hour),
		DNSNames:              []string{fixtureHost},
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	parent := leaf
	signer := any(key)
	if authority != nil {
		parent, signer = authority.Leaf, authority.PrivateKey
	}
	der, err := x509.CreateCertificate(rand.Reader, leaf, parent, &key.PublicKey, signer)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}

func fixtureSerial() (*big.Int, error) {
	limit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, limit)
	if err != nil {
		return nil, err
	}
	if serial.Sign() == 0 {
		serial.SetInt64(1)
	}
	return serial, nil
}
