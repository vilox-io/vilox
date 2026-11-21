package netplane

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"dev.vilox/engine/internal/store"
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

const (
	hostCARecordID      = "host"
	captureLeafLifetime = 365 * 24 * time.Hour
)

func EnsureHostCA(db *store.Store) (*CA, error) {
	ca, _, err := hostCA(context.Background(), db, true)
	return ca, err
}

func ReadHostCA(db *store.Store) (*CA, error) {
	ca, _, err := hostCA(context.Background(), db, false)
	return ca, err
}

// The revision belongs to the same validated host CA returned to the caller.
// iOS preparation includes it in its atomic listener/owner claim.
func hostCA(ctx context.Context, db *store.Store, create bool) (*CA, int64, error) {
	var saved struct {
		Certificate string `json:"certificate"`
		PrivateKey  string `json:"privateKey"`
	}
	revision, e := db.Get(ctx, "network_ca", hostCARecordID, &saved)
	if errors.Is(e, store.ErrNotFound) {
		if !create {
			return nil, 0, errors.New("HOST_CA_NOT_CONFIGURED")
		}
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil, 0, err
		}
		serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
		if err != nil {
			return nil, 0, err
		}
		tmpl := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "Vilox CA"}, NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().AddDate(2, 0, 0), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign}
		cert, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
		if err != nil {
			return nil, 0, err
		}
		pk, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			return nil, 0, err
		}
		saved.Certificate = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert}))
		saved.PrivateKey = string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pk}))
		err = db.Batch(ctx, []store.Doc{{Kind: "network_ca", ID: hostCARecordID, Value: saved, CreateOnly: true}}, "", "", nil)
		if err != nil && !errors.Is(err, store.ErrConflict) {
			return nil, 0, err
		}
		// Read the persisted winner of the first-creation CAS, including when
		// this caller created it. No existing record is replaced or rotated.
		revision, err = db.Get(ctx, "network_ca", hostCARecordID, &saved)
		if err != nil {
			return nil, 0, err
		}
	} else if e != nil {
		return nil, 0, e
	}
	cb, certRest := pem.Decode([]byte(saved.Certificate))
	kb, keyRest := pem.Decode([]byte(saved.PrivateKey))
	if cb == nil || cb.Type != "CERTIFICATE" || kb == nil || kb.Type != "PRIVATE KEY" || len(bytes.TrimSpace(certRest)) != 0 || len(bytes.TrimSpace(keyRest)) != 0 {
		return nil, 0, errors.New("HOST_CA_CORRUPT")
	}
	cert, e := x509.ParseCertificate(cb.Bytes)
	if e != nil || !cert.BasicConstraintsValid || !cert.IsCA || cert.CheckSignatureFrom(cert) != nil {
		return nil, 0, errors.New("HOST_CA_CORRUPT")
	}
	now := time.Now()
	if now.Before(cert.NotBefore) {
		return nil, 0, errors.New("HOST_CA_NOT_YET_VALID")
	}
	if !now.Before(cert.NotAfter) {
		return nil, 0, errors.New("HOST_CA_EXPIRED")
	}
	key, e := x509.ParsePKCS8PrivateKey(kb.Bytes)
	if e != nil {
		return nil, 0, errors.New("HOST_CA_CORRUPT")
	}
	ec, ok := key.(*ecdsa.PrivateKey)
	if !ok {
		return nil, 0, errors.New("HOST_CA_KEY_UNSUPPORTED")
	}
	if _, err := tls.X509KeyPair([]byte(saved.Certificate), []byte(saved.PrivateKey)); err != nil {
		return nil, 0, errors.New("HOST_CA_KEY_MISMATCH")
	}
	return &CA{Cert: cert, Key: ec, PEM: []byte(saved.Certificate), leaves: map[string]*tls.Certificate{}}, revision, nil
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
	now := time.Now()
	expires := now.Add(captureLeafLifetime)
	if expires.After(c.Cert.NotAfter) {
		expires = c.Cert.NotAfter
	}
	tmpl := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: host}, NotBefore: now.Add(-time.Minute), NotAfter: expires, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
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
