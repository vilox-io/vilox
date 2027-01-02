package netplane

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"google.golang.org/protobuf/proto"
)

type capturePlane struct {
	configMu         sync.Mutex
	mu               sync.Mutex
	proxyMu          sync.RWMutex
	macProxyMu       sync.Mutex
	ownersChanged    chan struct{}
	workspaces       map[string]*captureWorkspace
	devices          map[string]*captureDevice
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

// CaptureRules holds one immutable set of interception targets and matchers.
type CaptureRules struct {
	items    []Rule
	targets  []string
	patterns map[string]*regexp.Regexp
	err      error
}

func CompileCaptureRules(rules []Rule) CaptureRules {
	set := CaptureRules{items: append([]Rule(nil), rules...)}
	seen := make(map[string]bool)
	for _, rule := range rules {
		if target := ruleTarget(rule); target != "" && !seen[target] {
			seen[target] = true
			set.targets = append(set.targets, target)
		}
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
	id        string
	workspace *captureWorkspace
	ctx       context.Context
	route     CaptureRoute
	writeFlow func(Flow)
	writes    sync.WaitGroup
	// Only request metadata survives hot-cache eviction for this attempt.
	// Terminal summaries are append-only so readers can scan outside capture.mu.
	terminal []FlowSummary
	pending  map[string]FlowSummary
	writing  map[string]*Flow
	ready    chan struct{}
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
	sceneRules  CaptureRules
	sceneLoaded bool
	flows       map[string][]*Flow
	flowsByID   map[string]*Flow
	flowBytes   int
	openFlows   map[string]FlowSummary
	flowSeq     int64
}

type captureOwnerKind string

const (
	captureOwnerManual captureOwnerKind = "manual"
	captureOwnerRun    captureOwnerKind = "run"
	captureOwnerStudio captureOwnerKind = "studio"
)

func (c *capturePlane) notifyOwners() {
	c.mu.Lock()
	close(c.ownersChanged)
	c.ownersChanged = make(chan struct{})
	c.mu.Unlock()
}

// Snapshot after any in-flight proxy mutation. Subscribe under the same lock
// so a start, return or disconnect cannot be missed between snapshots.
func (n *Netplane) CaptureOwners(workspace, sessionID string) (map[string]contracts.CaptureOwner, <-chan struct{}) {
	c := n.capture
	c.proxyMu.Lock()
	defer c.proxyMu.Unlock()
	c.mu.Lock()
	defer c.mu.Unlock()
	owners := make(map[string]contracts.CaptureOwner)
	for id, d := range c.devices {
		if !d.Active && !d.DeviceSet && c.macProxyOwner != d {
			continue
		}
		owner := contracts.CaptureOwner{
			WorkspaceID: d.Workspace, Kind: string(d.OwnerKind),
			Borrowed: d.RunID != "" && d.OwnerKind != captureOwnerRun,
			Pending:  !d.Active || (d.OwnerKind == captureOwnerStudio && d.OwnerID == "" && d.RunID == ""),
			CanStop:  d.Workspace == workspace && d.RunID == "" && d.ownedBy(captureOwnerStudio, sessionID),
		}
		if d.Active {
			owner.Proxy = d.Address
		}
		owners[id] = owner
	}
	return owners, c.ownersChanged
}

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
	ctx         context.Context
	cancel      context.CancelFunc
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
	ctx, cancel := context.WithCancel(context.Background())
	owned := &captureConn{Conn: conn, endpoint: ep, ctx: ctx, cancel: cancel}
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

func (c *captureConn) setIntercepted(value bool) {
	c.endpoint.mu.Lock()
	c.intercepted = value
	c.endpoint.mu.Unlock()
}

func (c *captureConn) Close() error {
	c.once.Do(func() {
		c.cancel()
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
		ownersChanged:    make(chan struct{}),
		workspaces:       map[string]*captureWorkspace{},
		devices:          map[string]*captureDevice{},
		endpoints:        map[string]*captureEndpoint{},
		deviceAttempts:   map[string]*captureAttempt{},
		mockStates:       map[string]*mockSequenceState{},
		macTunnelContext: macTunnelContext,
		stopMacTunnels:   stopMacTunnels,
	}
}

// A frozen attempt needs the flow buffer even if it never starts a proxy.
func (c *capturePlane) workspaceLocked(workspace string) *captureWorkspace {
	state := c.workspaces[workspace]
	if state == nil {
		state = &captureWorkspace{
			flows:     map[string][]*Flow{},
			flowsByID: map[string]*Flow{},
			openFlows: map[string]FlowSummary{},
		}
		c.workspaces[workspace] = state
	}
	return state
}

// captureWorkspaceState loads or refreshes one workspace's capture hosts,
// upstream environment and file root. Capture state is scoped to the caller's
// workspace; it is never a process-wide active selection.
func (n *Netplane) captureWorkspaceState(ctx context.Context, workspace string) (*captureWorkspace, error) {
	if n == nil || n.capture == nil || workspace == "" {
		return nil, errors.New("CAPTURE_WORKSPACE_REQUIRED")
	}
	// Serialize the database read through publication so a slower refresh
	// cannot overwrite newer configuration or repopulate a released workspace.
	n.capture.configMu.Lock()
	defer n.capture.configMu.Unlock()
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
	state := n.capture.workspaceLocked(workspace)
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
	n.capture.mu.Unlock()
	if !loaded {
		if err := n.reloadWorkspaceScene(workspace, state, nil); err != nil {
			return nil, err
		}
	}
	return state, nil
}

func (n *Netplane) reloadWorkspaceScene(workspace string, state *captureWorkspace, pending *mockLibraryState) error {
	// All scene publishers share the lock with rule writers. An edit already
	// owns it from the initial read through the final scene rename.
	if pending == nil {
		mockWriteMu.Lock()
		defer mockWriteMu.Unlock()
	}
	n.capture.mu.Lock()
	root := state.root
	n.capture.mu.Unlock()
	var rules []Rule
	var err error
	if pending == nil {
		rules, err = CompileScene(root)
	} else {
		if pending.ScenesPath != filepath.Join(root, "mocks", mockScenesFileName) {
			return errors.New("MOCK_SCENE_CHANGED")
		}
		scene, sceneErr := activeMockScene(&pending.Library)
		if sceneErr != nil {
			return sceneErr
		}
		rules, err = compileMockScene(context.Background(), pending.Library, scene)
	}
	if err != nil {
		return err
	}
	compiled := CompileCaptureRules(rules)
	if compiled.err != nil {
		return compiled.err
	}
	if err := n.prepareMacBypass(context.Background(), "", workspace, &compiled); err != nil {
		return err
	}
	// Commit the complete scene file only after the new rules are ready.
	if pending != nil {
		if err := n.writeMockScenes(pending); err != nil {
			// The proxy was prepared for the proposal. Return its exceptions
			// to the still-active scene while retaining any later external changes.
			if restoreErr := n.prepareMacBypass(context.Background(), "", workspace, nil); restoreErr != nil {
				return errors.Join(err, restoreErr)
			}
			return err
		}
	}
	n.capture.mu.Lock()
	if n.capture.workspaces[workspace] == state && state.root == root {
		state.sceneRules = compiled
		state.sceneLoaded = true
	}
	n.capture.mu.Unlock()
	return nil
}

func manualOwner(sessionID string) captureOwnerKind {
	if sessionID != "" {
		return captureOwnerStudio
	}
	return captureOwnerManual
}

func (n *Netplane) acquireCaptureDevice(deviceID, operation string) (func(), error) {
	if n == nil || n.capture == nil || n.Authority == nil {
		return nil, errors.New("NETPLANE_UNAVAILABLE")
	}
	return n.Authority.AcquireOperation(deviceID, operation)
}

// Resolve the live carrier and session only after acquiring the device. Keep
// the hold through verification and rollback, not for the lifetime of the
// proxy: manual actions and same-workspace batches must still be able to run.
func (n *Netplane) StartManualDevice(ctx context.Context, deviceID, workspace, sessionID string) (string, error) {
	release, err := n.acquireCaptureDevice(deviceID, "capture.start")
	if err != nil {
		return "", err
	}
	defer release()
	device, err := n.Authority.LiveDevice(ctx, deviceID)
	if err != nil {
		return "", err
	}
	return n.ensureDevice(ctx, device, workspace, manualOwner(sessionID), sessionID)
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

// The caller holds the device through either a manual action or a batch.
// Only iOS simulators also share a single host-wide system proxy.
func (n *Netplane) ensureDevice(ctx context.Context, device contracts.Device, workspace string, ownerKind captureOwnerKind, ownerID string) (string, error) {
	if n == nil || n.capture == nil {
		return "", errors.New("NETPLANE_UNAVAILABLE")
	}
	if workspace == "" {
		return "", errors.New("CAPTURE_WORKSPACE_REQUIRED")
	}
	if ownerKind != captureOwnerRun {
		if _, err := n.workspaceSceneState(ctx, workspace); err != nil {
			return "", err
		}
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
	defer n.capture.notifyOwners()
	defer n.capture.proxyMu.RUnlock()
	if iosSimulator {
		n.capture.macProxyMu.Lock()
		defer n.capture.macProxyMu.Unlock()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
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
		if !previous.ownedBy(ownerKind, ownerID) {
			return "", fmt.Errorf("CAPTURE_OWNER_CONFLICT: device %s %s, finish proxy cleanup first", device.DeviceID, captureOwnerFact(previous))
		}
	}
	if active {
		// A run may reuse an active manual or Studio endpoint only in its own
		// workspace. Its RunID grants release of the borrow, not the underlying
		// capture.
		if previous.Workspace != workspace {
			return "", fmt.Errorf("CAPTURE_WORKSPACE_CONFLICT: device %s %s", device.DeviceID, captureOwnerFact(previous))
		}
		if !previous.canJoin(ownerKind, ownerID) {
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
		if ownerKind == captureOwnerRun {
			n.capture.mu.Lock()
			previous.RunID = ownerID
			n.capture.mu.Unlock()
		}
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
	// A run immediately calls StopRunDevice under its batch lease on failure.
	// Transfer the partial setup to that single exit. If setup never touched
	// a pre-existing pending proxy, leave its original owner in place.
	fail := func(cause error, retainProxy, attemptedProxy bool) (string, error) {
		n.capture.mu.Lock()
		current.Active = false
		if ownerKind == captureOwnerRun && (!pending || attemptedProxy) {
			current.DeviceSet = retainProxy || current.DeviceSet
			n.capture.devices[device.DeviceID] = current
			n.capture.mu.Unlock()
			return "", cause
		}
		// Manual operations have no batch defer. Close the listener here and
		// keep a provider's unresolved write for an explicit stop.
		current.RunID = ""
		cleanup, cancel := captureCleanupContext(ctx)
		stopErr := n.releaseCaptureDeviceLocked(cleanup, current)
		cancel()
		n.capture.mu.Lock()
		record := n.capture.devices[device.DeviceID]
		record.DeviceSet = retainProxy || current.DeviceSet
		if pending && attemptedProxy && record.DeviceSet {
			record.OwnerKind, record.OwnerID, record.RunID = ownerKind, ownerID, ""
		}
		n.capture.mu.Unlock()
		n.capture.discardIdle(device.DeviceID)
		return "", errors.Join(cause, stopErr)
	}

	if ownerKind != captureOwnerRun {
		if err := n.ensureMockWatcher(ctx, workspace); err != nil {
			return fail(err, pending, false)
		}
	}

	if err := ctx.Err(); err != nil {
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
	if err := ctx.Err(); err != nil {
		return fail(err, false, true)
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
// hosts/environment, flows, mock file watchers and hit counters. Callers
// first check the workspace is idle. Dropping the open entries also
// prevents late responses from entering a re-created workspace.
func (n *Netplane) ReleaseWorkspace(workspace string) {
	if n == nil || n.capture == nil || workspace == "" {
		return
	}
	n.capture.configMu.Lock()
	n.capture.mu.Lock()
	delete(n.capture.workspaces, workspace)
	n.capture.mu.Unlock()
	n.capture.configMu.Unlock()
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
	return checkMacProxyOwnership(ctx, MacProxyPort)
}

func checkMacProxyOwnership(ctx context.Context, port int) error {
	owned, err := macProxyPointsAtVilox(ctx, port)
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

func (n *Netplane) StopManualDevice(ctx context.Context, deviceID, workspace, sessionID string) (string, error) {
	release, err := n.acquireCaptureDevice(deviceID, "capture.stop")
	if err != nil {
		return "", err
	}
	defer release()
	proxy := n.DeviceProxy(deviceID)
	return proxy, n.stopDevice(ctx, deviceID, workspace, manualOwner(sessionID), sessionID)
}

func (n *Netplane) StopStudioSession(ctx context.Context, workspace, sessionID string) error {
	if n == nil || n.capture == nil {
		return nil
	}
	// A Studio disconnect is a batch boundary: taking the write lock keeps a
	// start that is still entering from slipping between the session snapshot
	// and the per-device teardown.
	n.capture.proxyMu.Lock()
	defer n.capture.notifyOwners()
	defer n.capture.proxyMu.Unlock()
	n.capture.mu.Lock()
	var devices []*captureDevice
	for _, device := range n.capture.devices {
		if device.Workspace != workspace || device.OwnerKind != captureOwnerStudio || device.OwnerID != sessionID {
			continue
		}
		// The last borrower will stop the endpoint inside its batch lease.
		device.OwnerID = ""
		if device.RunID == "" && (device.Active || device.DeviceSet || n.capture.macProxyOwner == device) {
			devices = append(devices, device)
		}
	}
	n.capture.mu.Unlock()
	var result error
	for _, device := range devices {
		id := device.Device.DeviceID
		release, err := n.Authority.AcquireDeviceCleanup(id, "capture.stop", func() {
			// A local action was in flight. It can itself have borrowed and
			// returned this endpoint before releasing the device.
			n.capture.proxyMu.Lock()
			defer n.capture.notifyOwners()
			defer n.capture.proxyMu.Unlock()
			n.capture.mu.Lock()
			current := n.capture.devices[id]
			n.capture.mu.Unlock()
			if current != device || device.RunID != "" {
				return
			}
			if err := n.stopDeviceLocked(ctx, id, workspace, captureOwnerStudio, ""); err != nil {
				slog.Error("Studio capture cleanup failed", "deviceId", id, "error", err)
			}
		})
		if err != nil && device.Active {
			// A foreign process owns the device. End this page's listener
			// without writing the proxy. Keep only a real pending restore.
			n.capture.mu.Lock()
			ep := n.capture.detachEndpointLocked(device)
			n.capture.mu.Unlock()
			if ep != nil {
				err = errors.Join(err, ep.close())
			}
			n.capture.discardIdle(id)
		}
		if release != nil {
			err = n.stopDeviceLocked(ctx, id, workspace, captureOwnerStudio, "")
			release()
		}
		result = errors.Join(result, err)
	}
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
	defer n.capture.notifyOwners()
	defer n.capture.proxyMu.RUnlock()
	n.capture.mu.Lock()
	device := n.capture.devices[deviceID]
	n.capture.mu.Unlock()
	if device == nil {
		// Explicit stop also restores a saved proxy from a previous Engine.
		if ownerKind == captureOwnerRun {
			return nil
		}
		live, err := n.Authority.LiveDevice(ctx, deviceID)
		if err != nil || (live.Kind != "physical" && live.Platform != "android") {
			return err
		}
		return n.stopSavedProxy(ctx, live)
	}
	if device.Device.Platform == "ios" && device.Device.Kind == "simulator" {
		n.capture.macProxyMu.Lock()
		defer n.capture.macProxyMu.Unlock()
	}
	return n.stopDeviceLocked(ctx, deviceID, workspace, ownerKind, ownerID)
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
	return n.clearLiveProxy(ctx, device, address)
}

// A WLAN restore may use the full three-minute provider budget. Cleanup
// owns its deadline even when setup or the owning run was cancelled.
func captureCleanupContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
}

func (n *Netplane) stopDeviceLocked(ctx context.Context, deviceID, workspace string, ownerKind captureOwnerKind, ownerID string) error {
	ctx, cancel := captureCleanupContext(ctx)
	defer cancel()
	defer n.capture.discardIdle(deviceID)
	n.capture.mu.Lock()
	device := n.capture.devices[deviceID]
	if device == nil {
		n.capture.mu.Unlock()
		return nil
	}
	if ownerKind == captureOwnerRun {
		if device.Workspace != workspace || device.RunID != ownerID {
			n.capture.mu.Unlock()
			return nil
		}
		device.RunID = ""
		// Return a borrowed endpoint unless its Studio owner has left.
		if device.OwnerKind != captureOwnerRun && !(device.OwnerKind == captureOwnerStudio && device.OwnerID == "") {
			mac := n.capture.macProxyOwner == device
			n.capture.mu.Unlock()
			if mac {
				return n.syncMacBypassLocked(ctx, device, "", nil)
			}
			return nil
		}
	} else {
		if device.Workspace != workspace {
			n.capture.mu.Unlock()
			return fmt.Errorf("CAPTURE_WORKSPACE_CONFLICT: device %s %s", deviceID, captureOwnerFact(device))
		}
		if !device.ownedBy(ownerKind, ownerID) || device.RunID != "" {
			n.capture.mu.Unlock()
			return fmt.Errorf("CAPTURE_OWNER_CONFLICT: device %s %s", deviceID, captureOwnerFact(device))
		}
	}
	return n.releaseCaptureDeviceLocked(ctx, device)
}

func (device *captureDevice) canJoin(kind captureOwnerKind, id string) bool {
	if device.OwnerKind == captureOwnerStudio && device.OwnerID == "" {
		return false
	}
	if kind == captureOwnerRun {
		return device.RunID == "" || device.RunID == id
	}
	return device.RunID == "" && device.ownedBy(kind, id)
}

// A pending restore outlives its run or disconnected page. It can then
// be completed explicitly by the workspace, never by another workspace.
func (device *captureDevice) ownedBy(kind captureOwnerKind, id string) bool {
	if (!device.Active && device.OwnerKind == captureOwnerRun) || (device.OwnerKind == captureOwnerStudio && device.OwnerID == "") {
		return true
	}
	return device.OwnerKind == kind && device.OwnerID == id
}

func (c *capturePlane) discardIdle(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if d := c.devices[id]; d != nil && d.RunID == "" && !d.Active && !d.DeviceSet && c.macProxyOwner != d {
		delete(c.devices, id)
	}
}

// Return the listener to close, except for a Mac proxy whose listener
// must stay available until the host's original settings are restored.
func (c *capturePlane) detachEndpointLocked(device *captureDevice) *captureEndpoint {
	device.Active = false
	ep := c.endpoints[device.Key]
	if ep == nil {
		return nil
	}
	delete(ep.devices, device.Device.DeviceID)
	if len(ep.devices) != 0 || c.macProxyOwner == device {
		return nil
	}
	delete(c.endpoints, device.Key)
	return ep
}

func (n *Netplane) releaseCaptureDeviceLocked(ctx context.Context, device *captureDevice) error {
	active := device.Active
	ep := n.capture.detachEndpointLocked(device)
	if n.capture.macProxyOwner == device {
		mac := n.capture.endpoints[device.Key]
		n.capture.mu.Unlock()
		// A takeover between the last step and cleanup is still observable.
		// Restore only slots that continue to point to our listener.
		var ownershipErr error
		if active {
			ownershipErr = checkMacProxyOwnership(ctx, device.Port)
		}
		return errors.Join(ownershipErr, n.stopMacProxy(ctx, device.Key, mac))
	}
	n.capture.mu.Unlock()
	var result error
	if device.DeviceSet {
		// The provider that wrote the device's proxy state owns its teardown:
		// Android clears the system setting, Harmony reverts the WLAN proxy and
		// removes the reverse route it established.
		result = n.stopDeviceProxy(ctx, device)
	}
	if ep != nil {
		result = errors.Join(result, ep.close())
	}
	return result
}

func (n *Netplane) stopDeviceProxy(ctx context.Context, device *captureDevice) error {
	err := n.clearDeviceProxy(ctx, device.Device, device.Address)
	pending := false
	if err != nil {
		owned, checkErr := n.deviceProxyPending(device.Device, device.Address, device.Device.Platform == "harmony" || device.Device.Platform == "ios")
		pending = owned || checkErr != nil
		err = errors.Join(err, checkErr)
	}
	n.capture.mu.Lock()
	device.DeviceSet = pending
	n.capture.mu.Unlock()
	return err
}

func (n *Netplane) stopMacProxy(ctx context.Context, key string, ep *captureEndpoint) error {
	released, err := restoreMacSystemProxy(ctx, n.DB.Root)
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
	// Carriers and prepared sessions can change between start and stop.
	if n.Authority == nil {
		return errors.New("NETPLANE_UNAVAILABLE")
	}
	live, err := n.Authority.LiveDevice(ctx, device.DeviceID)
	if err != nil {
		return err
	}
	if live.DeviceID != device.DeviceID || live.PlatformIdentityRef != device.PlatformIdentityRef ||
		live.Platform != device.Platform || live.Kind != device.Kind {
		return errors.New("CAPTURE_DEVICE_CONFLICT: proxy cleanup device identity changed")
	}
	return n.clearLiveProxy(ctx, live, address)
}

func (n *Netplane) clearLiveProxy(ctx context.Context, device contracts.Device, address string) error {
	if device.Platform == "ios" && device.SessionID == "" {
		return errors.New("IOS_PROXY_DEVICE_NOT_PREPARED")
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
	return errors.New("CAPTURE_PROXY_PROVIDER_UNAVAILABLE")
}

// ManualCaptureActive includes a Studio or CLI session temporarily borrowed
// by a run. A batch-owned proxy alone does not opt UI cells into interception.
func (n *Netplane) ManualCaptureActive(deviceID string) bool {
	if n == nil || n.capture == nil {
		return false
	}
	n.capture.mu.Lock()
	defer n.capture.mu.Unlock()
	device := n.capture.devices[deviceID]
	return device != nil && device.Active && device.OwnerKind != captureOwnerRun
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

func (n *Netplane) BeginCaptureAttempt(ctx context.Context, workspace string, device contracts.Device, attemptID string, route CaptureRoute, writeFlow func(Flow)) (int64, error) {
	n.capture.mu.Lock()
	if err := ctx.Err(); err != nil {
		n.capture.mu.Unlock()
		return 0, err
	}
	if n.capture.deviceAttempts[device.DeviceID] != nil {
		n.capture.mu.Unlock()
		return 0, errors.New("CAPTURE_OWNER_CONFLICT: device already has an active attempt")
	}
	n.capture.clearMockStates(device.DeviceID)
	state := n.capture.workspaceLocked(workspace)
	n.capture.deviceAttempts[device.DeviceID] = &captureAttempt{
		id: attemptID, workspace: state, ctx: ctx, route: route, writeFlow: writeFlow,
		pending: make(map[string]FlowSummary), writing: make(map[string]*Flow),
	}
	seq := state.flowSeq
	n.capture.mu.Unlock()
	if device.Platform == "ios" && device.Kind == "simulator" {
		err := n.prepareMacBypass(ctx, device.DeviceID, workspace, nil)
		if err == nil {
			err = ctx.Err()
		}
		if err != nil {
			n.EndCaptureAttempt(device.DeviceID, attemptID)
			return seq, err
		}
	}
	return seq, nil
}

func (n *Netplane) SetAttemptMocks(ctx context.Context, workspace string, device contracts.Device, attemptID string, compiled CaptureRules) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	n.capture.mu.Lock()
	attempt := n.capture.deviceAttempts[device.DeviceID]
	if attempt == nil || attempt.id != attemptID || attempt.workspace != n.capture.workspaces[workspace] || attempt.ctx.Err() != nil {
		n.capture.mu.Unlock()
		return errors.New("MOCK_ATTEMPT_ENDED")
	}
	if compiled.err != nil {
		n.capture.mu.Unlock()
		return compiled.err
	}
	if device.Platform == "ios" && device.Kind == "simulator" {
		// Check the attempt before changing system exceptions. Recheck after
		// the external operation, which must not hold the flow lock.
		n.capture.mu.Unlock()
		if err := n.prepareMacBypass(ctx, device.DeviceID, workspace, &compiled); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		n.capture.mu.Lock()
		if n.capture.deviceAttempts[device.DeviceID] != attempt || attempt.workspace != n.capture.workspaces[workspace] || attempt.ctx.Err() != nil {
			n.capture.mu.Unlock()
			return errors.New("MOCK_ATTEMPT_ENDED")
		}
	}
	attempt.route.rules = compiled
	n.capture.mu.Unlock()
	return nil
}

// EndCaptureAttempt detaches the route, drains admitted writes and records
// requests still open at this boundary. A late response can complete in the
// live cache, but cannot change a closed recording or write into a repeat.
func (n *Netplane) EndCaptureAttempt(deviceID, attemptID string) (incomplete bool) {
	n.capture.mu.Lock()
	attempt := n.capture.deviceAttempts[deviceID]
	if attempt == nil || attempt.id != attemptID {
		n.capture.mu.Unlock()
		return false
	}
	delete(n.capture.deviceAttempts, deviceID)
	attempt.notifyReaders()
	n.capture.clearMockStates(deviceID)
	n.capture.mu.Unlock()
	attempt.writes.Wait()
	return attempt.archivePending()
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
	return n.reloadScene(workspace, nil)
}

func (n *Netplane) reloadScene(workspace string, pending *mockLibraryState) error {
	if n == nil || n.capture == nil {
		if pending != nil {
			return n.writeMockScenes(pending)
		}
		return nil
	}
	state, err := n.captureWorkspaceState(context.Background(), workspace)
	if err != nil {
		return err
	}
	return n.reloadWorkspaceScene(workspace, state, pending)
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

// Commit the match against the attempt that admitted the request. Even an
// unmatched request must pass this check before it can go to the network.
func (n *Netplane) resolveCaptureMatch(flow *Flow, rule *Rule) (*Rule, string) {
	n.capture.mu.Lock()
	defer n.capture.mu.Unlock()
	deviceID := flow.DeviceID
	active := n.capture.deviceAttempts[deviceID]
	if active == nil {
		if flow.attemptID != "" {
			return rule, "attemptEnded"
		}
	} else if active.id != flow.attemptID || active.ctx.Err() != nil {
		return rule, "attemptEnded"
	}
	if rule == nil || rule.Action != "mock" || rule.State == nil {
		return rule, ""
	}
	state := rule.State
	stateID := state.StateID
	if stateID == "" {
		stateID = rule.ID
	}
	key := deviceID + "\x00" + stateID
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
		materialized := responseRule(*rule, step.Response)
		return &materialized, ""
	}
	if state.Exhaustion == "repeatLast" && len(state.Sequence) != 0 {
		materialized := responseRule(*rule, state.Sequence[len(state.Sequence)-1].Response)
		return &materialized, ""
	}
	return rule, state.Exhaustion
}

func (route CaptureRoute) matchCaptureRule(ctx context.Context, flow *Flow, r *http.Request, content []byte) (*Rule, error) {
	match := &requestMatch{
		request: r, sha256: flow.RequestBodySHA256, bodyUnavailable: flow.Truncated,
		body: sync.OnceValues(func() ([]byte, error) {
			if flow.Incomplete {
				return nil, errors.New("REQUEST_BODY_UNAVAILABLE")
			}
			return flow.RequestPayload(content, nil)
		}),
	}
	for _, rules := range []CaptureRules{route.rules, route.sceneRules} {
		if rules.err != nil {
			return nil, rules.err
		}
		match.patterns = rules.patterns
		if rule, err := selectRule(ctx, rules.items, match); err != nil || rule != nil {
			return rule, err
		}
	}
	return nil, nil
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
		scope := &rewriteScope{pool: n.memory, workspace: workspace}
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
	defer n.capture.notifyOwners()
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
	var result error
	if restore {
		ctx, cancel := captureCleanupContext(context.Background())
		result = errors.Join(result, RestoreMacSystemProxy(ctx, n.DB.Root))
		cancel()
	}
	for _, device := range devices {
		if device.Active && device.DeviceSet {
			release, err := n.acquireCaptureDevice(device.Device.DeviceID, "capture.stop")
			if err == nil {
				ctx, cancel := captureCleanupContext(context.Background())
				err = n.clearDeviceProxy(ctx, device.Device, device.Address)
				cancel()
				release()
			}
			result = errors.Join(result, err)
		}
	}
	for _, ep := range endpoints {
		result = errors.Join(result, ep.close())
	}
	n.capture.stopMacTunnels()
	return result
}
