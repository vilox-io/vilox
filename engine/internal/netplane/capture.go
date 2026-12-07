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

	"dev.vilox/engine/internal/contracts"
	"google.golang.org/protobuf/proto"
)

type capturePlane struct {
	mu              sync.Mutex
	proxyMu         sync.Mutex
	workspaceID     string
	workspaceRoot   string
	hosts           []string
	devices         map[string]*captureDevice
	endpoints       map[string]*captureEndpoint
	deviceMocks     map[string][]Rule
	mockAttempts    map[string]string
	mockStates      map[string]*mockSequenceState
	sceneRules      []Rule
	sceneWorkspace  string
	environment     *networkEnvironment
	macProxyStarted bool
}

type mockSequenceState struct {
	step      int
	remaining int64
}

type captureDevice struct {
	Device    contracts.Device
	Address   string
	Key       string
	Port      int
	Reverse   bool
	SystemSet bool
	Active    bool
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
	conns     map[net.Conn]struct{}
	closed    bool
	devices   map[string]bool
	flows     []*Flow
	byID      map[string]*Flow
	seq       int64
}

func (ep *captureEndpoint) trackConn(conn net.Conn) bool {
	ep.mu.Lock()
	defer ep.mu.Unlock()
	if ep.closed {
		return false
	}
	ep.conns[conn] = struct{}{}
	return true
}

func (ep *captureEndpoint) forgetConn(conn net.Conn) {
	ep.mu.Lock()
	delete(ep.conns, conn)
	ep.mu.Unlock()
}

func (ep *captureEndpoint) close() error {
	ep.mu.Lock()
	ep.closed = true
	conns := make([]net.Conn, 0, len(ep.conns))
	for conn := range ep.conns {
		conns = append(conns, conn)
	}
	ep.conns = map[net.Conn]struct{}{}
	ep.mu.Unlock()
	result := ep.listener.Close()
	for _, conn := range conns {
		result = errors.Join(result, conn.Close())
	}
	return result
}

func newCapturePlane() *capturePlane {
	return &capturePlane{
		devices:      map[string]*captureDevice{},
		endpoints:    map[string]*captureEndpoint{},
		deviceMocks:  map[string][]Rule{},
		mockAttempts: map[string]string{},
		mockStates:   map[string]*mockSequenceState{},
	}
}

// SetWorkspace records the workspace whose mocks and capture hosts are active.
func (n *Netplane) SetWorkspace(ctx context.Context, workspace string) error {
	if n == nil || n.capture == nil || workspace == "" {
		return nil
	}
	var w contracts.Workspace
	if _, err := n.DB.GetInWorkspace(ctx, "workspace", workspace, workspace, &w); err != nil {
		return err
	}
	var environment *networkEnvironment
	if w.NetworkEnvironment != nil {
		compiled, err := compileNetworkEnvironment(*w.NetworkEnvironment)
		if err != nil {
			return err
		}
		environment = compiled
	}
	n.capture.mu.Lock()
	n.capture.workspaceID = workspace
	n.capture.workspaceRoot = w.Root
	n.capture.hosts = append([]string(nil), w.CaptureHosts...)
	n.capture.environment = environment
	n.capture.mu.Unlock()
	return nil
}

