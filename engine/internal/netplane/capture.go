package netplane

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/vilox-io/vilox/engine/contracts"
	"google.golang.org/protobuf/proto"
)

type capturePlane struct {
	mu               sync.Mutex
	proxyMu          sync.RWMutex
	macProxyMu       sync.Mutex
	workspaces       map[string]*captureWorkspace
	devices          map[string]*captureDevice
	deviceLocks      map[string]*sync.Mutex
	endpoints        map[string]*captureEndpoint
	deviceAttempts   map[string]*captureAttempt
	mockStates       map[string]*mockSequenceState
	macProxyOwner    *captureDevice
	macTunnelContext context.Context
	stopMacTunnels   context.CancelFunc
}

type mockSequenceState struct {
	step      int
	remaining int64
}

// Each published set is immutable, including while requests are matching it.
type captureRules struct {
	items    []Rule
	patterns map[string]*regexp.Regexp
	err      error
}

func compileCaptureRules(rules []Rule) captureRules {
	set := captureRules{items: append([]Rule(nil), rules...)}
	for _, rule := range rules {
		if rule.PathRegex == "" || set.patterns[rule.PathRegex] != nil {
			continue
		}
		if set.patterns == nil {
			set.patterns = make(map[string]*regexp.Regexp)
		}
		pattern, err := regexp.Compile(rule.PathRegex)
		if err != nil {
			set.err = err
			break
		}
		set.patterns[rule.PathRegex] = pattern
	}
	return set
}

type captureAttempt struct {
	id         string
	rules      captureRules
	sceneRules captureRules
	writeFlow  func(Flow)
	writes     sync.WaitGroup
}

type captureDevice struct {
	Device    contracts.Device
	Address   string
	Key       string
	Port      int
	Workspace string
	OwnerKind captureOwnerKind
	OwnerID   string
	RunID     string
	// DeviceSet means the provider still owns a proxy change or reverse route.
	// A failed start may leave work for an explicit stop on the original WLAN.
	DeviceSet bool
	Active    bool
}

type captureWorkspace struct {
	root        string
	hosts       []string
	environment *networkEnvironment
	sceneRules  captureRules
	sceneLoaded bool
	flows       map[string][]*Flow
	flowsByID   map[string]*Flow
	openFlows   map[string]FlowSummary
	flowSeq     int64
	flowEpoch   int64
	deviceEpoch map[string]int64
}

type captureOwnerKind string

const (
	captureOwnerManual captureOwnerKind = "manual"
	captureOwnerRun    captureOwnerKind = "run"
	captureOwnerStudio captureOwnerKind = "studio"
)

type captureStopReason uint8

const (
	captureStopRequested captureStopReason = iota
	captureStudioDisconnected
	captureStartFailed
)

// captureOwnerFact renders the occupying owner inside conflict errors, e.g.
// `CAPTURE_WORKSPACE_CONFLICT: device X captured by workspace Y (studio)`.
func captureOwnerFact(device *captureDevice) string {
	kind := device.OwnerKind
	if device.RunID != "" {
		kind = captureOwnerRun
	}
	return fmt.Sprintf("captured by workspace %s (%s)", device.Workspace, kind)
}

type DeviceProxyMode string

const (
	DeviceProxyAutomatic DeviceProxyMode = "automatic"
	DeviceProxyMacSystem DeviceProxyMode = "mac_system"
	DeviceProxyManual    DeviceProxyMode = "manual"
)

type captureEndpoint struct {
	proxy     string
	port      int
	ca        *CA
	listener  net.Listener
	workspace string
	mu        sync.RWMutex
	conns     map[*captureConn]struct{}
	closed    bool
	devices   map[string]bool
}

type captureConn struct {
	net.Conn
	endpoint    *captureEndpoint
	intercepted bool
	once        sync.Once
	closeErr    error
}

func (ep *captureEndpoint) ownConn(conn net.Conn) *captureConn {
	ep.mu.Lock()
	if ep.closed {
		ep.mu.Unlock()
		_ = conn.Close()
		return nil
	}
	owned := &captureConn{Conn: conn, endpoint: ep}
	ep.conns[owned] = struct{}{}
	ep.mu.Unlock()
	return owned
}

func (ep *captureEndpoint) releaseConn(conn *captureConn) bool {
	ep.mu.Lock()
	defer ep.mu.Unlock()
	if ep.closed {
		return false
	}
	delete(ep.conns, conn)
	return true
}

func (c *captureConn) Close() error {
	c.once.Do(func() {
		c.closeErr = c.Conn.Close()
		c.endpoint.mu.Lock()
		delete(c.endpoint.conns, c)
		c.endpoint.mu.Unlock()
	})
	return c.closeErr
}

func (ep *captureEndpoint) close() error {
	ep.mu.Lock()
	ep.closed = true
	ep.mu.Unlock()
	return errors.Join(ep.listener.Close(), ep.closeCaptureConnections())
}

func (ep *captureEndpoint) closeCaptureConnections() error {
	ep.mu.Lock()
	conns := make([]*captureConn, 0, len(ep.conns))
	for conn := range ep.conns {
		if ep.closed || conn.intercepted {
			conns = append(conns, conn)
		}
	}
	ep.mu.Unlock()
	var result error
	for _, conn := range conns {
		result = errors.Join(result, conn.Close())
	}
	return result
}

func newCapturePlane() *capturePlane {
	macTunnelContext, stopMacTunnels := context.WithCancel(context.Background())
	return &capturePlane{
		workspaces:       map[string]*captureWorkspace{},
		devices:          map[string]*captureDevice{},
		deviceLocks:      map[string]*sync.Mutex{},
		endpoints:        map[string]*captureEndpoint{},
		deviceAttempts:   map[string]*captureAttempt{},
		mockStates:       map[string]*mockSequenceState{},
		macTunnelContext: macTunnelContext,
		stopMacTunnels:   stopMacTunnels,
	}
}

// captureWorkspaceState loads or refreshes one workspace's capture hosts,
// upstream environment and file root. Capture state is scoped to the caller's
// workspace; it is never a process-wide active selection.
func (n *Netplane) captureWorkspaceState(ctx context.Context, workspace string) (*captureWorkspace, error) {
	if n == nil || n.capture == nil || workspace == "" {
		return nil, errors.New("CAPTURE_WORKSPACE_REQUIRED")
	}
	var w contracts.Workspace
	if _, err := n.DB.GetInWorkspace(ctx, "workspace", workspace, workspace, &w); err != nil {
		return nil, err
	}
	var environment *networkEnvironment
	if w.NetworkEnvironment != nil {
		compiled, err := compileNetworkEnvironment(*w.NetworkEnvironment)
		if err != nil {
			return nil, err
		}
		environment = compiled
	}
	n.capture.mu.Lock()
	state := n.capture.workspaces[workspace]
	if state == nil {
		state = &captureWorkspace{
			flows:       map[string][]*Flow{},
			flowsByID:   map[string]*Flow{},
			openFlows:   map[string]FlowSummary{},
			deviceEpoch: map[string]int64{},
		}
		n.capture.workspaces[workspace] = state
	}
	state.root = w.Root
	state.hosts = append([]string(nil), w.CaptureHosts...)
	state.environment = environment
	n.capture.mu.Unlock()
	return state, nil
}

