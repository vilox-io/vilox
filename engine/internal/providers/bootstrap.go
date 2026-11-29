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
	"path/filepath"
	"sync"
	"time"
)

type PrepareError struct {
	Code         string
	BeforeEffect bool
	// Proof is a terminal receipt for this step's closed resources, not proof
	// that an earlier launcher or a later native session has been retired.
	Proof string
	Cause error
}

func (e *PrepareError) Error() string { return e.Code }
func (e *PrepareError) Unwrap() error { return e.Cause }

type NativeBootstrap struct {
	HarmonyCASHA256 *string  `json:"harmonyCaSha256,omitempty"`
	DeviceID        string   `json:"deviceId"`
	PreparationID   string   `json:"preparationId"`
	Port            int      `json:"port"`
	ListenHost      string   `json:"listenHost"`
	AllowedApps     []string `json:"allowedApps"`
	CommandScript   string   `json:"commandScript,omitempty"`
}

func randomID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// NewBootstrap configures one native executor over its platform debug carrier.
func NewBootstrap(device, preparation, listen string, port int, apps []string) NativeBootstrap {
	return NativeBootstrap{DeviceID: device, PreparationID: preparation, Port: port, ListenHost: listen, AllowedApps: apps}
}

type managedChild struct {
	Command       *exec.Cmd
	Done          chan struct{}
	ObserverError error
}
type ManagedProcesses struct {
	mu       sync.Mutex
	children map[string]*managedChild
}

func NewProcesses() *ManagedProcesses { return &ManagedProcesses{children: map[string]*managedChild{}} }
func (m *ManagedProcesses) Start(key, tool string, args []string) error {
	return m.StartObserved(key, tool, args, io.Discard, io.Discard, nil)
}

// StartObserved uses the same ownership and retirement fence as Start. Wait
// drains both writers before the observer runs; its durable receipt must finish
// before Done is published. An observer failure retains the closed child so a
// later cleanup cannot mistake the missing receipt for successful retirement.
func (m *ManagedProcesses) StartObserved(key, tool string, args []string, stdout, stderr io.Writer, onExit func(error) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.children[key]; exists {
		return errors.New("OWNED_PREPARATION_PROCESS_EXISTS")
	}
	if filepath.Base(tool) == "hdc" {
		// Long-lived hdc children must use the same isolated server as bounded
		// Run invocations. Otherwise a runner can connect to the shared default
		// server while installation and identity checks use Vilox's endpoint.
		args = append([]string{"-s", HarmonyHDCServerEndpoint()}, args...)
	}
	cmd := exec.Command(tool, args...)
	cmd.Stdin = nil
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if e := cmd.Start(); e != nil {
		return e
	}
	child := &managedChild{Command: cmd, Done: make(chan struct{})}
	m.children[key] = child
	go func() {
		waitErr := cmd.Wait()
		if onExit != nil {
			child.ObserverError = onExit(waitErr)
		}
		m.mu.Lock()
		if m.children[key] == child && child.ObserverError == nil {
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
	select {
	case <-child.Done:
		return child.ObserverError
	default:
	}
	return child.Command.Process.Signal(os.Interrupt)
}

// ExitSignal observes only the exact retained child. Callers must already own
// its launch receipt; a missing host child does not prove native termination.
// Once obtained, the signal stays tied to that child across map retirement.
func (m *ManagedProcesses) ExitSignal(key string) <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	if child := m.children[key]; child != nil {
		return child.Done
	}
	done := make(chan struct{})
	close(done)
	return done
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
	select {
	case <-child.Done:
		return child.ObserverError
	default:
	}
	_ = child.Command.Process.Signal(os.Interrupt)
	grace := time.NewTimer(5 * time.Second)
	defer grace.Stop()
	select {
	case <-child.Done:
		return child.ObserverError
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
		return child.ObserverError
	case <-reaped.C:
		return errors.New("OWNED_LAUNCHER_TERMINATION_UNCONFIRMED")
	}
}

// RuntimeCapabilities describes operations exposed by this pinned native runtime
// and its official platform adapter. Availability never records a test verdict.
func RuntimeCapabilities(platform string, native map[string]contracts.Capability) map[string]contracts.Capability {
	out := map[string]contracts.Capability{}
	for _, op := range []string{"observe", "tap", "longPress", "doubleTap", "type", "key", "swipe", "gesture", "drag", "pinch", "act", "background", "launch", "activate", "terminate"} {
		cap := contracts.Capability{Operation: op, Status: "unsupported", Basis: "operation is not exposed by the current native SDK runtime", CertaintyMode: "native_rpc", ProtocolVersion: contracts.NativeProtocolVersion}
		if reported, ok := native[op]; ok && reported.Operation == op && reported.ProtocolVersion == contracts.NativeProtocolVersion && reported.CertaintyMode == "native_rpc" && (reported.Status == "available" || reported.Status == "needs_setup" || reported.Status == "unsupported") {
			cap = reported
		}
		cap.ProbedAt = time.Now().UTC().Format(time.RFC3339Nano)
		out[op] = cap
	}
	toolOps := []string{"install", "reset.reinstall"}
	if platform == "android" {
		toolOps = append(toolOps, "reset.app-data")
	}
	for _, op := range toolOps {
		out[op] = contracts.Capability{Operation: op, Status: "available", Basis: "official platform adapter is prepared; each dispatch must return its own matching completion receipt", CertaintyMode: "verified_tool_receipt", ProtocolVersion: contracts.ProtocolVersion, ProbedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	}
	return out
}
