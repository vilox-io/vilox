package providers

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"dev.vilox/engine/internal/contracts"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type PrepareError struct {
	Code         string
	BeforeEffect bool
}

func (e *PrepareError) Error() string { return e.Code }

type NativeBootstrap struct {
	DeviceID          string   `json:"deviceId"`
	ControllerBinding string   `json:"controllerBinding"`
	Port              int      `json:"port"`
	ListenHost        string   `json:"listenHost"`
	CAPEM             string   `json:"caPEM"`
	ServerPKCS12      string   `json:"serverPKCS12"`
	Password          string   `json:"password"`
	ServerCertPEM     string   `json:"serverCertPEM"`
	ServerKeyPEM      string   `json:"serverKeyPEM"`
	AllowedApps       []string `json:"allowedApps"`
	InstallationKey   string   `json:"installationKey,omitempty"`
}
type ClientBundle struct {
	CA          string `json:"ca"`
	Certificate string `json:"certificate"`
	PrivateKey  string `json:"privateKey"`
	ServerName  string `json:"serverName"`
}

func randomID() string {
	b := make([]byte, 16)
	if _, e := rand.Read(b); e != nil {
		panic(e)
	}
	return hex.EncodeToString(b)
}
func serial() (*big.Int, error) { return rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128)) }
func privatePEM(key *ecdsa.PrivateKey) (string, error) {
	b, e := x509.MarshalPKCS8PrivateKey(key)
	if e != nil {
		return "", e
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: b})), nil
}
func GenerateBootstrap(ctx context.Context, root, device, listen string, port int, apps []string) (NativeBootstrap, ClientBundle, error) {
	return generateBootstrap(ctx, root, device, listen, port, apps, nil)
}
func GeneratePublicBootstrap(ctx context.Context, root, device, listen string, port int, apps []string, publicDER []byte) (NativeBootstrap, ClientBundle, error) {
	return generateBootstrap(ctx, root, device, listen, port, apps, publicDER)
}
func generateBootstrap(ctx context.Context, root, device, listen string, port int, apps []string, publicDER []byte) (NativeBootstrap, ClientBundle, error) {
	var b NativeBootstrap
	var c ClientBundle
	caKey, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		return b, c, e
	}
	s, e := serial()
	if e != nil {
		return b, c, e
	}
	now := time.Now()
	caTemplate := &x509.Certificate{SerialNumber: s, Subject: pkix.Name{CommonName: "Vilox native channel " + device}, NotBefore: now.Add(-time.Minute), NotAfter: now.AddDate(1, 0, 0), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	caDER, e := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if e != nil {
		return b, c, e
	}
	ca, e := x509.ParseCertificate(caDER)
	if e != nil {
		return b, c, e
	}
	caPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}))
	serverName := "vilox-" + strings.ReplaceAll(device, "_", "-") + ".local"
	var serverKey *ecdsa.PrivateKey
	var serverPublic any
	if publicDER == nil {
		serverKey, e = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if e != nil {
			return b, c, e
		}
		serverPublic = &serverKey.PublicKey
	} else {
		parsed, err := x509.ParsePKIXPublicKey(publicDER)
		if err != nil {
			return b, c, err
		}
		key, ok := parsed.(*ecdsa.PublicKey)
		if !ok || key.Curve != elliptic.P256() {
			return b, c, errors.New("unsupported native installation key")
		}
		serverPublic = key
	}

	ss, e := serial()
	if e != nil {
		return b, c, e
	}
	serverTemplate := &x509.Certificate{SerialNumber: ss, Subject: pkix.Name{CommonName: serverName}, NotBefore: now.Add(-time.Minute), NotAfter: now.AddDate(0, 1, 0), DNSNames: []string{serverName}, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	serverDER, e := x509.CreateCertificate(rand.Reader, serverTemplate, ca, serverPublic, caKey)
	if e != nil {
		return b, c, e
	}
	serverPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: serverDER}))
	serverPrivate := ""
	if serverKey != nil {
		serverPrivate, e = privatePEM(serverKey)
		if e != nil {
			return b, c, e
		}
	}

	clientKey, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		return b, c, e
	}
	cs, e := serial()
	if e != nil {
		return b, c, e
	}
	clientTemplate := &x509.Certificate{SerialNumber: cs, Subject: pkix.Name{CommonName: "controller " + device}, NotBefore: now.Add(-time.Minute), NotAfter: now.AddDate(0, 1, 0), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	clientDER, e := x509.CreateCertificate(rand.Reader, clientTemplate, ca, &clientKey.PublicKey, caKey)
	if e != nil {
		return b, c, e
	}
	clientPrivate, e := privatePEM(clientKey)
	if e != nil {
		return b, c, e
	}
	if serverKey == nil {
		c = ClientBundle{CA: caPEM, Certificate: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: clientDER})), PrivateKey: clientPrivate, ServerName: serverName}
		b = NativeBootstrap{DeviceID: device, ControllerBinding: randomID(), Port: port, ListenHost: listen, CAPEM: caPEM, ServerCertPEM: serverPEM, AllowedApps: apps, InstallationKey: base64.StdEncoding.EncodeToString(publicDER)}
		return b, c, nil
	}
	if e = os.MkdirAll(root, 0700); e != nil {
		return b, c, e
	}
	dir, e := os.MkdirTemp(root, "bootstrap-")
	if e != nil {
		return b, c, e
	}
	defer os.RemoveAll(dir)
	keyFile, certFile, p12 := filepath.Join(dir, "key.pem"), filepath.Join(dir, "cert.pem"), filepath.Join(dir, "identity.p12")
	if e = os.WriteFile(keyFile, []byte(serverPrivate), 0600); e != nil {
		return b, c, e
	}
	if e = os.WriteFile(certFile, []byte(serverPEM+caPEM), 0600); e != nil {
		return b, c, e
	}
	password := randomID()
	if _, e = Run(ctx, Command{Tool: "openssl", Args: []string{"pkcs12", "-export", "-inkey", keyFile, "-in", certFile, "-out", p12, "-passout", "stdin"}, Stdin: []byte(password + "\n")}); e != nil {
		return b, c, e
	}
	p12Bytes, e := os.ReadFile(p12)
	if e != nil {
		return b, c, e
	}
	c = ClientBundle{CA: caPEM, Certificate: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: clientDER})), PrivateKey: clientPrivate, ServerName: serverName}
	b = NativeBootstrap{DeviceID: device, ControllerBinding: randomID(), Port: port, ListenHost: listen, CAPEM: caPEM, ServerPKCS12: base64.StdEncoding.EncodeToString(p12Bytes), Password: password, ServerCertPEM: serverPEM, ServerKeyPEM: serverPrivate, AllowedApps: apps}
	return b, c, nil
}