// RefreshWorkspace reloads durable network configuration into the scoped
// capture cache after an env mutation. Capture startup calls the same loader,
// so callers no longer select one global active workspace.
func (n *Netplane) RefreshWorkspace(ctx context.Context, workspace string) error {
	if n == nil || n.capture == nil || workspace == "" {
		return nil
	}
	_, err := n.captureWorkspaceState(ctx, workspace)
	return err
}

func (n *Netplane) workspaceSceneState(ctx context.Context, workspace string) (*captureWorkspace, error) {
	state, err := n.captureWorkspaceState(ctx, workspace)
	if err != nil {
		return nil, err
	}
	n.capture.mu.Lock()
	loaded := state.sceneLoaded
	root := state.root
	n.capture.mu.Unlock()
	if !loaded {
		if err := n.reloadWorkspaceScene(workspace, root); err != nil {
			return nil, err
		}
	}
	return state, nil
}

func (n *Netplane) reloadWorkspaceScene(workspace, root string) error {
	rules, err := CompileScene(root)
	if err != nil {
		return err
	}
	compiled := compileCaptureRules(rules)
	if compiled.err != nil {
		return compiled.err
	}
	if err := n.prepareMacBypass(context.Background(), "", workspace, rules); err != nil {
		return err
	}
	n.capture.mu.Lock()
	state := n.capture.workspaces[workspace]
	if state != nil && state.root == root {
		state.sceneRules = compiled
		state.sceneLoaded = true
	}
	n.capture.mu.Unlock()
	return nil
}

// EnsureManualDevice starts or joins a manual capture endpoint in the caller's
// workspace. Runs in the same workspace may reuse this endpoint, but only
// manual capture.stop owns its lifecycle.
func (n *Netplane) EnsureManualDevice(ctx context.Context, device contracts.Device, workspace string) (string, error) {
	return n.ensureDevice(ctx, device, workspace, captureOwnerManual, "")
}

func (n *Netplane) EnsureStudioDevice(ctx context.Context, device contracts.Device, workspace, sessionID string) (string, error) {
	return n.ensureDevice(ctx, device, workspace, captureOwnerStudio, sessionID)
}

// EnsureRunDevice is the run-owned form of capture setup. The device session
// remembers which run acquired it, so batch cleanup releases only that run's
// resources and never stops a user's manual capture session. A run only reuses
// an active manual or Studio capture in its own workspace. A failed start that
// leaves pending proxy cleanup records this run as owner so StopRunDevice can
// finish its own teardown without touching another owner's resources.
func (n *Netplane) EnsureRunDevice(ctx context.Context, device contracts.Device, workspace, runID string) (string, error) {
	return n.ensureDevice(ctx, device, workspace, captureOwnerRun, runID)
}

func (n *Netplane) captureLock(device contracts.Device) *sync.Mutex {
	n.capture.mu.Lock()
	deviceLock := n.capture.deviceLocks[device.DeviceID]
	if deviceLock == nil {
		deviceLock = &sync.Mutex{}
		if device.Platform == "ios" && device.Kind == "simulator" {
			deviceLock = &n.capture.macProxyMu
		}
		n.capture.deviceLocks[device.DeviceID] = deviceLock
	}
	n.capture.mu.Unlock()
	return deviceLock
}

