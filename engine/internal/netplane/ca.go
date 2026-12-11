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
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"github.com/vilox-io/vilox/engine/internal/store"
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
	// A HarmonyOS simulator lagged the Mac by about an hour after host sleep.
	// Allow bounded clock skew when issuing local certificates.
	localCertClockSkewAllowance = 2 * time.Hour
	hostCAPath                  = "vilox-ca.pem"
	hostCAKeyPath               = "vilox-ca-key.pem"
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
	now := time.Now()
	tmpl := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "Vilox CA"}, NotBefore: now.Add(-localCertClockSkewAllowance), NotAfter: now.AddDate(2, 0, 0), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign}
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
	notBefore := now.Add(-localCertClockSkewAllowance)
	if notBefore.Before(c.Cert.NotBefore) {
		notBefore = c.Cert.NotBefore
	}
	tmpl := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: host}, NotBefore: notBefore, NotAfter: expires, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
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

// installDeviceCA delegates the certificate import to the platform provider,
// which owns how its devices trust a CA: Android simulators are rooted into
// the system store, iOS simulators go through simctl, and HarmonyOS drives the
// Certificate Manager UI. Platforms that keep the trust store behind a
// user-confirmed install report installed=false so the caller surfaces the
// manual step rather than pretending the CA is trusted.
func (n *Netplane) installDeviceCA(ctx context.Context, device contracts.Device, caPath string) (bool, error) {
	provider := n.proxyProvider(device.Platform)
	if provider == nil {
		return false, errors.New("CAPTURE_PROVIDER_UNAVAILABLE: " + device.Platform)
	}
	return provider.InstallDeviceCA(ctx, device, caPath)
}

func runTool(ctx context.Context, name string, args ...string) error {
	output, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %s: %w", name, strings.Join(args, " "), strings.TrimSpace(string(output)), err)
	}
	return nil
}

// adbOutput reads a command's stdout for the CA readiness probe, which inspects
// the trust store directly on rooted Android devices.
func adbOutput(ctx context.Context, target string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "adb", append([]string{"-s", target}, args...)...)
	return cmd.Output()
}

func androidCAName(cert *x509.Certificate) string {
	sum := md5.Sum(cert.RawSubject)
	return fmt.Sprintf("%08x.0", binary.LittleEndian.Uint32(sum[:4]))
}