// EnsureDevice opens the device's fixed proxy port and routes the device to it.
// Android uses a global setting, HarmonyOS simulator a reverse route, iOS
// simulator the Mac system proxy; physical devices use the LAN address.
func (n *Netplane) EnsureDevice(ctx context.Context, device contracts.Device) (string, error) {
	if n == nil || n.capture == nil {
		return "", errors.New("NETPLANE_UNAVAILABLE")
	}
	if err := n.ensureCaptureWorkspace(ctx); err != nil {
		return "", err
	}
	ca, err := HostCA(n.DB)
	if err != nil {
		return "", err
	}
	if err := n.ensureSceneLoaded(); err != nil {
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

	n.capture.mu.Lock()
	ep := n.capture.endpoints[key]
	if ep == nil {
		listener, listenErr := net.Listen("tcp", net.JoinHostPort(listenHost, strconv.Itoa(port)))
		if listenErr != nil {
			n.capture.mu.Unlock()
			return "", listenErr
		}
		ep = &captureEndpoint{
			proxy: proxy, port: port, ca: ca, listener: listener,
			workspace: n.capture.workspaceID,
			conns:     map[net.Conn]struct{}{},
			devices:   map[string]bool{}, byID: map[string]*Flow{},
		}
		n.capture.endpoints[key] = ep
		go func() {
			for {
				conn, acceptErr := listener.Accept()
				if acceptErr != nil {
					return
				}
				if !ep.trackConn(conn) {
					_ = conn.Close()
					continue
				}
				go n.serveCaptureConn(ep, conn)
			}
		}()
	}
	ep.workspace = n.capture.workspaceID
	ep.devices[device.DeviceID] = true
	n.capture.devices[device.DeviceID] = &captureDevice{Device: device, Address: proxy, Key: key, Port: port, Active: true}
	workspace := n.capture.workspaceID
	n.capture.mu.Unlock()

	if err := n.ensureMockWatcher(ctx, workspace); err != nil {
		return "", err
	}

	if iosSimulator {
		if err := n.enableMacSystemProxy(ctx, device.DeviceID, port); err != nil {
			return "", err
		}
	}
	if device.Platform == "android" {
		if err := n.setDeviceProxy(ctx, device, proxy); err != nil {
			return "", err
		}
		n.capture.mu.Lock()
		n.capture.devices[device.DeviceID].SystemSet = true
		n.capture.mu.Unlock()
	}
	if device.Platform == "harmony" && device.Kind == "simulator" {
		if err := n.setDeviceProxy(ctx, device, proxy); err != nil {
			return "", err
		}
		n.capture.mu.Lock()
		n.capture.devices[device.DeviceID].Reverse = true
		n.capture.mu.Unlock()
	} else if device.Kind == "simulator" && device.Platform == "android" {
		if err := addDeviceReverse(ctx, device, port); err != nil {
			return "", err
		}
		n.capture.mu.Lock()
		n.capture.devices[device.DeviceID].Reverse = true
		n.capture.mu.Unlock()
	}
	return proxy, nil
}

// enableMacSystemProxy owns the Mac-wide proxy as one capture resource. The
// proxy lock serializes independent capture starts, and capture.mu makes the
// ownership decision atomic with the active-device set, so a second simulator
// never rewrites the snapshot the first owner took.
func (n *Netplane) enableMacSystemProxy(ctx context.Context, deviceID string, port int) error {
	n.capture.proxyMu.Lock()
	defer n.capture.proxyMu.Unlock()
	n.capture.mu.Lock()
	started := n.capture.macProxyStarted
	n.capture.mu.Unlock()
	if !started {
		if err := EnableMacSystemProxy(ctx, n.DB.Root, port); err != nil {
			return err
		}
		n.capture.mu.Lock()
		n.capture.macProxyStarted = true
	}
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

func (n *Netplane) ensureSceneLoaded() error {
	n.capture.mu.Lock()
	loaded := n.capture.workspaceID != "" && n.capture.sceneWorkspace == n.capture.workspaceID
	n.capture.mu.Unlock()
	if loaded {
		return nil
	}
	return n.reloadScene()
}

func (n *Netplane) ensureCaptureWorkspace(ctx context.Context) error {
	n.capture.mu.Lock()
	workspace := n.capture.workspaceID
	n.capture.mu.Unlock()
	if workspace != "" {
		return nil
	}
	rows, err := n.DB.List(ctx, "workspace", "")
	if err != nil {
		return err
	}
	if len(rows) != 1 {
		return errors.New("CAPTURE_WORKSPACE_UNAVAILABLE")
	}
	var w contracts.Workspace
	if err := contracts.DecodeJSON(rows[0], &w); err != nil {
		return err
	}
	return n.SetWorkspace(ctx, w.WorkspaceID)
}

// StopDevice releases the active proxy settings for one device and closes the
// listener when no device still uses it.
func (n *Netplane) StopDevice(ctx context.Context, deviceID string) error {
	if n == nil || n.capture == nil {
		return nil
	}
	n.capture.proxyMu.Lock()
	defer n.capture.proxyMu.Unlock()
	n.capture.mu.Lock()
	device := n.capture.devices[deviceID]
	if device == nil {
		n.capture.mu.Unlock()
		return nil
	}
	device.Active = false
	systemSet := device.SystemSet
	reverse := device.Reverse
	device.SystemSet = false
	device.Reverse = false
	remaining := false
	var ep *captureEndpoint
	for _, current := range n.capture.devices {
		if current.Active && current.Key == device.Key {
			remaining = true
			break
		}
	}
	ep = n.capture.endpoints[device.Key]
	if ep != nil {
		delete(ep.devices, deviceID)
	}
	if !remaining {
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
	if ep != nil && !remaining {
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
	if device.Platform == "android" {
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
	case device.Platform == "android":
		return "抓包命令自动设置 Android 系统代理"
	default:
		return ""
	}
}

func (n *Netplane) SetAttemptMocks(deviceID, attemptID string, rules []Rule) {
	if n == nil || n.capture == nil {
		return
	}
	n.capture.mu.Lock()
	if n.capture.mockAttempts[deviceID] != attemptID {
		for key := range n.capture.mockStates {
			if strings.HasPrefix(key, deviceID+"\x00") {
				delete(n.capture.mockStates, key)
			}
		}
		n.capture.mockAttempts[deviceID] = attemptID
	}
	n.capture.deviceMocks[deviceID] = append([]Rule(nil), rules...)
	n.capture.mu.Unlock()
}

func (n *Netplane) ClearDeviceMocks(deviceID string) {
	if n == nil || n.capture == nil {
		return
	}
	n.capture.mu.Lock()
	delete(n.capture.deviceMocks, deviceID)
	delete(n.capture.mockAttempts, deviceID)
	for key := range n.capture.mockStates {
		if strings.HasPrefix(key, deviceID+"\x00") {
			delete(n.capture.mockStates, key)
		}
	}
	n.capture.mu.Unlock()
}

// ReloadScene recompiles the selected mock scene and applies it to every port.
func (n *Netplane) ReloadScene() error {
	if n == nil || n.capture == nil {
		return nil
	}
	n.capture.mu.Lock()
	hasPorts := len(n.capture.endpoints) != 0
	if !hasPorts {
		n.capture.sceneWorkspace = ""
	}
	n.capture.mu.Unlock()
	if !hasPorts {
		return nil
	}
	return n.reloadScene()
}

func (n *Netplane) reloadScene() error {
	if err := n.ensureCaptureWorkspace(context.Background()); err != nil {
		return err
	}
	n.capture.mu.Lock()
	workspace := n.capture.workspaceID
	root := n.capture.workspaceRoot
	n.capture.mu.Unlock()
	rules, err := CompileScene(root)
	if err == nil {
		n.capture.mu.Lock()
		n.capture.sceneRules = rules
		n.capture.sceneWorkspace = workspace
		n.capture.mu.Unlock()
	}
	return err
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

func (n *Netplane) matchCaptureRule(ctx context.Context, deviceID string, r *http.Request, requestBody []byte, truncated bool, requestBodySHA256 string) (*Rule, error) {
	n.capture.mu.Lock()
	deviceRules := append([]Rule{}, n.capture.deviceMocks[deviceID]...)
	sceneRules := append([]Rule{}, n.capture.sceneRules...)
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

func (n *Netplane) mockRuleBody(ctx context.Context, rule Rule) ([]byte, error) {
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
			descriptor, _ = n.Descriptors.DescriptorForMessage(ctx, rule.MessageType)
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
		descriptor, _ = n.Descriptors.DescriptorForMessage(context.Background(), rule.MessageType)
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
	message, err := schemas.patchMessage(rule.MessageType, body, rule.Patches)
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