func (n *Netplane) ensureDevice(ctx context.Context, device contracts.Device, workspace string, ownerKind captureOwnerKind, ownerID string) (string, error) {
	if n == nil || n.capture == nil {
		return "", errors.New("NETPLANE_UNAVAILABLE")
	}
	if workspace == "" {
		return "", errors.New("CAPTURE_WORKSPACE_REQUIRED")
	}
	if _, err := n.workspaceSceneState(ctx, workspace); err != nil {
		return "", err
	}
	ca, err := HostCA(n.DB)
	if err != nil {
		return "", err
	}
	identity := device.PlatformIdentityRef
	if identity == "" {
		identity = device.DeviceID
	}
	iosSimulator := device.Platform == "ios" && device.Kind == "simulator"
	port := MacProxyPort
	if !iosSimulator {
		port, err = DevicePort(n.DB.Root, identity)
		if err != nil {
			return "", err
		}
	}
	n.capture.proxyMu.RLock()
	defer n.capture.proxyMu.RUnlock()
	deviceLock := n.captureLock(device)
	deviceLock.Lock()
	defer deviceLock.Unlock()
	n.capture.mu.Lock()
	if owner := n.capture.macProxyOwner; iosSimulator && owner != nil && !owner.Active {
		n.capture.mu.Unlock()
		return "", fmt.Errorf("MAC_PROXY_RESTORE_PENDING: use capture.stop for device %s in workspace %s", owner.Device.DeviceID, owner.Workspace)
	}
	previous := n.capture.devices[device.DeviceID]
	n.capture.mu.Unlock()
	active := previous != nil && previous.Active
	pending := previous != nil && !previous.Active && previous.DeviceSet
	if pending {
		if previous.Workspace != workspace {
			return "", fmt.Errorf("CAPTURE_WORKSPACE_CONFLICT: ask the owner in workspace %s to call capture.stop for device %s to finish proxy cleanup", previous.Workspace, device.DeviceID)
		}
		if previous.OwnerKind == captureOwnerStudio && previous.OwnerID != "" &&
			(ownerKind != captureOwnerStudio || previous.OwnerID != ownerID) {
			return "", fmt.Errorf("CAPTURE_OWNER_CONFLICT: use the original Studio session in workspace %s to call capture.stop for device %s to finish proxy cleanup", previous.Workspace, device.DeviceID)
		}
	}
	if active {
		// A run may reuse an active manual or Studio endpoint only in its own
		// workspace. Its RunID grants release of the borrow, not the underlying
		// capture.
		if previous.Workspace != workspace {
			return "", fmt.Errorf("CAPTURE_WORKSPACE_CONFLICT: device %s %s", device.DeviceID, captureOwnerFact(previous))
		}
		if ownerKind == captureOwnerRun && previous.RunID != "" && previous.RunID != ownerID ||
			ownerKind != captureOwnerRun && previous.OwnerKind == captureOwnerRun ||
			ownerKind == captureOwnerStudio && previous.OwnerKind == captureOwnerStudio && previous.OwnerID != ownerID {
			return "", fmt.Errorf("CAPTURE_OWNER_CONFLICT: device %s %s", device.DeviceID, captureOwnerFact(previous))
		}
	}
	key := strconv.Itoa(port)
	listenHost, proxyHost := "127.0.0.1", "127.0.0.1"
	if device.Kind != "simulator" {
		lan, err := macLANAddress(ctx)
		if err != nil {
			return "", err
		}
		listenHost, proxyHost = "0.0.0.0", lan.String()
	}
	proxy := net.JoinHostPort(proxyHost, key)
	// A pending phone restore belongs to the original WLAN. The provider
	// checks the current WLAN before accepting a new capture address.
	phoneWLAN := device.Kind == "physical" && (device.Platform == "ios" || device.Platform == "harmony")
	if (active || (pending && !phoneWLAN)) && (previous.Key != key || previous.Address != proxy) {
		return "", fmt.Errorf("CAPTURE_DEVICE_CONFLICT: capture address changed for device %s, call capture.stop in workspace %s before starting capture again", device.DeviceID, previous.Workspace)
	}
	iphone := device.Platform == "ios" && device.Kind == "physical"
	if active {
		if iphone && (ownerKind != captureOwnerRun || previous.RunID != ownerID) {
			if err := n.verifyIOSCaptureProxy(ctx, device, proxy); err != nil {
				return "", err
			}
		}
		// A run converting an active manual capture keeps borrowing that
		// owner's resources; a failed adoption check must not release them,
		// so this path returns the error without entering the fail chain.
		if device.Platform == "harmony" && device.SessionID != "" && (ownerKind != captureOwnerRun || previous.RunID != ownerID) {
			if err := n.verifyHarmonyCaptureProxyAdoption(ctx, device, proxy); err != nil {
				return "", err
			}
		}
		if err := n.ensureMockWatcher(ctx, workspace); err != nil {
			return "", err
		}
		n.capture.mu.Lock()
		switch ownerKind {
		case captureOwnerManual:
			previous.OwnerKind, previous.OwnerID = captureOwnerManual, ""
		case captureOwnerRun:
			previous.RunID = ownerID
		}
		n.capture.mu.Unlock()
		return previous.Address, nil
	}
	n.capture.mu.Lock()
	// iOS simulators share the Mac system proxy, so every one of them funnels
	// through the same MacProxyPort endpoint. macOS exposes exactly one system
	// proxy and the simulator network stack offers no per-device proxy path,
	// which means capture cannot attribute a connection on that shared endpoint
	// to a specific simulator. Rather than dropping those flows into an
	// unattributed ledger, capture refuses a second concurrent iOS simulator:
	// failing loudly here beats silently losing the run's network evidence.
	if iosSimulator {
		for otherID, other := range n.capture.devices {
			if otherID != device.DeviceID && other.Active && other.Device.Platform == "ios" && other.Device.Kind == "simulator" {
				n.capture.mu.Unlock()
				return "", fmt.Errorf("CAPTURE_IOS_SIMULATOR_EXCLUSIVE: device %s shares the Mac system proxy with device %s; only one iOS simulator can capture at a time", device.DeviceID, otherID)
			}
		}
	}
	ep := n.capture.endpoints[key]
	if ep == nil {
		listener, listenErr := net.Listen("tcp", net.JoinHostPort(listenHost, strconv.Itoa(port)))
		if listenErr != nil {
			n.capture.mu.Unlock()
			return "", listenErr
		}
		ep = &captureEndpoint{
			proxy: proxy, port: port, ca: ca, listener: listener,
			workspace: workspace,
			conns:     map[*captureConn]struct{}{},
			devices:   map[string]bool{},
		}
		n.capture.endpoints[key] = ep
		go func() {
			for {
				conn, acceptErr := listener.Accept()
				if acceptErr != nil {
					return
				}
				if owned := ep.ownConn(conn); owned != nil {
					go n.serveCaptureConn(ep, owned)
				}
			}
		}()
	} else {
		if ep.workspace != workspace {
			occupants := []string{}
			for deviceID := range ep.devices {
				if occupant := n.capture.devices[deviceID]; occupant != nil {
					occupants = append(occupants, fmt.Sprintf("device %s %s", deviceID, captureOwnerFact(occupant)))
				}
			}
			n.capture.mu.Unlock()
			return "", fmt.Errorf("CAPTURE_WORKSPACE_CONFLICT: capture port %d %s", port, strings.Join(occupants, "; "))
		}
	}
	ep.devices[device.DeviceID] = true
	current := &captureDevice{Device: device, Address: proxy, Key: key, Port: port, Workspace: workspace, OwnerKind: ownerKind, OwnerID: ownerID, Active: true}
	if ownerKind == captureOwnerRun {
		current.RunID = ownerID
	}
	if !pending {
		n.capture.devices[device.DeviceID] = current
	}
	n.capture.mu.Unlock()
	// Only a completed setup can be rolled back here. If a provider lost
	// the Save result, leave its snapshot for an explicit stop after closing
	// this listener. Keep the original owner when resuming pending cleanup.
	// Once this attempt has touched the device proxy, a residual pending state
	// belongs to this owner so its own teardown can finish the cleanup.
	fail := func(cause error, retainProxy, attemptedProxy bool) (string, error) {
		n.capture.mu.Lock()
		current.RunID = ""
		stopErr := n.releaseCaptureDeviceLocked(context.WithoutCancel(ctx), current, captureStartFailed)
		n.capture.mu.Lock()
		record := n.capture.devices[device.DeviceID]
		record.DeviceSet = retainProxy || current.DeviceSet
		if pending && attemptedProxy && record.DeviceSet {
			record.OwnerKind, record.OwnerID, record.RunID = ownerKind, ownerID, ""
		}
		n.capture.mu.Unlock()
		return "", errors.Join(cause, stopErr)
	}

	if err := n.ensureMockWatcher(ctx, workspace); err != nil {
		return fail(err, pending, false)
	}

	if iosSimulator {
		if err := n.enableMacSystemProxy(ctx, current); err != nil {
			return fail(err, pending, false)
		}
	}
	if devicePlatformProxyAutomatic(device) {
		setErr := n.setDeviceProxy(ctx, device, proxy)
		owned, checkErr := n.deviceProxyPending(device, proxy, setErr == nil)
		if setErr != nil || checkErr != nil {
			return fail(errors.Join(setErr, checkErr), owned || checkErr != nil, true)
		}
		n.capture.mu.Lock()
		current.DeviceSet = owned
		n.capture.mu.Unlock()
	}
	if iphone {
		if err := n.verifyIOSCaptureProxy(ctx, device, proxy); err != nil {
			return fail(err, false, true)
		}
	}
	// The write path above may leave Settings correct while the system default
	// network has not adopted the proxy yet. A start that fails this check
	// enters the same fail chain as the iPhone probe: DeviceSet is already
	// owned, so teardown restores the WLAN proxy and reverse route.
	if device.Platform == "harmony" && device.SessionID != "" {
		if err := n.verifyHarmonyCaptureProxyAdoption(ctx, device, proxy); err != nil {
			return fail(err, false, true)
		}
	}
	if pending {
		n.capture.mu.Lock()
		n.capture.devices[device.DeviceID] = current
		n.capture.mu.Unlock()
	}
	return proxy, nil
}

