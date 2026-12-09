package netplane

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/vilox-io/vilox/engine/contracts"
	"google.golang.org/protobuf/proto"
)

type capturePlane struct {
	mu              sync.Mutex
	proxyMu         sync.Mutex
	workspaces      map[string]*captureWorkspace
	devices         map[string]*captureDevice
	endpoints       map[string]*captureEndpoint
	deviceAttempts  map[string]*captureAttempt
	mockStates      map[string]*mockSequenceState
	macProxyStarted bool
}

type mockSequenceState struct {
	step      int
	remaining int64
}

type captureAttempt struct {
	id        string
	rules     []Rule
	writeFlow func(Flow)
	writes    sync.WaitGroup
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
	Reverse   bool
	SystemSet bool
	Active    bool
}

type captureWorkspace struct {
	root        string
	hosts       []string
	environment *networkEnvironment
	sceneRules  []Rule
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
	endpoint *captureEndpoint
	once     sync.Once
	closeErr error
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
	conns := make([]*captureConn, 0, len(ep.conns))
	for conn := range ep.conns {
		conns = append(conns, conn)
	}
	ep.mu.Unlock()
	result := ep.listener.Close()
	for _, conn := range conns {
		result = errors.Join(result, conn.Close())
	}
	return result
}

func newCapturePlane() *capturePlane {
	return &capturePlane{
		workspaces:     map[string]*captureWorkspace{},
		devices:        map[string]*captureDevice{},
		endpoints:      map[string]*captureEndpoint{},
		deviceAttempts: map[string]*captureAttempt{},
		mockStates:     map[string]*mockSequenceState{},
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
	n.capture.mu.Lock()
	state := n.capture.workspaces[workspace]
	if state != nil && state.root == root {
		state.sceneRules = rules
		state.sceneLoaded = true
	}
	n.capture.mu.Unlock()
	return nil
}

// EnsureManualDevice starts or joins a manual capture endpoint in the caller's
// workspace. Runs may reuse this endpoint, but only manual capture.stop owns
// its lifecycle.
func (n *Netplane) EnsureManualDevice(ctx context.Context, device contracts.Device, workspace string) (string, error) {
	return n.ensureDevice(ctx, device, workspace, captureOwnerManual, "")
}

func (n *Netplane) EnsureStudioDevice(ctx context.Context, device contracts.Device, workspace, sessionID string) (string, error) {
	return n.ensureDevice(ctx, device, workspace, captureOwnerStudio, sessionID)
}

// EnsureRunDevice is the run-owned form of capture setup. The device session
// remembers which run acquired it, so batch cleanup releases only that run's
// resources and never stops a user's manual capture session.
func (n *Netplane) EnsureRunDevice(ctx context.Context, device contracts.Device, workspace, runID string) (string, error) {
	return n.ensureDevice(ctx, device, workspace, captureOwnerRun, runID)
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
	listenHost := "127.0.0.1"
	if device.Kind != "simulator" {
		listenHost = "0.0.0.0"
	}
	proxy := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	if device.Kind != "simulator" {
		lan, probeErr := macLANAddress(ctx)
		if probeErr != nil {
			return "", probeErr
		}
		proxy = net.JoinHostPort(lan.String(), strconv.Itoa(port))
	}
	key := strconv.Itoa(port)

	n.capture.proxyMu.Lock()
	defer n.capture.proxyMu.Unlock()
	n.capture.mu.Lock()
	if current := n.capture.devices[device.DeviceID]; current != nil && current.Active {
		if current.Workspace != workspace {
			// A run borrows the device across workspaces: capture scope (hosts,
			// scene rules) and the flow ledger belong to the endpoint owner's
			// workspace, but the device's traffic is physical and the run's own
			// attempt rules still apply to it. Manual/studio owners keep their
			// session; batch cleanup releases only the run's borrow.
			if ownerKind == captureOwnerRun && current.OwnerKind != captureOwnerRun {
				if current.RunID != "" && current.RunID != ownerID {
					n.capture.mu.Unlock()
					return "", fmt.Errorf("CAPTURE_OWNER_CONFLICT: device %s %s", device.DeviceID, captureOwnerFact(current))
				}
				n.capture.mu.Unlock()
				if err := n.ensureMockWatcher(ctx, workspace); err != nil {
					return "", err
				}
				n.capture.mu.Lock()
				current.RunID = ownerID
				n.capture.mu.Unlock()
				return current.Address, nil
			}
			n.capture.mu.Unlock()
			return "", fmt.Errorf("CAPTURE_WORKSPACE_CONFLICT: device %s %s", device.DeviceID, captureOwnerFact(current))
		}
		if current.Key != key {
			n.capture.mu.Unlock()
			return "", fmt.Errorf("CAPTURE_DEVICE_CONFLICT: device %s already uses a different capture port", device.DeviceID)
		}
		if ownerKind == captureOwnerRun && current.RunID != "" && current.RunID != ownerID ||
			ownerKind != captureOwnerRun && current.OwnerKind == captureOwnerRun ||
			ownerKind == captureOwnerStudio && current.OwnerKind == captureOwnerStudio && current.OwnerID != ownerID {
			n.capture.mu.Unlock()
			return "", fmt.Errorf("CAPTURE_OWNER_CONFLICT: device %s %s", device.DeviceID, captureOwnerFact(current))
		}
		n.capture.mu.Unlock()
		if err := n.ensureMockWatcher(ctx, workspace); err != nil {
			return "", err
		}
		n.capture.mu.Lock()
		switch ownerKind {
		case captureOwnerManual:
			current.OwnerKind, current.OwnerID = captureOwnerManual, ""
		case captureOwnerRun:
			current.RunID = ownerID
		}
		n.capture.mu.Unlock()
		return current.Address, nil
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
	n.capture.devices[device.DeviceID] = current
	n.capture.mu.Unlock()
	fail := func(err error) (string, error) {
		if stopErr := n.stopDeviceLocked(context.WithoutCancel(ctx), device.DeviceID, workspace, ownerKind, ownerID, false); stopErr != nil {
			return "", errors.Join(err, stopErr)
		}
		return "", err
	}

	if err := n.ensureMockWatcher(ctx, workspace); err != nil {
		return fail(err)
	}

	if iosSimulator {
		if err := n.enableMacSystemProxy(ctx, device.DeviceID, port); err != nil {
			return fail(err)
		}
	}
	if device.Platform == "android" && device.Kind == "simulator" {
		if err := n.setDeviceProxy(ctx, device, proxy); err != nil {
			return fail(err)
		}
		n.capture.mu.Lock()
		n.capture.devices[device.DeviceID].SystemSet = true
		n.capture.mu.Unlock()
	}
	if device.Platform == "harmony" && device.Kind == "simulator" {
		if err := n.setDeviceProxy(ctx, device, proxy); err != nil {
			return fail(err)
		}
		n.capture.mu.Lock()
		n.capture.devices[device.DeviceID].Reverse = true
		n.capture.mu.Unlock()
	} else if device.Kind == "simulator" && device.Platform == "android" {
		if err := addDeviceReverse(ctx, device, port); err != nil {
			return fail(err)
		}
		n.capture.mu.Lock()
		n.capture.devices[device.DeviceID].Reverse = true
		n.capture.mu.Unlock()
	}
	return proxy, nil
}

func (n *Netplane) enableMacSystemProxy(ctx context.Context, deviceID string, port int) error {
	n.capture.mu.Lock()
	started := n.capture.macProxyStarted
	n.capture.mu.Unlock()
	if !started {
		if err := EnableMacSystemProxy(ctx, n.DB.Root, port); err != nil {
			return err
		}
		n.capture.mu.Lock()
		n.capture.macProxyStarted = true
		n.capture.mu.Unlock()
	}
	n.capture.mu.Lock()
	n.capture.devices[deviceID].SystemSet = true
	n.capture.mu.Unlock()
	return nil
}

// CheckIOSSimulatorProxy fails when another program has replaced the Mac system
// proxy while an iOS simulator cell depends on it. It deliberately does not
// reapply Vilox's proxy: the cell must fail instead of running without capture.
func (n *Netplane) CheckIOSSimulatorProxy(ctx context.Context, device contracts.Device) error {
	if n == nil || n.capture == nil || device.Platform != "ios" || device.Kind != "simulator" {
		return nil
	}
	n.capture.mu.Lock()
	started := n.capture.macProxyStarted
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
		return provider.SetDeviceProxy(ctx, device, proxy)
	}
	if device.Platform == "android" {
		return setAndroidProxy(ctx, device, proxy)
	}
	if device.Platform == "harmony" {
		_, port, err := net.SplitHostPort(proxy)
		if err != nil {
			return err
		}
		number, err := strconv.Atoi(port)
		if err != nil {
			return err
		}
		if device.Kind != "simulator" {
			return nil
		}
		return addDeviceReverse(ctx, device, number)
	}
	return nil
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
	n.capture.proxyMu.Lock()
	defer n.capture.proxyMu.Unlock()
	n.capture.mu.Lock()
	var deviceIDs []string
	for deviceID, device := range n.capture.devices {
		if device.Active && device.Workspace == workspace && device.OwnerKind == captureOwnerStudio && device.OwnerID == sessionID {
			deviceIDs = append(deviceIDs, deviceID)
		}
	}
	n.capture.mu.Unlock()
	var result error
	for _, deviceID := range deviceIDs {
		result = errors.Join(result, n.stopDeviceLocked(ctx, deviceID, workspace, captureOwnerStudio, sessionID, false))
	}
	return result
}

// StopRunDevice releases a run-owned capture session. When the device session
// is user-owned the run was only a consumer, so cleanup intentionally leaves
// the manual capture active.
func (n *Netplane) StopRunDevice(ctx context.Context, deviceID, workspace, runID string) error {
	return n.stopDevice(ctx, deviceID, workspace, captureOwnerRun, runID)
}

func (n *Netplane) stopDevice(ctx context.Context, deviceID, workspace string, ownerKind captureOwnerKind, ownerID string) error {
	if n == nil || n.capture == nil {
		return nil
	}
	n.capture.proxyMu.Lock()
	defer n.capture.proxyMu.Unlock()
	return n.stopDeviceLocked(ctx, deviceID, workspace, ownerKind, ownerID, true)
}

func (n *Netplane) stopDeviceLocked(ctx context.Context, deviceID, workspace string, ownerKind captureOwnerKind, ownerID string, explicit bool) error {
	n.capture.mu.Lock()
	device := n.capture.devices[deviceID]
	if device == nil {
		n.capture.mu.Unlock()
		return nil
	}
	if !device.Active {
		n.capture.mu.Unlock()
		return nil
	}
	switch ownerKind {
	case captureOwnerRun:
		if device.RunID != ownerID {
			n.capture.mu.Unlock()
			return nil
		}
		device.RunID = ""
		if device.OwnerKind != captureOwnerRun {
			n.capture.mu.Unlock()
			return nil
		}
		if device.Workspace != workspace {
			n.capture.mu.Unlock()
			return nil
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
			return nil
		}
		if device.Workspace != workspace {
			n.capture.mu.Unlock()
			return fmt.Errorf("CAPTURE_WORKSPACE_CONFLICT: device %s %s", deviceID, captureOwnerFact(device))
		}
		if device.RunID != "" {
			if explicit {
				n.capture.mu.Unlock()
				return fmt.Errorf("CAPTURE_OWNER_CONFLICT: device %s %s", deviceID, captureOwnerFact(device))
			}
			// SSE teardown never hands ownership to the run: StopStudioSession is
			// not the studio ending its session, only the transport dropping. The
			// device stays studio-owned until capture.stop releases it explicitly;
			// the run keeps its borrow and batch cleanup releases only RunID.
			n.capture.mu.Unlock()
			return nil
		}
	}
	ep := n.capture.endpoints[device.Key]
	device.Active = false
	systemSet := device.SystemSet
	reverse := device.Reverse
	device.SystemSet = false
	device.Reverse = false
	remaining := false
	for _, current := range n.capture.devices {
		if current.Active && current.Key == device.Key {
			remaining = true
			break
		}
	}
	if ep != nil {
		delete(ep.devices, deviceID)
	}
	closeEndpoint := ep != nil && !remaining
	if closeEndpoint {
		delete(n.capture.endpoints, device.Key)
	}
	iosRemaining := false
	for _, current := range n.capture.devices {
		if current.Active && current.Device.Platform == "ios" && current.Device.Kind == "simulator" {
			iosRemaining = true
			break
		}
	}
	restoreMac := !iosRemaining && n.capture.macProxyStarted
	if restoreMac {
		n.capture.macProxyStarted = false
	}
	n.capture.mu.Unlock()
	var result error
	if ep != nil && closeEndpoint {
		result = errors.Join(result, ep.close())
	}
	if n.proxyProvider(device.Device.Platform) != nil {
		if systemSet && device.Device.Platform == "android" {
			result = errors.Join(result, n.clearDeviceProxy(ctx, device.Device))
		}
		if reverse {
			if device.Device.Platform == "harmony" {
				result = errors.Join(result, n.clearDeviceProxy(ctx, device.Device))
			} else {
				result = errors.Join(result, removeDeviceReverse(ctx, device.Device, device.Port))
			}
		}
	} else {
		if systemSet && device.Device.Platform == "android" {
			result = errors.Join(result, clearAndroidProxy(ctx, device.Device))
		}
		if reverse {
			result = errors.Join(result, removeDeviceReverse(ctx, device.Device, device.Port))
		}
	}
	if restoreMac {
		result = errors.Join(result, RestoreMacSystemProxy(ctx, n.DB.Root))
	}
	return result
}

func (n *Netplane) clearDeviceProxy(ctx context.Context, device contracts.Device) error {
	if provider := n.proxyProvider(device.Platform); provider != nil {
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
	if device.Platform == "android" && device.Kind == "simulator" {
		return DeviceProxyAutomatic
	}
	return DeviceProxyManual
}

func deviceProxyHint(device contracts.Device, address string) string {
	switch {
	case device.Platform == "harmony":
		return "在 WLAN 代理里填 " + address + "；装 CA：填好代理后浏览器打开 vilox.ca"
	case device.Platform == "ios" && device.Kind == "physical":
		return "在 Wi-Fi 代理里填 " + address + "；装 CA：填好代理后浏览器打开 vilox.ca，安装后到 设置-通用-关于本机-证书信任设置 开启完全信任"
	case device.Platform == "ios":
		return "Engine 运行期间临时把 Mac 系统代理指向自己，结束恢复原值"
	case device.Platform == "android" && device.Kind == "physical":
		return "在 Wi-Fi 代理里填 " + address + "；装 CA：填好代理后浏览器打开 vilox.ca"
	case device.Platform == "android":
		return "抓包命令自动设置 Android 系统代理"
	default:
		return ""
	}
}

func (n *Netplane) BeginCaptureAttempt(workspace, deviceID, attemptID string, rules []Rule, writeFlow func(Flow)) int64 {
	n.capture.mu.Lock()
	defer n.capture.mu.Unlock()
	n.capture.clearMockStates(deviceID)
	n.capture.deviceAttempts[deviceID] = &captureAttempt{id: attemptID, rules: rules, writeFlow: writeFlow}
	return n.capture.workspaces[workspace].flowSeq
}

func (n *Netplane) SetAttemptMocks(deviceID, attemptID string, rules []Rule) {
	n.capture.mu.Lock()
	defer n.capture.mu.Unlock()
	if attempt := n.capture.deviceAttempts[deviceID]; attempt != nil && attempt.id == attemptID {
		attempt.rules = rules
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
	ca, err := HostCA(n.DB)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(n.DB.Root, hostCAPath)
	result := map[string]any{"file": path}
	if device == nil {
		return result, nil
	}
	installed, err := installDeviceCA(ctx, *device, path, ca.PEM, ca.Cert)
	if err != nil {
		return nil, err
	}
	if device.Platform != "harmony" {
		result["installed"] = installed
	}
	return result, nil
}

func (n *Netplane) advanceMockSequence(deviceID string, rule Rule) (*Rule, string) {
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
	var deviceRules []Rule
	if attempt := n.capture.deviceAttempts[flow.DeviceID]; attempt != nil && attempt.id == flow.attemptID {
		deviceRules = append([]Rule{}, attempt.rules...)
	}
	var sceneRules []Rule
	if state := n.capture.workspaces[workspace]; state != nil {
		sceneRules = append([]Rule{}, state.sceneRules...)
	}
	n.capture.mu.Unlock()
	if rule, err := selectCaptureRule(ctx, deviceRules, r, requestBody, truncated, requestBodySHA256); err != nil || rule != nil {
		return rule, err
	}
	return selectCaptureRule(ctx, sceneRules, r, requestBody, truncated, requestBodySHA256)
}

func selectCaptureRule(ctx context.Context, rules []Rule, r *http.Request, requestBody []byte, truncated bool, requestBodySHA256 string) (*Rule, error) {
	if len(rules) == 0 {
		return nil, nil
	}
	patterns := map[string]*regexp.Regexp{}
	for _, rule := range rules {
		if rule.PathRegex == "" {
			continue
		}
		if pattern := patterns[rule.PathRegex]; pattern != nil {
			continue
		}
		pattern, err := regexp.Compile(rule.PathRegex)
		if err != nil {
			return nil, err
		}
		patterns[rule.PathRegex] = pattern
	}
	return selectRule(ctx, rules, &requestMatch{request: r, patterns: patterns, sha256: requestBodySHA256, body: requestBodyMatcher{request: r, wire: requestBody}, bodyUnavailable: truncated})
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

func setAndroidProxy(ctx context.Context, device contracts.Device, proxy string) error {
	if device.DebugTarget == "" {
		return errors.New("ANDROID_DEBUG_TARGET_REQUIRED")
	}
	command := exec.CommandContext(ctx, "adb", "-s", device.DebugTarget, "shell", "settings", "put", "global", "http_proxy", proxy)
	if output, err := command.CombinedOutput(); err != nil {
		return fmt.Errorf("ADB_PROXY_FAILED: %s: %w", strings.TrimSpace(string(output)), err)
	}
	return nil
}

func clearAndroidProxy(ctx context.Context, device contracts.Device) error {
	if device.DebugTarget == "" {
		return nil
	}
	command := exec.CommandContext(ctx, "adb", "-s", device.DebugTarget, "shell", "settings", "put", "global", "http_proxy", ":0")
	_, err := command.CombinedOutput()
	return err
}

func addDeviceReverse(ctx context.Context, device contracts.Device, port int) error {
	node := "tcp:" + strconv.Itoa(port)
	var command *exec.Cmd
	if device.Platform == "harmony" {
		command = exec.CommandContext(ctx, "hdc", "-t", device.DebugTarget, "rport", node, node)
	} else {
		command = exec.CommandContext(ctx, "adb", "-s", device.DebugTarget, "reverse", node, node)
	}
	if output, err := command.CombinedOutput(); err != nil {
		return fmt.Errorf("DEVICE_REVERSE_FAILED: %s: %w", strings.TrimSpace(string(output)), err)
	}
	return nil
}

func removeDeviceReverse(ctx context.Context, device contracts.Device, port int) error {
	node := "tcp:" + strconv.Itoa(port)
	var command *exec.Cmd
	if device.Platform == "harmony" {
		command = exec.CommandContext(ctx, "hdc", "-t", device.DebugTarget, "fport", "rm", node, node)
	} else {
		command = exec.CommandContext(ctx, "adb", "-s", device.DebugTarget, "reverse", "--remove", node)
	}
	_, err := command.CombinedOutput()
	return err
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
	restore := n.capture.macProxyStarted
	n.capture.endpoints = map[string]*captureEndpoint{}
	n.capture.devices = map[string]*captureDevice{}
	n.capture.macProxyStarted = false
	n.capture.mu.Unlock()
	var result error
	for _, ep := range endpoints {
		result = errors.Join(result, ep.close())
	}
	ctx := context.Background()
	for _, device := range devices {
		if n.proxyProvider(device.Device.Platform) != nil {
			if device.SystemSet && device.Device.Platform == "android" {
				result = errors.Join(result, n.clearDeviceProxy(ctx, device.Device))
			}
			if device.Reverse {
				if device.Device.Platform == "harmony" {
					result = errors.Join(result, n.clearDeviceProxy(ctx, device.Device))
				} else {
					result = errors.Join(result, removeDeviceReverse(ctx, device.Device, device.Port))
				}
			}
		} else {
			if device.SystemSet && device.Device.Platform == "android" {
				result = errors.Join(result, clearAndroidProxy(ctx, device.Device))
			}
			if device.Reverse {
				result = errors.Join(result, removeDeviceReverse(ctx, device.Device, device.Port))
			}
		}
	}
	if restore {
		result = errors.Join(result, RestoreMacSystemProxy(ctx, n.DB.Root))
	}
	return result
}