type managedChild struct {
	Command *exec.Cmd
	Done    chan struct{}
}
type ManagedProcesses struct {
	mu       sync.Mutex
	children map[string]*managedChild
}

func NewProcesses() *ManagedProcesses { return &ManagedProcesses{children: map[string]*managedChild{}} }
func (m *ManagedProcesses) Start(key, tool string, args []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.children[key]; exists {
		return errors.New("OWNED_PREPARATION_PROCESS_EXISTS")
	}
	cmd := exec.Command(tool, args...)
	cmd.Stdin = nil
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if e := cmd.Start(); e != nil {
		return e
	}
	child := &managedChild{Command: cmd, Done: make(chan struct{})}
	m.children[key] = child
	go func() {
		_ = cmd.Wait()
		m.mu.Lock()
		if m.children[key] == child {
			delete(m.children, key)
		}
		close(child.Done)
		m.mu.Unlock()
	}()
	return nil
}
func (m *ManagedProcesses) Stop(key string) error {
	m.mu.Lock()
	child := m.children[key]
	m.mu.Unlock()
	if child == nil {
		return nil
	}
	return child.Command.Process.Signal(os.Interrupt)
}

// This proves only closure of the owned host process; native termination requires a separate proof.
func (m *ManagedProcesses) StopAndWait(ctx context.Context, key string) error {
	m.mu.Lock()
	child := m.children[key]
	m.mu.Unlock()
	if child == nil {
		return nil
	}
	_ = child.Command.Process.Signal(os.Interrupt)
	select {
	case <-child.Done:
		return nil
	case <-ctx.Done():
		_ = child.Command.Process.Kill()
		<-child.Done
		return ctx.Err()
	}
}

// RuntimeCapabilities describes operations exposed by this pinned native runtime
// and its official platform adapter. Availability never records a test verdict.
func RuntimeCapabilities(platform string, native map[string]contracts.Capability) map[string]contracts.Capability {
	out := map[string]contracts.Capability{}
	for _, op := range []string{"observe", "tap", "type", "key", "swipe", "gesture", "drag", "pinch", "background", "launch", "terminate"} {
		cap := contracts.Capability{Operation: op, Status: "unsupported", Basis: "operation is not exposed by the current native SDK runtime", CertaintyMode: "device_journal", ProtocolVersion: contracts.ProtocolVersion}
		if reported, ok := native[op]; ok && reported.Operation == op && reported.ProtocolVersion == contracts.ProtocolVersion && reported.CertaintyMode == "device_journal" && (reported.Status == "available" || reported.Status == "needs_setup" || reported.Status == "unsupported") {
			cap = reported
		}
		cap.ProbedAt = time.Now().UTC().Format(time.RFC3339Nano)
		out[op] = cap
	}
	toolOps := []string{"install", "reset.reinstall"}
	if platform == "android" {
		toolOps = append(toolOps, "launch", "terminate", "reset.app-data")
	}
	if platform == "harmony" {
		toolOps = append(toolOps, "terminate")
	}
	for _, op := range toolOps {
		out[op] = contracts.Capability{Operation: op, Status: "available", Basis: "official platform adapter is prepared; each dispatch must return its own matching completion receipt", CertaintyMode: "verified_tool_receipt", ProtocolVersion: contracts.ProtocolVersion, ProbedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	}
	return out
}
func PersistClientBundle(r *AgentRegistry, device string, c ClientBundle) error {
	b, e := json.Marshal(c)
	if e != nil {
		return e
	}
	return r.Keys.Set("native/"+device, b)
}