func (n *Netplane) deviceProxyPending(device contracts.Device, address string, assumed bool) (bool, error) {
	if provider, ok := n.proxyProvider(device.Platform).(interface {
		DeviceProxyPending(contracts.Device, string) (bool, error)
	}); ok {
		return provider.DeviceProxyPending(device, address)
	}
	return assumed, nil
}

func (n *Netplane) verifyIOSCaptureProxy(ctx context.Context, device contracts.Device, proxy string) error {
	provider := n.proxyProvider(device.Platform)
	verifier, ok := provider.(interface {
		VerifyCaptureProxy(context.Context, contracts.Device, string, string) error
	})
	if !ok {
		return errors.New("CAPTURE_PROXY_VERIFIER_UNAVAILABLE")
	}
	sequence, err := n.nextNativeSequence(device.DeviceID)
	if err != nil {
		return err
	}
	return verifier.VerifyCaptureProxy(ctx, device, proxy, sequence)
}

// verifyHarmonyCaptureProxyAdoption checks the system default network fact
// after the WLAN proxy write. The interface name stays distinct from the
// iPhone probe's VerifyCaptureProxy because the two verify different facts
// with different signatures: the Harmony read carries no execution sequence.
func (n *Netplane) verifyHarmonyCaptureProxyAdoption(ctx context.Context, device contracts.Device, proxy string) error {
	provider := n.proxyProvider(device.Platform)
	verifier, ok := provider.(interface {
		VerifyCaptureProxyAdoption(context.Context, contracts.Device, string) error
	})
	if !ok {
		return errors.New("CAPTURE_PROXY_VERIFIER_UNAVAILABLE")
	}
	return verifier.VerifyCaptureProxyAdoption(ctx, device, proxy)
}

// devicePlatformProxyAutomatic reports whether capture.start drives the
// device's proxy configuration itself rather than pointing the user at a
// manual entry. Android devices take the global system proxy setting, which
// adb writes on simulator and physical targets alike. Harmony devices —
// simulator and physical alike — are driven through the system WLAN settings
// UI by the provider, because HarmonyOS exposes no shell or param write path
// for the proxy of a saved network. A physical iPhone likewise has no shell
// write path, so its provider drives 设置 → 无线局域网 through the prepared
// runner. iOS simulators share the Mac system proxy instead.
func devicePlatformProxyAutomatic(device contracts.Device) bool {
	if device.Platform == "ios" {
		return device.Kind == "physical"
	}
	return device.Platform == "android" || device.Platform == "harmony"
}

func (n *Netplane) WorkspaceBusy(workspace string) bool {
	return workspace != "" && n.captureBusy(workspace)
}

func (n *Netplane) CaptureBusy() bool {
	return n.captureBusy("")
}

func (n *Netplane) captureBusy(workspace string) bool {
	if n == nil || n.capture == nil {
		return false
	}
	n.capture.mu.Lock()
	defer n.capture.mu.Unlock()
	for _, device := range n.capture.devices {
		if (workspace == "" || device.Workspace == workspace) &&
			(device.Active || device.DeviceSet || device.RunID != "" || n.capture.macProxyOwner == device) {
			return true
		}
	}
	return false
}

// ReleaseWorkspace drops one workspace's in-memory capture state: cached
// hosts/environment, flow buffers, sequence epochs and mock bookkeeping.
// Callers must have already established the workspace is not busy, so no
// device or endpoint can still write into this state. Mock file watchers
// and hit counters owned by the workspace are stopped and removed.
func (n *Netplane) ReleaseWorkspace(workspace string) {
	if n == nil || n.capture == nil || workspace == "" {
		return
	}
	n.capture.mu.Lock()
	delete(n.capture.workspaces, workspace)
	n.capture.mu.Unlock()
	n.releaseMockWorkspace(workspace)
}

// CheckIOSSimulatorProxy fails when another program has replaced the Mac system
// proxy while an iOS simulator cell depends on it. It deliberately does not
// reapply Vilox's proxy: the cell must fail instead of running without capture.
func (n *Netplane) CheckIOSSimulatorProxy(ctx context.Context, device contracts.Device) error {
	if n == nil || n.capture == nil || device.Platform != "ios" || device.Kind != "simulator" {
		return nil
	}
	n.capture.macProxyMu.Lock()
	defer n.capture.macProxyMu.Unlock()
	n.capture.mu.Lock()
	started := n.capture.macProxyOwner != nil && n.capture.macProxyOwner.Active && n.capture.macProxyOwner.Device.DeviceID == device.DeviceID
	n.capture.mu.Unlock()
	if !started {
		return nil
	}
	owned, err := macProxyPointsAtVilox(ctx, MacProxyPort)
	if err != nil {
		return err
	}
	if !owned {
		return errors.New("MAC_PROXY_TAKEN_OVER")
	}
	return nil
}

func (n *Netplane) setDeviceProxy(ctx context.Context, device contracts.Device, proxy string) error {
	if provider := n.proxyProvider(device.Platform); provider != nil {
		if sequenced, ok := provider.(interface {
			SetDeviceProxyWithSequence(context.Context, contracts.Device, string, string, func(deviceID string) (string, error)) error
		}); ok {
			sequence, err := n.nextNativeSequence(device.DeviceID)
			if err != nil {
				return err
			}
			return sequenced.SetDeviceProxyWithSequence(ctx, device, proxy, sequence, n.nextNativeSequence)
		}
		return provider.SetDeviceProxy(ctx, device, proxy)
	}
	// Every shipping platform registers a provider; without one there is no
	// correct layer that could still configure the device, so the capture
	// fails loudly instead of silently running unproxied.
	return errors.New("CAPTURE_PROXY_PROVIDER_UNAVAILABLE")
}

// StopManualDevice releases a user-owned capture session in the given
// workspace. It refuses to stop a run-owned session because capture.stop does
// not own resources created by a run.
func (n *Netplane) StopManualDevice(ctx context.Context, deviceID, workspace string) error {
	return n.stopDevice(ctx, deviceID, workspace, captureOwnerManual, "")
}

