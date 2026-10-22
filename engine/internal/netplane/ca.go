package netplane

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"dev.vilox/engine/internal/privacy"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"sync"
	"time"
)

type CA struct {
	Cert   *x509.Certificate
	Key    *ecdsa.PrivateKey
	PEM    []byte
	mu     sync.Mutex
	leaves map[string]*tls.Certificate
}

func EnsureCA(keys privacy.KeyStore, workspace string) (*CA, error) {
	return workspaceCA(keys, workspace, true)
}

func ReadCA(keys privacy.KeyStore, workspace string) (*CA, error) {
	return workspaceCA(keys, workspace, false)
}

func workspaceCA(keys privacy.KeyStore, workspace string, create bool) (*CA, error) {
	name := "ca/" + workspace
	var saved struct {
		Certificate string `json:"certificate"`
		PrivateKey  string `json:"privateKey"`
	}
	b, e := keys.Get(name)
	if errors.Is(e, privacy.ErrKeyNotFound) {
		if !create {
			return nil, errors.New("WORKSPACE_CA_NOT_CONFIGURED")
		}
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil, err
		}
		serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
		if err != nil {
			return nil, err
		}
		tmpl := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "Vilox " + workspace}, NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().AddDate(2, 0, 0), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign}
		cert, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
		if err != nil {
			return nil, err
		}
		pk, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			return nil, err
		}
		saved.Certificate = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert}))
		saved.PrivateKey = string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pk}))
		b, err = json.Marshal(saved)
		if err != nil {
			return nil, err
		}
		if err = keys.Set(name, b); err != nil {
			return nil, err
		}
	} else if e != nil {
		return nil, e
	}
	if e = json.Unmarshal(b, &saved); e != nil {
		return nil, e
	}
	cb, _ := pem.Decode([]byte(saved.Certificate))
	kb, _ := pem.Decode([]byte(saved.PrivateKey))
	if cb == nil || kb == nil {
		return nil, errors.New("workspace CA corrupt")
	}
	cert, e := x509.ParseCertificate(cb.Bytes)
	if e != nil {
		return nil, e
	}
	key, e := x509.ParsePKCS8PrivateKey(kb.Bytes)
	if e != nil {
		return nil, e
	}
	ec, ok := key.(*ecdsa.PrivateKey)
	if !ok {
		return nil, errors.New("unsupported workspace CA key")
	}
	return &CA{Cert: cert, Key: ec, PEM: []byte(saved.Certificate), leaves: map[string]*tls.Certificate{}}, nil
}
func (c *CA) Leaf(host string) (*tls.Certificate, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if leaf := c.leaves[host]; leaf != nil {
		return leaf, nil
	}
	key, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		return nil, e
	}
	serial, e := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if e != nil {
		return nil, e
	}
	tmpl := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: host}, NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(24 * time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	if ip := net.ParseIP(host); ip != nil {
		tmpl.IPAddresses = []net.IP{ip}
	} else {
		tmpl.DNSNames = []string{host}
	}
	der, e := x509.CreateCertificate(rand.Reader, tmpl, c.Cert, &key.PublicKey, c.Key)
	if e != nil {
		return nil, e
	}
	leaf := &tls.Certificate{Certificate: [][]byte{der, c.Cert.Raw}, PrivateKey: key}
	if len(c.leaves) >= 256 {
		c.leaves = map[string]*tls.Certificate{}
	}
	c.leaves[host] = leaf
	return leaf, nil
}
