package network

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

func LoadCA(dir string) (tls.Certificate, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return tls.Certificate{}, err
	}
	lock, err := os.OpenFile(filepath.Join(dir, "ca.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return tls.Certificate{}, err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return tls.Certificate{}, err
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	certPath, keyPath := filepath.Join(dir, "ca.pem"), filepath.Join(dir, "ca-key.pem")
	if _, err := os.Stat(certPath); err == nil {
		cert, loadErr := tls.LoadX509KeyPair(certPath, keyPath)
		if loadErr != nil {
			return tls.Certificate{}, loadErr
		}
		leaf, parseErr := x509.ParseCertificate(cert.Certificate[0])
		if parseErr != nil {
			return tls.Certificate{}, parseErr
		}
		// Refuse to sign leaves with a non-CA pem; leaf swapped in by mistake
		// would otherwise sign new certs that clients reject at pinning time.
		if !leaf.IsCA {
			return tls.Certificate{}, fmt.Errorf("CA certificate is not marked as a certificate authority; refusing to use")
		}
		// Rotate before expiry so freshly signed leaves stay valid for the full
		// session; a 30-day margin covers the common 24h run window plus slack.
		if time.Until(leaf.NotAfter) < 30*24*time.Hour {
			backup := certPath + "." + leaf.NotAfter.Format("20060102") + ".bak"
			if err := os.Rename(certPath, backup); err != nil {
				return tls.Certificate{}, err
			}
			keyBackup := keyPath + "." + leaf.NotAfter.Format("20060102") + ".bak"
			if err := os.Rename(keyPath, keyBackup); err != nil {
				// The cert is already renamed away. If we leave it there, the next
				// load finds no cert but a live key and refuses forever ("key exists
				// without certificate"). Roll the cert back so the pair stays intact
				// and this run simply keeps using the not-yet-expired cert.
				if restore := os.Rename(backup, certPath); restore != nil {
					return tls.Certificate{}, fmt.Errorf("CA key rotation failed (%w) and certificate restore failed (%v); inspect %s", err, restore, dir)
				}
				return tls.Certificate{}, err
			}
			// Fall through to the fresh-generation path below.
		} else {
			cert.Leaf = leaf
			return cert, nil
		}
	} else if !os.IsNotExist(err) {
		return tls.Certificate{}, err
	}
	if _, err := os.Stat(keyPath); err == nil {
		return tls.Certificate{}, fmt.Errorf("CA key exists without certificate; refusing to overwrite")
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return tls.Certificate{}, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return tls.Certificate{}, err
	}
	template := x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "Vela local test CA"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(1, 0, 0), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, err
	}
	if err = os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}), 0600); err != nil {
		return tls.Certificate{}, err
	}
	if err = os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0644); err != nil {
		return tls.Certificate{}, err
	}
	return tls.LoadX509KeyPair(certPath, keyPath)
}