func (n *Netplane) StopStudioDevice(ctx context.Context, deviceID, workspace, sessionID string) error {
	return n.stopDevice(ctx, deviceID, workspace, captureOwnerStudio, sessionID)
}

func (n *Netplane) StopStudioSession(ctx context.Context, workspace, sessionID string) error {
	if n == nil || n.capture == nil {
		return nil
	}
	// A Studio disconnect is a batch boundary: taking the write lock keeps a
	// start that is still entering from slipping between the session snapshot
	// and the per-device teardown.
	n.capture.proxyMu.Lock()
	defer n.capture.proxyMu.Unlock()
	n.capture.mu.Lock()
	var deviceIDs []string
	for deviceID, device := range n.capture.devices {
		if device.Workspace != workspace || device.OwnerKind != captureOwnerStudio || device.OwnerID != sessionID {
			continue
		}
		// A failed Studio capture start can leave its proxy or Mac restore
		// pending. The disconnecting session owns that teardown too.
		if device.Active || device.DeviceSet || n.capture.macProxyOwner == device {
			deviceIDs = append(deviceIDs, deviceID)
		}
	}
	n.capture.mu.Unlock()
	var result error
	for _, deviceID := range deviceIDs {
		result = errors.Join(result, n.stopDeviceLocked(ctx, deviceID, workspace, captureOwnerStudio, sessionID, captureStudioDisconnected))
	}
	// If teardown left pending state behind, the session is gone. Hand the
	// residual to the workspace for an explicit capture.stop instead of
	// keeping a dead Studio session as its owner.
	n.capture.mu.Lock()
	for _, device := range n.capture.devices {
		if device.Workspace != workspace || device.OwnerKind != captureOwnerStudio || device.OwnerID != sessionID {
			continue
		}
		if !device.Active && (device.DeviceSet || n.capture.macProxyOwner == device) {
			device.OwnerID = ""
		}
	}
	n.capture.mu.Unlock()
	return result
}

// StopRunDevice releases a run's capture and any same-workspace borrowed
// capture whose Studio session ended while the run was using it. When capture
// setup left pending proxy or Mac restore state owned by this run, the same
// teardown finishes that cleanup and never stops another owner's resource.
func (n *Netplane) StopRunDevice(ctx context.Context, deviceID, workspace, runID string) error {
	return n.stopDevice(ctx, deviceID, workspace, captureOwnerRun, runID)
}

func (n *Netplane) stopDevice(ctx context.Context, deviceID, workspace string, ownerKind captureOwnerKind, ownerID string) error {
	if n == nil || n.capture == nil {
		return nil
	}
	n.capture.proxyMu.RLock()
	defer n.capture.proxyMu.RUnlock()
	n.capture.mu.Lock()
	deviceLock := n.capture.deviceLocks[deviceID]
	n.capture.mu.Unlock()
	var live contracts.Device
	if deviceLock == nil {
		if ownerKind == captureOwnerRun || n.LiveDevice == nil {
			return nil
		}
		var err error
		live, err = n.LiveDevice(ctx, deviceID)
		if err != nil || (live.Kind != "physical" && live.Platform != "android") {
			return err
		}
		deviceLock = n.captureLock(live)
	}
	deviceLock.Lock()
	defer deviceLock.Unlock()
	// Only an explicit stop may recover a previous WLAN after an Engine
	// restart or after a later capture finished on a different network.
	if ownerKind != captureOwnerRun {
		n.capture.mu.Lock()
		device := n.capture.devices[deviceID]
		if device != nil {
			live = device.Device
		}
		idle := device == nil || (!device.Active && !device.DeviceSet && n.capture.macProxyOwner != device)
		n.capture.mu.Unlock()
		if idle && (live.Kind == "physical" || live.Platform == "android") {
			return n.stopSavedProxy(ctx, live)
		}
	}
	return n.stopDeviceLocked(ctx, deviceID, workspace, ownerKind, ownerID, captureStopRequested)
}

func (n *Netplane) stopSavedProxy(ctx context.Context, device contracts.Device) error {
	provider, ok := n.proxyProvider(device.Platform).(interface {
		SavedDeviceProxy(contracts.Device) (string, error)
	})
	if !ok {
		return nil
	}
	address, err := provider.SavedDeviceProxy(device)
	if err != nil || address == "" {
		return err
	}
	return n.stopExplicitDevice(ctx, &captureDevice{Device: device, Address: address, DeviceSet: true})
}

