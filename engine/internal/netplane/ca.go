package netplane

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/md5"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"github.com/vilox-io/vilox/engine/internal/store"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
)

type CA struct {
	Cert   *x509.Certificate
	Key    *ecdsa.PrivateKey
	PEM    []byte
	mu     sync.Mutex
	leaves map[string]*tls.Certificate
}

const (
	captureLeafLifetime = 365 * 24 * time.Hour
	hostCAPath          = "vilox-ca.pem"
	hostCAKeyPath       = "vilox-ca-key.pem"
)

var hostCAMu sync.Mutex

// HostCA returns the one Vilox CA. vilox-ca.pem is the certificate devices
// trust, installed by Engine on Android and iOS simulators and by the user
// elsewhere; vilox-ca-key.pem stays on this Mac and signs the per-host
// certificates the proxy presents when it decrypts HTTPS. The pair is created
// once, on first Engine start, and is never replaced afterwards.
func HostCA(db *store.Store) (*CA, error) {
	hostCAMu.Lock()
	defer hostCAMu.Unlock()
	certPath := filepath.Join(db.Root, hostCAPath)
	keyPath := filepath.Join(db.Root, hostCAKeyPath)
	certPEM, certErr := os.ReadFile(certPath)
	keyPEM, keyErr := os.ReadFile(keyPath)
	if certErr == nil && keyErr == nil {
		return parseHostCA(certPEM, keyPEM)
	}
	if !errors.Is(certErr, os.ErrNotExist) || !errors.Is(keyErr, os.ErrNotExist) {
		// One half missing would silently invalidate every installed device CA.
		return nil, errors.New("HOST_CA_CORRUPT")
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, err
	}
	tmpl := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "Vilox CA"}, NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().AddDate(2, 0, 0), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign}
	cert, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	pk, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert})
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pk})
	if err := writeHostCAFile(keyPath, keyPEM, 0o600); err != nil {
		return nil, err
	}
	if err := writeHostCAFile(certPath, certPEM, 0o600); err != nil {
		return nil, err
	}
	return parseHostCA(certPEM, keyPEM)
}

func writeHostCAFile(path string, content []byte, mode os.FileMode) error {
	if err := os.WriteFile(path, content, mode); err != nil {
		return err
	}
	return os.Chmod(path, mode)
}

func parseHostCA(certPEM, keyPEM []byte) (*CA, error) {
	cb, certRest := pem.Decode(certPEM)
	kb, keyRest := pem.Decode(keyPEM)
	if cb == nil || cb.Type != "CERTIFICATE" || kb == nil || kb.Type != "PRIVATE KEY" || len(bytes.TrimSpace(certRest)) != 0 || len(bytes.TrimSpace(keyRest)) != 0 {
		return nil, errors.New("HOST_CA_CORRUPT")
	}
	cert, e := x509.ParseCertificate(cb.Bytes)
	if e != nil || !cert.BasicConstraintsValid || !cert.IsCA || cert.CheckSignatureFrom(cert) != nil {
		return nil, errors.New("HOST_CA_CORRUPT")
	}
	now := time.Now()
	if now.Before(cert.NotBefore) {
		return nil, errors.New("HOST_CA_NOT_YET_VALID")
	}
	if !now.Before(cert.NotAfter) {
		return nil, errors.New("HOST_CA_EXPIRED")
	}
	key, e := x509.ParsePKCS8PrivateKey(kb.Bytes)
	if e != nil {
		return nil, errors.New("HOST_CA_CORRUPT")
	}
	ec, ok := key.(*ecdsa.PrivateKey)
	if !ok {
		return nil, errors.New("HOST_CA_KEY_UNSUPPORTED")
	}
	if _, err := tls.X509KeyPair(certPEM, keyPEM); err != nil {
		return nil, errors.New("HOST_CA_KEY_MISMATCH")
	}
	return &CA{Cert: cert, Key: ec, PEM: certPEM, leaves: map[string]*tls.Certificate{}}, nil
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

// installDeviceCA installs the host CA where the platform permits it and
// reports whether the trust store now contains it. Physical Android and iOS
// devices require a user-confirmed install, so the file is only delivered.
func installDeviceCA(ctx context.Context, device contracts.Device, caPath string, caPEM []byte, cert *x509.Certificate) (bool, error) {
	switch device.Platform {
	case "android":
		if device.DebugTarget == "" {
			return false, errors.New("ANDROID_DEBUG_TARGET_REQUIRED")
		}
		if device.Kind != "simulator" {
			return false, adbRun(ctx, device.DebugTarget, "push", caPath, "/sdcard/Download/vilox-ca.crt")
		}
		if err := adbRun(ctx, device.DebugTarget, "root"); err != nil {
			return false, err
		}
		if err := adbRun(ctx, device.DebugTarget, "wait-for-device"); err != nil {
			return false, err
		}
		target := "/data/misc/user/0/cacerts-added/" + androidCAName(cert)
		remote, err := adbOutput(ctx, device.DebugTarget, "shell", "cat", target)
		if err == nil && bytes.Equal(remote, caPEM) {
			return true, nil
		}
		if err := adbRun(ctx, device.DebugTarget, "push", caPath, "/data/local/tmp/vilox-ca.pem"); err != nil {
			return false, err
		}
		if err := adbRun(ctx, device.DebugTarget, "shell", "mkdir", "-p", "/data/misc/user/0/cacerts-added"); err != nil {
			return false, err
		}
		for _, args := range [][]string{
			{"shell", "cp", "/data/local/tmp/vilox-ca.pem", target},
			{"shell", "chmod", "644", target},
			{"shell", "chown", "system:system", target},
		} {
			if err := adbRun(ctx, device.DebugTarget, args...); err != nil {
				return false, err
			}
		}
		return true, nil
	case "ios":
		if device.DebugTarget == "" {
			return false, errors.New("IOS_SIMULATOR_REQUIRED")
		}
		if device.Kind != "simulator" {
			return false, nil
		}
		return true, runTool(ctx, "xcrun", "simctl", "keychain", device.DebugTarget, "add-root-cert", caPath)
	case "harmony":
		if device.DebugTarget == "" {
			return false, errors.New("HARMONY_DEBUG_TARGET_REQUIRED")
		}
		remote := "/storage/media/100/local/files/Docs/Download/vilox-ca.pem"
		if err := runTool(ctx, "hdc", "-t", device.DebugTarget, "file", "send", caPath, remote); err != nil {
			return false, err
		}
		return false, runTool(ctx, "hdc", "-t", device.DebugTarget, "shell", "aa", "start", "-a", "MainAbility", "-b", "com.ohos.certmanager")
	}
	return false, nil
}

func adbRun(ctx context.Context, target string, args ...string) error {
	return runTool(ctx, "adb", append([]string{"-s", target}, args...)...)
}

func adbOutput(ctx context.Context, target string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "adb", append([]string{"-s", target}, args...)...)
	return cmd.Output()
}

func runTool(ctx context.Context, name string, args ...string) error {
	output, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %s: %w", name, strings.Join(args, " "), strings.TrimSpace(string(output)), err)
	}
	return nil
}

func androidCAName(cert *x509.Certificate) string {
	sum := md5.Sum(cert.RawSubject)
	return fmt.Sprintf("%08x.0", binary.LittleEndian.Uint32(sum[:4]))
}
