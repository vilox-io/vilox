package providers

import (
	"context"
	"crypto/rand"
	"dev.vilox/engine/internal/contracts"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"
)

type PrepareError struct {
	Code         string
	BeforeEffect bool
	Cause        error
}

func (e *PrepareError) Error() string { return e.Code }
func (e *PrepareError) Unwrap() error { return e.Cause }

type NativeBootstrap struct {
	DeviceID             string   `json:"deviceId"`
	ControllerBinding    string   `json:"controllerBinding"`
	Port                 int      `json:"port"`
	ListenHost           string   `json:"listenHost"`
	AllowedApps          []string `json:"allowedApps"`
	HarmonyUiTestBackend string   `json:"harmonyUiTestBackend,omitempty"`
}

func randomID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// NewBootstrap configures one native executor over its platform debug carrier.
// ControllerBinding identifies the journal owner; it is not a credential.
func NewBootstrap(device, listen string, port int, apps []string) NativeBootstrap {
	return NativeBootstrap{DeviceID: device, ControllerBinding: randomID(), Port: port, ListenHost: listen, AllowedApps: apps}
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

// CheckShutdown never signals a child. A still-owned launcher is a live host
// producer even when its preparation has already returned to the client.
func (m *ManagedProcesses) CheckShutdown() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.children) != 0 {
		return errors.New("OWNED_PREPARATION_PROCESS_STILL_ACTIVE")
	}
	return nil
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
	grace := time.NewTimer(5 * time.Second)
	defer grace.Stop()
	select {
	case <-child.Done:
		return nil
	case <-ctx.Done():
	case <-grace.C:
	}
	// The exact retained host child may ignore SIGINT (for example while
	// Xcode gathers diagnostics). Bound shutdown without inferring that any
	// separate native executor stopped along with this launcher.
	_ = child.Command.Process.Kill()
	reaped := time.NewTimer(2 * time.Second)
	defer reaped.Stop()
	select {
	case <-child.Done:
		return nil
	case <-reaped.C:
		return errors.New("OWNED_LAUNCHER_TERMINATION_UNCONFIRMED")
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