func (n *Netplane) stopDeviceLocked(ctx context.Context, deviceID, workspace string, ownerKind captureOwnerKind, ownerID string, reason captureStopReason) error {
	n.capture.mu.Lock()
	device := n.capture.devices[deviceID]
	if device == nil {
		n.capture.mu.Unlock()
		return nil
	}
	if !device.Active {
		ep := n.capture.endpoints[device.Key]
		macPending := n.capture.macProxyOwner == device
		deviceWorkspace := device.Workspace
		recordOwnerKind := device.OwnerKind
		recordOwnerID := device.OwnerID
		deviceSet := device.DeviceSet
		n.capture.mu.Unlock()
		if !macPending && !deviceSet {
			return nil
		}
		if ownerKind == captureOwnerRun {
			// A failed run start can leave the proxy it wrote pending. Only the
			// run that owns that record may finish its own teardown.
			if reason != captureStopRequested || deviceWorkspace != workspace ||
				recordOwnerKind != captureOwnerRun || recordOwnerID != ownerID {
				return nil
			}
			if macPending {
				return n.stopMacProxy(ctx, device.Key, ep)
			}
			// The batch still holds its device lease here, so the run cleanup
			// clears the proxy directly instead of taking a second write hold.
			return n.stopDeviceProxy(ctx, device, reason)
		}
		if reason != captureStopRequested && reason != captureStudioDisconnected {
			return nil
		}
		if reason == captureStudioDisconnected &&
			(ownerKind != captureOwnerStudio || recordOwnerKind != captureOwnerStudio || recordOwnerID != ownerID) {
			return nil
		}
		if deviceWorkspace != workspace {
			return fmt.Errorf("CAPTURE_WORKSPACE_CONFLICT: device %s %s", deviceID, captureOwnerFact(device))
		}
		if recordOwnerKind == captureOwnerStudio && recordOwnerID != "" && recordOwnerID != ownerID {
			return fmt.Errorf("CAPTURE_OWNER_CONFLICT: device %s %s", deviceID, captureOwnerFact(device))
		}
		if macPending {
			return n.stopMacProxy(ctx, device.Key, ep)
		}
		return n.stopExplicitDevice(ctx, device)
	}
	switch ownerKind {
	case captureOwnerRun:
		if device.RunID != ownerID {
			n.capture.mu.Unlock()
			return nil
		}
		if device.OwnerKind == captureOwnerRun {
			if device.Workspace != workspace {
				n.capture.mu.Unlock()
				return nil
			}
			device.RunID = ""
		} else {
			// The run borrowed a manual or Studio endpoint in its own workspace.
			// Releasing the borrow never stops the underlying capture. If the
			// Studio session disconnected while borrowed, the run is the final
			// owner and releases the endpoint now.
			studioEnded := device.OwnerKind == captureOwnerStudio && device.OwnerID == ""
			device.RunID = ""
			if !studioEnded || device.Workspace != workspace {
				n.capture.mu.Unlock()
				return nil
			}
		}
	case captureOwnerManual:
		if device.OwnerKind != captureOwnerManual || device.RunID != "" {
			n.capture.mu.Unlock()
			return fmt.Errorf("CAPTURE_OWNER_CONFLICT: device %s %s", deviceID, captureOwnerFact(device))
		}
		if device.Workspace != workspace {
			n.capture.mu.Unlock()
			return fmt.Errorf("CAPTURE_WORKSPACE_CONFLICT: device %s %s", deviceID, captureOwnerFact(device))
		}
	case captureOwnerStudio:
		if device.OwnerKind != captureOwnerStudio || device.OwnerID != ownerID {
			n.capture.mu.Unlock()
			if reason == captureStopRequested {
				return fmt.Errorf("CAPTURE_OWNER_CONFLICT: device %s %s", deviceID, captureOwnerFact(device))
			}
			return nil
		}
		if device.Workspace != workspace {
			n.capture.mu.Unlock()
			return fmt.Errorf("CAPTURE_WORKSPACE_CONFLICT: device %s %s", deviceID, captureOwnerFact(device))
		}
		if device.RunID != "" {
			if reason == captureStopRequested {
				n.capture.mu.Unlock()
				return fmt.Errorf("CAPTURE_OWNER_CONFLICT: device %s %s", deviceID, captureOwnerFact(device))
			}
			// The run still needs this endpoint. Clear the disconnected Studio
			// owner and let the final borrower release it without interrupting
			// the device's current run.
			device.OwnerID = ""
			n.capture.mu.Unlock()
			return nil
		}
	}
	if reason == captureStopRequested && ownerKind != captureOwnerRun {
		n.capture.mu.Unlock()
		return n.stopExplicitDevice(ctx, device)
	}
	return n.releaseCaptureDeviceLocked(ctx, device, reason)
}

// The per-device capture lock still serializes starts and stops. Take the
// phone write hold before detaching the endpoint or opening Settings.
func (n *Netplane) stopExplicitDevice(ctx context.Context, device *captureDevice) error {
	d := device.Device
	if device.DeviceSet && (d.Kind == "physical" || d.Platform == "android") {
		if n.AcquireDevice == nil {
			return errors.New("NETPLANE_UNAVAILABLE")
		}
		release, err := n.AcquireDevice(d.DeviceID, "capture.stop")
		if err != nil {
			return err
		}
		defer release()
	}
	if !device.Active {
		return n.stopDeviceProxy(ctx, device, captureStopRequested)
	}
	n.capture.mu.Lock()
	return n.releaseCaptureDeviceLocked(ctx, device, captureStopRequested)
}

func (n *Netplane) releaseCaptureDeviceLocked(ctx context.Context, device *captureDevice, reason captureStopReason) error {
	ep := n.capture.endpoints[device.Key]
	device.Active = false
	if ep != nil {
		delete(ep.devices, device.Device.DeviceID)
	}
	closeEndpoint := ep != nil && len(ep.devices) == 0
	if closeEndpoint && n.capture.macProxyOwner == device {
		n.capture.mu.Unlock()
		return n.stopMacProxy(ctx, device.Key, ep)
	}
	if closeEndpoint {
		delete(n.capture.endpoints, device.Key)
	}
	n.capture.mu.Unlock()
	var result error
	if device.DeviceSet {
		// The provider that wrote the device's proxy state owns its teardown:
		// Android clears the system setting, Harmony reverts the WLAN proxy and
		// removes the reverse route it established.
		result = n.stopDeviceProxy(ctx, device, reason)
	}
	if closeEndpoint {
		result = errors.Join(result, ep.close())
	}
	return result
}

func (n *Netplane) stopDeviceProxy(ctx context.Context, device *captureDevice, reason captureStopReason) error {
	err := n.clearDeviceProxy(ctx, device.Device, device.Address)
	pending := false
	if err != nil {
		owned, checkErr := n.deviceProxyPending(device.Device, device.Address, device.Device.Platform == "harmony" || device.Device.Platform == "ios")
		pending = owned || checkErr != nil
		err = errors.Join(err, checkErr)
	}
	n.capture.mu.Lock()
	device.DeviceSet = pending
	if device.DeviceSet && reason == captureStudioDisconnected {
		device.OwnerID = ""
	}
	n.capture.mu.Unlock()
	return err
}

func (n *Netplane) stopMacProxy(ctx context.Context, key string, ep *captureEndpoint) error {
	released, err := restoreMacSystemProxy(context.WithoutCancel(ctx), n.DB.Root)
	if !released {
		return errors.Join(err, ep.closeCaptureConnections())
	}
	n.capture.mu.Lock()
	n.capture.macProxyOwner = nil
	delete(n.capture.endpoints, key)
	n.capture.mu.Unlock()
	return errors.Join(err, ep.close())
}

func (n *Netplane) clearDeviceProxy(ctx context.Context, device contracts.Device, address string) error {
	// A physical device may have switched between USB and Wi-Fi since capture started.
	if device.Kind == "physical" {
		if n.LiveDevice == nil {
			return errors.New("NETPLANE_UNAVAILABLE")
		}
		live, err := n.LiveDevice(ctx, device.DeviceID)
		if err != nil {
			return err
		}
		if live.DeviceID != device.DeviceID || live.PlatformIdentityRef != device.PlatformIdentityRef ||
			live.Platform != device.Platform || live.Kind != device.Kind {
			return errors.New("CAPTURE_DEVICE_CONFLICT: proxy cleanup device identity changed")
		}
		if live.Platform == "ios" && live.SessionID == "" {
			return errors.New("IOS_PROXY_DEVICE_NOT_PREPARED")
		}
		device = live
	}
	if provider := n.proxyProvider(device.Platform); provider != nil {
		if sequenced, ok := provider.(interface {
			ClearDeviceProxyWithSequence(context.Context, contracts.Device, string, string, func(deviceID string) (string, error)) error
		}); ok {
			sequence, err := n.nextNativeSequence(device.DeviceID)
			if err != nil {
				return err
			}
			return sequenced.ClearDeviceProxyWithSequence(ctx, device, address, sequence, n.nextNativeSequence)
		}
		return provider.ClearDeviceProxy(ctx, device)
	}
	return nil
}

func (n *Netplane) DeviceProxy(deviceID string) string {
	if n == nil || n.capture == nil {
		return ""
	}
	n.capture.mu.Lock()
	defer n.capture.mu.Unlock()
	if device := n.capture.devices[deviceID]; device != nil {
		if device.Active {
			return device.Address
		}
	}
	return ""
}

// DeviceProxyPlan returns the address, setup mode and user-facing hint for a
// device's fixed capture entry. It does not open a listener or change device
// settings.
func (n *Netplane) DeviceProxyPlan(device contracts.Device) (contracts.DeviceProxy, error) {
	if n == nil || n.capture == nil {
		return contracts.DeviceProxy{}, errors.New("NETPLANE_UNAVAILABLE")
	}
	iosSimulator := device.Platform == "ios" && device.Kind == "simulator"
	port := MacProxyPort
	if !iosSimulator {
		identity := device.PlatformIdentityRef
		if identity == "" {
			identity = device.DeviceID
		}
		var err error
		port, err = DevicePort(n.DB.Root, identity)
		if err != nil {
			return contracts.DeviceProxy{}, err
		}
	}
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	if device.Kind != "simulator" {
		lan, err := macLANAddress(context.Background())
		if err != nil {
			return contracts.DeviceProxy{}, err
		}
		address = net.JoinHostPort(lan.String(), strconv.Itoa(port))
	}
	return contracts.DeviceProxy{
		Address: address,
		Mode:    string(deviceProxyMode(device)),
		Hint:    deviceProxyHint(device, address),
	}, nil
}

func deviceProxyMode(device contracts.Device) DeviceProxyMode {
	if device.Platform == "ios" && device.Kind == "simulator" {
		return DeviceProxyMacSystem
	}
	if devicePlatformProxyAutomatic(device) {
		return DeviceProxyAutomatic
	}
	return DeviceProxyManual
}

func deviceProxyHint(device contracts.Device, address string) string {
	switch {
	case device.Platform == "harmony":
		return "抓包自动在系统 WLAN 设置写入代理；装 CA：抓包后浏览器打开 vilox.ca"
	case device.Platform == "ios" && device.Kind == "physical":
		return "抓包自动在 Wi-Fi 代理写入 " + address + "；装 CA：抓包后浏览器打开 vilox.ca，安装后到 设置-通用-关于本机-证书信任设置 开启完全信任"
	case device.Platform == "ios":
		return "抓包期间，Mac 系统代理临时指向 Vilox，抓包结束后恢复原值"
	case device.Platform == "android":
		return "抓包自动设置 Android 系统代理；装 CA：抓包后浏览器打开 vilox.ca"
	default:
		return ""
	}
}

func (n *Netplane) BeginCaptureAttempt(workspace, deviceID, attemptID string, rules []Rule, writeFlow func(Flow), sceneRules []Rule) int64 {
	deviceSet, sceneSet := compileCaptureRules(rules), compileCaptureRules(sceneRules)
	n.capture.mu.Lock()
	defer n.capture.mu.Unlock()
	n.capture.clearMockStates(deviceID)
	n.capture.deviceAttempts[deviceID] = &captureAttempt{id: attemptID, rules: deviceSet, sceneRules: sceneSet, writeFlow: writeFlow}
	return n.capture.workspaces[workspace].flowSeq
}

func (n *Netplane) SetAttemptMocks(deviceID, attemptID string, rules []Rule) {
	compiled := compileCaptureRules(rules)
	n.capture.mu.Lock()
	defer n.capture.mu.Unlock()
	if attempt := n.capture.deviceAttempts[deviceID]; attempt != nil && attempt.id == attemptID {
		attempt.rules = compiled
	}
}

func (n *Netplane) EndCaptureAttempt(deviceID, attemptID string) {
	n.capture.mu.Lock()
	attempt := n.capture.deviceAttempts[deviceID]
	if attempt == nil || attempt.id != attemptID {
		n.capture.mu.Unlock()
		return
	}
	delete(n.capture.deviceAttempts, deviceID)
	n.capture.clearMockStates(deviceID)
	n.capture.mu.Unlock()
	attempt.writes.Wait()
}

func (capture *capturePlane) clearMockStates(deviceID string) {
	for key := range capture.mockStates {
		if strings.HasPrefix(key, deviceID+"\x00") {
			delete(capture.mockStates, key)
		}
	}
}

// ReloadScene recompiles one workspace's selected mock scene. The compiled
// rules are stored on that workspace's capture state, so concurrent endpoints
// keep independent scene behavior.
func (n *Netplane) ReloadScene(workspace string) error {
	if n == nil || n.capture == nil {
		return nil
	}
	state, err := n.captureWorkspaceState(context.Background(), workspace)
	if err != nil {
		return err
	}
	n.capture.mu.Lock()
	root := state.root
	n.capture.mu.Unlock()
	return n.reloadWorkspaceScene(workspace, root)
}

func (n *Netplane) CaptureCA(ctx context.Context, deviceID string) (map[string]any, error) {
	var device *contracts.Device
	if deviceID != "" {
		n.capture.mu.Lock()
		if current := n.capture.devices[deviceID]; current != nil {
			copy := current.Device
			device = &copy
		}
		n.capture.mu.Unlock()
	}
	return n.CaptureCAForDevice(ctx, device)
}

func (n *Netplane) CaptureCAForDevice(ctx context.Context, device *contracts.Device) (map[string]any, error) {
	if _, err := HostCA(n.DB); err != nil {
		return nil, err
	}
	path := filepath.Join(n.DB.Root, hostCAPath)
	result := map[string]any{"file": path}
	if device == nil {
		return result, nil
	}
	installed, err := n.installDeviceCA(ctx, *device, path)
	if err != nil {
		return nil, err
	}
	result["installed"] = installed
	return result, nil
}

func (n *Netplane) advanceMockSequence(flow *Flow, rule Rule) (*Rule, string) {
	deviceID := flow.DeviceID
	state := rule.State
	if state == nil {
		return &rule, ""
	}
	stateID := state.StateID
	if stateID == "" {
		stateID = rule.ID
	}
	key := deviceID + "\x00" + stateID
	n.capture.mu.Lock()
	// Matching may have yielded to the next attempt. Never spend its
	// response or forward an old mocked request to the real upstream.
	active := n.capture.deviceAttempts[deviceID]
	if (active == nil && flow.attemptID != "") || (active != nil && active.id != flow.attemptID) {
		n.capture.mu.Unlock()
		return &rule, "attemptEnded"
	}
	position := n.capture.mockStates[key]
	if position == nil {
		position = &mockSequenceState{}
		n.capture.mockStates[key] = position
	}
	stepIndex := position.step
	if stepIndex < len(state.Sequence) {
		step := state.Sequence[stepIndex]
		if position.remaining == 0 {
			position.remaining = step.Count
		}
		position.remaining--
		if position.remaining == 0 {
			position.step++
		}
		n.capture.mu.Unlock()
		materialized := responseRule(rule, step.Response)
		return &materialized, ""
	}
	n.capture.mu.Unlock()
	if state.Exhaustion == "repeatLast" && len(state.Sequence) != 0 {
		materialized := responseRule(rule, state.Sequence[len(state.Sequence)-1].Response)
		return &materialized, ""
	}
	return &rule, state.Exhaustion
}

func (n *Netplane) matchCaptureRule(ctx context.Context, workspace string, flow *Flow, r *http.Request, requestBody []byte, truncated bool, requestBodySHA256 string) (*Rule, error) {
	n.capture.mu.Lock()
	var deviceRules, sceneRules captureRules
	if attempt := n.capture.deviceAttempts[flow.DeviceID]; attempt != nil && attempt.id == flow.attemptID {
		deviceRules = attempt.rules
		// The run owns its scene, including a deliberately empty selection.
		sceneRules = attempt.sceneRules
	} else if state := n.capture.workspaces[workspace]; flow.attemptID == "" && state != nil {
		sceneRules = state.sceneRules
	}
	n.capture.mu.Unlock()
	if rule, err := selectCaptureRule(ctx, deviceRules, r, requestBody, truncated, requestBodySHA256); err != nil || rule != nil {
		return rule, err
	}
	return selectCaptureRule(ctx, sceneRules, r, requestBody, truncated, requestBodySHA256)
}

func selectCaptureRule(ctx context.Context, rules captureRules, r *http.Request, requestBody []byte, truncated bool, requestBodySHA256 string) (*Rule, error) {
	if rules.err != nil || len(rules.items) == 0 {
		return nil, rules.err
	}
	return selectRule(ctx, rules.items, &requestMatch{request: r, patterns: rules.patterns, sha256: requestBodySHA256, body: requestBodyMatcher{request: r, wire: requestBody}, bodyUnavailable: truncated})
}

func (n *Netplane) mockRuleBody(ctx context.Context, workspace string, rule Rule) ([]byte, error) {
	if rule.BodyBase64 != "" {
		body, err := base64.StdEncoding.DecodeString(rule.BodyBase64)
		if err != nil {
			return nil, err
		}
		return body, nil
	}
	body := []byte(rule.Body)
	if rule.MessageType != "" {
		descriptor := rule.SchemaDescriptorBase64
		if descriptor == "" && n.Descriptors != nil {
			descriptor, _ = n.Descriptors.DescriptorForMessage(ctx, workspace, rule.MessageType)
		}
		if descriptor == "" && len(rule.SchemaSources) == 0 && len(rule.SchemaRoots) == 0 {
			return nil, errors.New("COMPILED_SCHEMA_REQUIRED")
		}
		schemas, err := LoadProto(ctx, rule.SchemaSources, rule.SchemaRoots, descriptor)
		if err != nil {
			return nil, err
		}
		if body, err = schemas.FromJSON(rule.MessageType, body); err != nil {
			return nil, err
		}
		if rule.Grpc {
			encoding := firstHeaderValue(rule.Headers, "grpc-encoding")
			body, err = EncodeGRPC([]GRPCMessage{{Compressed: encoding != "" && encoding != "identity", Body: body}}, encoding)
			if err != nil {
				return nil, err
			}
		}
	}
	return body, nil
}

func (n *Netplane) applyCapturePatch(workspace string, rule *Rule, body []byte, encoding string) ([]byte, error) {
	if rule == nil {
		return body, nil
	}
	if len(rule.JsonPatches) > 0 {
		scope := &rewriteScope{pool: n.ruleMemory, workspace: workspace}
		defer scope.close()
		return patchJSON(scope, *rule, body)
	}
	if rule.Action != "patch" {
		return body, nil
	}
	descriptor := rule.SchemaDescriptorBase64
	if descriptor == "" && n.Descriptors != nil {
		descriptor, _ = n.Descriptors.DescriptorForMessage(context.Background(), workspace, rule.MessageType)
	}
	if rule.MessageType == "" || descriptor == "" && len(rule.SchemaSources) == 0 && len(rule.SchemaRoots) == 0 {
		return nil, errors.New("COMPILED_SCHEMA_REQUIRED")
	}
	var err error
	if rule.Grpc {
		if body, err = DecodeUnary(body, encoding); err != nil {
			return nil, err
		}
	}
	schemas, err := LoadProto(context.Background(), rule.SchemaSources, rule.SchemaRoots, descriptor)
	if err != nil {
		return nil, err
	}
	message, err := schemas.PatchMessage(rule.MessageType, body, rule.Patches)
	if err != nil {
		return nil, err
	}
	body, err = proto.MarshalOptions{Deterministic: true}.Marshal(message)
	if err != nil || !rule.Grpc {
		return body, err
	}
	return EncodeGRPC([]GRPCMessage{{Compressed: encoding != "" && encoding != "identity", Body: body}}, encoding)
}

func (n *Netplane) closeCapture() error {
	n.capture.proxyMu.Lock()
	defer n.capture.proxyMu.Unlock()
	n.capture.mu.Lock()
	endpoints := make([]*captureEndpoint, 0, len(n.capture.endpoints))
	for _, ep := range n.capture.endpoints {
		endpoints = append(endpoints, ep)
	}
	devices := make([]*captureDevice, 0, len(n.capture.devices))
	for _, device := range n.capture.devices {
		devices = append(devices, device)
	}
	restore := n.capture.macProxyOwner != nil
	n.capture.endpoints = map[string]*captureEndpoint{}
	n.capture.devices = map[string]*captureDevice{}
	n.capture.macProxyOwner = nil
	n.capture.mu.Unlock()
	ctx := context.Background()
	var result error
	if restore {
		result = errors.Join(result, RestoreMacSystemProxy(ctx, n.DB.Root))
	}
	for _, device := range devices {
		if device.Active && device.DeviceSet {
			result = errors.Join(result, n.clearDeviceProxy(ctx, device.Device, device.Address))
		}
	}
	for _, ep := range endpoints {
		result = errors.Join(result, ep.close())
	}
	n.capture.stopMacTunnels()
	return result
}
