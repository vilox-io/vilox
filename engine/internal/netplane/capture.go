package netplane

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/flowdecode"
	"dev.vilox/engine/internal/store"
	"golang.org/x/net/http2"
	"google.golang.org/protobuf/proto"
)

const (
	captureFlowLimit = 5000
	captureBodyLimit = 1 << 20
)

type FlowSummary struct {
	FlowID          string `json:"flowId"`
	DeviceID        string `json:"deviceId,omitempty"`
	SourceLevel     string `json:"sourceLevel"`
	Seq             int64  `json:"seq"`
	Method          string `json:"method"`
	URL             string `json:"url"`
	Status          int64  `json:"status,omitempty"`
	At              string `json:"at"`
	DurationMs      int64  `json:"durationMs,omitempty"`
	Truncated       bool   `json:"truncated,omitempty"`
	Incomplete      bool   `json:"incomplete,omitempty"`
	SizeBytes       int64  `json:"sizeBytes,omitempty"`
	URLPreview      string `json:"urlPreview"`
	URLTruncated    bool   `json:"urlTruncated"`
	MethodPreview   string `json:"methodPreview"`
	MethodTruncated bool   `json:"methodTruncated"`
	RuleIDPreview   string `json:"ruleIdPreview"`
	RuleIDTruncated bool   `json:"ruleIdTruncated"`
	Mock            bool   `json:"mock,omitempty"`
	Patched         bool   `json:"patched,omitempty"`
	Error           string `json:"error,omitempty"`
}

type Flow struct {
	FlowID               string            `json:"flowId"`
	Seq                  int64             `json:"seq"`
	DeviceID             string            `json:"deviceId,omitempty"`
	SourceLevel          string            `json:"sourceLevel"`
	Method               string            `json:"method"`
	URL                  string            `json:"url"`
	Status               int64             `json:"status,omitempty"`
	Protocol             string            `json:"protocol,omitempty"`
	At                   string            `json:"at"`
	DurationMs           int64             `json:"durationMs,omitempty"`
	RequestHeaders       map[string]string `json:"requestHeaders,omitempty"`
	ResponseHeaders      map[string]string `json:"responseHeaders,omitempty"`
	ResponseTrailers     map[string]string `json:"responseTrailers,omitempty"`
	RequestBody          string            `json:"requestBody,omitempty"`
	RequestBodyBase64    bool              `json:"requestBodyBase64,omitempty"`
	RequestBodySHA256    string            `json:"-"`
	ResponseBody         string            `json:"responseBody,omitempty"`
	ResponseBodyBase64   bool              `json:"responseBodyBase64,omitempty"`
	RequestDecoded       bool              `json:"requestDecoded,omitempty"`
	ResponseDecoded      bool              `json:"responseDecoded,omitempty"`
	OriginalResponseBody string            `json:"originalResponseBody,omitempty"`
	Truncated            bool              `json:"truncated,omitempty"`
	Incomplete           bool              `json:"incomplete,omitempty"`
	Mock                 bool              `json:"mock,omitempty"`
	Patched              bool              `json:"patched,omitempty"`
	RuleID               string            `json:"ruleId,omitempty"`
	Grpc                 bool              `json:"grpc,omitempty"`
	Error                string            `json:"error,omitempty"`
	DecodeError          string            `json:"decodeError,omitempty"`
}

type capturePlane struct {
	mu              sync.Mutex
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
	server    *http.Server
	workspace string
	mu        sync.RWMutex
	devices   map[string]bool
	flows     []*Flow
	byID      map[string]*Flow
	seq       int64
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
			devices:   map[string]bool{}, byID: map[string]*Flow{},
		}
		ep.server = &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n.serveCapture(ep, w, r)
		})}
		n.capture.endpoints[key] = ep
		go func() {
			_ = ep.server.Serve(listener)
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
		n.capture.mu.Lock()
		if !n.capture.macProxyStarted {
			n.capture.mu.Unlock()
			if err := EnableMacSystemProxy(ctx, n.DB.Root, port); err != nil {
				return "", err
			}
			n.capture.mu.Lock()
			n.capture.macProxyStarted = true
		}
		n.capture.devices[device.DeviceID].SystemSet = true
		n.capture.mu.Unlock()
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
	if ep != nil {
		result = errors.Join(result, ep.server.Close())
	}
	if n.proxyProvider(device.Device.Platform) != nil {
		if systemSet && device.Device.Platform == "android" {
			result = errors.Join(result, n.clearDeviceProxy(ctx, device.Device))
		}
		if reverse {
			result = errors.Join(result, n.clearDeviceProxy(ctx, device.Device))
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
		Hint:    deviceProxyHint(device, address, port),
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

func deviceProxyHint(device contracts.Device, address string, _ int) string {
	switch {
	case device.Platform == "harmony":
		return "在 WLAN 代理里填 " + address
	case device.Platform == "ios" && device.Kind == "physical":
		return "在 Wi-Fi 代理里填 " + address
	case device.Platform == "ios":
		return "抓包期间使用 Mac 系统代理，结束后恢复"
	case device.Platform == "android":
		return "抓包命令自动设置 Android 系统代理"
	default:
		return ""
	}
}

func (n *Netplane) SetDeviceMocks(deviceID string, rules []Rule) {
	n.SetAttemptMocks(deviceID, "", rules)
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

func (n *Netplane) FlowsSince(deviceID string, seq int64) []FlowSummary {
	if n == nil || n.capture == nil {
		return []FlowSummary{}
	}
	return n.captureFlows(deviceID, "", seq)
}

func (n *Netplane) CaptureFlows(deviceID, query string, seq int64) []FlowSummary {
	if n == nil || n.capture == nil {
		return []FlowSummary{}
	}
	return n.captureFlows(deviceID, query, seq)
}

func (n *Netplane) captureFlows(deviceID, query string, seq int64) []FlowSummary {
	n.capture.mu.Lock()
	addresses := map[string]bool{}
	if deviceID == "" {
		for address := range n.capture.endpoints {
			addresses[address] = true
		}
	} else if device := n.capture.devices[deviceID]; device != nil {
		addresses[device.Key] = true
	}
	endpoints := make([]*captureEndpoint, 0, len(addresses))
	for address := range addresses {
		if ep := n.capture.endpoints[address]; ep != nil {
			endpoints = append(endpoints, ep)
		}
	}
	n.capture.mu.Unlock()
	result := []FlowSummary{}
	needle := strings.ToLower(query)
	for _, ep := range endpoints {
		ep.mu.RLock()
		for _, flow := range ep.flows {
			if flow.Seq <= seq {
				continue
			}
			if needle != "" && !strings.Contains(strings.ToLower(flow.URL), needle) &&
				!strings.Contains(strings.ToLower(flow.RequestBody), needle) &&
				!strings.Contains(strings.ToLower(flow.ResponseBody), needle) {
				continue
			}
			result = append(result, summarizeFlow(flow))
		}
		ep.mu.RUnlock()
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Seq < result[j].Seq })
	return result
}

func (n *Netplane) Flow(id string) (Flow, error) {
	if n == nil || n.capture == nil {
		return Flow{}, errors.New("NOT_FOUND")
	}
	n.capture.mu.Lock()
	endpoints := make([]*captureEndpoint, 0, len(n.capture.endpoints))
	for _, ep := range n.capture.endpoints {
		endpoints = append(endpoints, ep)
	}
	n.capture.mu.Unlock()
	for _, ep := range endpoints {
		ep.mu.RLock()
		flow := ep.byID[id]
		if flow != nil {
			copy := *flow
			ep.mu.RUnlock()
			n.decodeCapturedFlow(&copy, ep.workspace)
			return copy, nil
		}
		ep.mu.RUnlock()
	}
	return Flow{}, errors.New("NOT_FOUND")
}

func (n *Netplane) decodeCapturedFlow(flow *Flow, workspace string) {
	if n.Descriptor == nil || flow == nil || !grpcMediaType(flow.ResponseHeaders["Content-Type"]) && !grpcMediaType(flow.RequestHeaders["Content-Type"]) {
		return
	}
	appCommit := ""
	if n.AppCommit != nil {
		appCommit = n.AppCommit(flow.DeviceID)
	}
	descriptor, err := n.captureDescriptor(context.Background(), workspace, appCommit)
	if err != nil {
		flow.DecodeError = err.Error()
		return
	}
	if descriptor == "" {
		return
	}
	path := flow.URL
	if parsed, parseErr := url.Parse(flow.URL); parseErr == nil {
		path = parsed.Path
	}
	if body, ok := flowBody(flow.RequestBody, flow.RequestBodyBase64); ok {
		if messages, decodeErr := flowdecode.DecodeGRPCRequest(descriptor, path, body, flow.RequestHeaders["Grpc-Encoding"]); decodeErr == nil {
			flow.RequestBody, flow.RequestBodyBase64, flow.RequestDecoded = encodeMessages(messages), false, true
		}
	}
	if body, ok := flowBody(flow.ResponseBody, flow.ResponseBodyBase64); ok {
		if messages, decodeErr := flowdecode.DecodeGRPC(descriptor, path, body, flow.ResponseHeaders["Grpc-Encoding"]); decodeErr == nil {
			flow.ResponseBody, flow.ResponseBodyBase64, flow.ResponseDecoded = encodeMessages(messages), false, true
		}
	}
}

func (n *Netplane) captureDescriptor(ctx context.Context, workspace, appCommit string) (string, error) {
	path, err := n.Descriptor(ctx, workspace, appCommit)
	if err != nil || path == "" {
		return "", err
	}
	n.descriptorMu.Lock()
	descriptor := n.descriptorCache[path]
	n.descriptorMu.Unlock()
	if descriptor != "" {
		return descriptor, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	descriptor = base64.StdEncoding.EncodeToString(raw)
	n.descriptorMu.Lock()
	n.descriptorCache[path] = descriptor
	n.descriptorMu.Unlock()
	return descriptor, nil
}

func flowBody(body string, encoded bool) ([]byte, bool) {
	if body == "" {
		return nil, false
	}
	if encoded {
		raw, err := base64.StdEncoding.DecodeString(body)
		return raw, err == nil
	}
	return []byte(body), true
}

func encodeMessages(messages []json.RawMessage) string {
	raw, _ := json.Marshal(messages)
	return string(raw)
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
	result := map[string]any{
		"file": path,
		"pem":  string(ca.PEM), "hash": fmt.Sprintf("%x", sha256.Sum256(ca.Cert.Raw)), "trustNotVerified": true,
	}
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

func (n *Netplane) serveCapture(ep *captureEndpoint, w http.ResponseWriter, r *http.Request) {
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
	}
	if r.Method != http.MethodConnect {
		if r.URL.Scheme == "" {
			r.URL.Scheme = "http"
		}
		if r.URL.Host == "" {
			r.URL.Host = r.Host
		}
		if !n.captureHost(ep, host) {
			n.forwardUncaptured(w, r, "http")
			return
		}
		n.forwardCapture(w, r, "http", ep)
		return
	}
	n.connectCapture(ep, w, r, host)
}

func (n *Netplane) connectCapture(ep *captureEndpoint, w http.ResponseWriter, r *http.Request, host string) {
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "CONNECT unavailable", http.StatusInternalServerError)
		return
	}
	raw, rw, err := hijacker.Hijack()
	if err != nil {
		return
	}
	defer raw.Close()
	if _, err := rw.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	if err := rw.Flush(); err != nil {
		return
	}
	if !n.captureHost(ep, host) {
		_ = passthrough(r.Context(), &bufferedConn{Conn: raw, reader: rw.Reader}, r.Host)
		return
	}
	first, err := rw.Reader.Peek(1)
	if err != nil {
		return
	}
	if first[0] != 0x16 {
		handler := http.HandlerFunc(func(out http.ResponseWriter, in *http.Request) {
			in.URL.Scheme = "http"
			in.URL.Host = r.Host
			n.forwardCapture(out, in, "http", ep)
		})
		serveOneConn(&bufferedConn{Conn: raw, reader: rw.Reader}, handler)
		return
	}
	if ep == nil || ep.ca == nil {
		return
	}
	leaf, err := ep.ca.Leaf(host)
	if err != nil {
		return
	}
	tunnel := tls.Server(&bufferedConn{Conn: raw, reader: rw.Reader}, &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{*leaf},
		NextProtos:   []string{"h2", "http/1.1"},
	})
	if err := tunnel.HandshakeContext(r.Context()); err != nil {
		return
	}
	handler := http.HandlerFunc(func(out http.ResponseWriter, in *http.Request) {
		in.URL.Scheme = "https"
		in.URL.Host = r.Host
		n.forwardCapture(out, in, "https", ep)
	})
	if tunnel.ConnectionState().NegotiatedProtocol == "h2" {
		var server http2.Server
		server.ServeConn(tunnel, &http2.ServeConnOpts{Handler: handler})
		return
	}
	serveOneConn(tunnel, handler)
}

func (n *Netplane) forwardUncaptured(w http.ResponseWriter, r *http.Request, scheme string) {
	if webSocketUpgrade(r) {
		n.tunnelWebSocket(w, r, scheme, nil, nil, time.Now(), nil, n.captureEnvironment())
		return
	}
	outgoing := r.Clone(r.Context())
	outgoing.RequestURI = ""
	if outgoing.URL.Scheme == "" {
		outgoing.URL.Scheme = scheme
	}
	if outgoing.URL.Host == "" {
		outgoing.URL.Host = r.Host
	}
	outgoing.Host = outgoing.URL.Host
	removeRequestHop(outgoing.Header, r.Header)
	tlsConfig, err := upstreamTLSClientConfig(n.captureEnvironment())
	if err != nil {
		http.Error(w, "upstream TLS trust unavailable", http.StatusBadGateway)
		return
	}
	transport := &http.Transport{
		Proxy: func(req *http.Request) (*url.URL, error) {
			if systemProxyBypassed(req.URL.Hostname()) {
				return nil, nil
			}
			return currentSystemProxy(req.Context()).forRequest(req)
		},
		ForceAttemptHTTP2: true,
		TLSClientConfig:   tlsConfig,
	}
	response, err := transport.RoundTrip(outgoing)
	if err != nil {
		panic(http.ErrAbortHandler)
	}
	defer response.Body.Close()
	headers := response.Header.Clone()
	removeHop(headers)
	for name, values := range headers {
		for _, value := range values {
			w.Header().Add(name, value)
		}
	}
	w.WriteHeader(response.StatusCode)
	_, _ = io.Copy(w, response.Body)
}

func serveOneConn(conn net.Conn, handler http.Handler) {
	done := make(chan struct{})
	listener := &oneListener{conn: conn, done: done}
	server := &http.Server{Handler: handler}
	_ = server.Serve(listener)
}

func (n *Netplane) captureHost(ep *captureEndpoint, host string) bool {
	n.capture.mu.Lock()
	hosts := append([]string(nil), n.capture.hosts...)
	environment := n.capture.environment
	n.capture.mu.Unlock()
	if ep.port == MacProxyPort {
		patterns := hosts
		if environment != nil {
			for name := range environment.hosts {
				patterns = append(patterns, name)
			}
		}
		return captureHostMatches(host, patterns)
	}
	if len(hosts) == 0 {
		return true
	}
	return captureHostMatches(host, hosts)
}

func captureHostMatches(host string, patterns []string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, allowed := range patterns {
		allowed = strings.ToLower(strings.TrimSuffix(allowed, "."))
		if allowed == host {
			return true
		}
		if strings.HasPrefix(allowed, "*.") && strings.HasSuffix(host, allowed[1:]) {
			return true
		}
	}
	return false
}

func (n *Netplane) captureEnvironment() *networkEnvironment {
	n.capture.mu.Lock()
	defer n.capture.mu.Unlock()
	return n.capture.environment
}

func (n *Netplane) forwardCapture(w http.ResponseWriter, r *http.Request, scheme string, ep *captureEndpoint) {
	if ep == nil {
		http.Error(w, "capture endpoint unavailable", http.StatusBadGateway)
		return
	}
	started := time.Now()
	flow := &Flow{
		FlowID:      store.ID("flow"),
		Method:      r.Method,
		URL:         absoluteURL(r, scheme),
		Protocol:    r.Proto,
		SourceLevel: "L3",
		At:          store.Now(),
	}
	if scheme == "http" {
		flow.SourceLevel = "L2"
	}
	flow.Grpc = grpcMediaType(r.Header.Get("Content-Type"))
	ep.mu.Lock()
	ep.seq++
	flow.Seq = ep.seq
	if len(ep.devices) == 1 {
		for deviceID := range ep.devices {
			flow.DeviceID = deviceID
		}
	}
	ep.mu.Unlock()
	n.publishFlowEvent(ep, flow, "open")
	flow.RequestHeaders = headerMap(r.Header)
	requestBody, replay, truncated, err := captureRequestBody(r)
	if err != nil {
		http.Error(w, "request body unavailable", http.StatusBadGateway)
		n.finishFlow(ep, flow, started, "REQUEST_BODY_UNAVAILABLE")
		return
	}
	r.Body = replay
	flow.Truncated = truncated
	if !truncated {
		flow.RequestBodySHA256 = fmt.Sprintf("%x", sha256.Sum256(requestBody))
	}
	decodedRequest := decodeCapturedBody(requestBody, r.Header.Get("Content-Encoding"))
	flow.RequestBody, flow.RequestBodyBase64 = bodyText(decodedRequest)

	matchContext, cancelMatch := context.WithTimeout(r.Context(), 30*time.Second)
	rule, matchErr := n.matchCaptureRule(matchContext, flow.DeviceID, r, requestBody, truncated, flow.RequestBodySHA256)
	cancelMatch()
	if matchErr != nil {
		flow.Error = "request_match_unavailable"
		http.Error(w, "request match unavailable", http.StatusBadGateway)
		n.finishFlow(ep, flow, started, "")
		return
	}
	if rule != nil && rule.Action == "mock" && rule.State != nil {
		var exhausted string
		rule, exhausted = n.advanceMockSequence(flow.DeviceID, *rule)
		switch exhausted {
		case "passThrough":
			rule = nil
		case "failClosed":
			flow.RuleID = rule.ID
			flow.Mock = true
			flow.Error = "mock_sequence_exhausted"
			http.Error(w, "mock sequence exhausted", http.StatusBadGateway)
			n.finishFlow(ep, flow, started, "")
			return
		}
	}
	if rule != nil {
		flow.RuleID = rule.ID
		n.recordMockHit(ep.workspace, rule.ID)
		switch rule.Action {
		case "error":
			flow.Error = "injected_error"
			http.Error(w, "injected network error", http.StatusBadGateway)
			n.finishFlow(ep, flow, started, "")
			return
		case "disconnect":
			flow.Error = "injected_disconnect"
			flow.Incomplete = true
			n.finishFlow(ep, flow, started, "")
			panic(http.ErrAbortHandler)
		case "mock":
			flow.Mock = true
			flow.Status = rule.Status
			_, _ = io.Copy(io.Discard, r.Body)
			if rule.DelayMs > 0 {
				timer := time.NewTimer(time.Duration(rule.DelayMs) * time.Millisecond)
				select {
				case <-timer.C:
				case <-r.Context().Done():
					timer.Stop()
					flow.Error = "request_cancelled"
					n.finishFlow(ep, flow, started, "")
					return
				}
			}
			flow.ResponseHeaders = flattenHeader(rule.Headers)
			for name, values := range rule.Headers {
				for _, value := range values {
					w.Header().Add(name, value)
				}
			}
			body, err := n.mockRuleBody(r.Context(), *rule)
			if err != nil {
				flow.Error = "mock_body_unavailable"
				http.Error(w, "mock body unavailable", http.StatusBadGateway)
				n.finishFlow(ep, flow, started, "")
				return
			}
			w.Header().Del("Content-Length")
			if !rule.Grpc {
				w.Header().Set("Content-Length", strconv.Itoa(len(body)))
			}
			if rule.Grpc && rule.GrpcTrailersOnly != nil && !*rule.GrpcTrailersOnly {
				for name := range rule.Trailers {
					w.Header().Add("Trailer", name)
				}
			}
			if rule.Grpc && rule.GrpcTrailersOnly != nil && *rule.GrpcTrailersOnly {
				for name, values := range rule.Trailers {
					w.Header()[http.CanonicalHeaderKey(name)] = append([]string{}, values...)
				}
			}
			if rule.Status != 0 {
				w.WriteHeader(int(rule.Status))
			}
			_, _ = w.Write(body)
			if rule.Grpc {
				flow.ResponseTrailers = flattenHeader(rule.Trailers)
				if rule.GrpcTrailersOnly == nil || !*rule.GrpcTrailersOnly {
					for name, values := range rule.Trailers {
						w.Header()[http.TrailerPrefix+name] = append([]string{}, values...)
					}
				}
			}
			stored := body
			if len(stored) > captureBodyLimit {
				stored = stored[:captureBodyLimit]
				flow.Truncated = true
			}
			flow.ResponseBody, flow.ResponseBodyBase64 = bodyText(stored)
			n.finishFlow(ep, flow, started, "")
			return
		}
	}

	outgoing := r.Clone(r.Context())
	outgoing.Body = r.Body
	outgoing.RequestURI = ""
	if outgoing.URL.Scheme == "" {
		outgoing.URL.Scheme = scheme
	}
	if outgoing.URL.Host == "" {
		outgoing.URL.Host = r.Host
	}
	outgoing.Host = outgoing.URL.Host
	removeRequestHop(outgoing.Header, r.Header)
	environment := n.captureEnvironment()
	if environment != nil {
		environment.applyHeaders(outgoing.Header)
	}
	if rule != nil && (rule.Action == "requestHeaders" || len(rule.RequestHeaderOverrides) != 0) {
		for name, values := range rule.RequestHeaderOverrides {
			outgoing.Header.Del(name)
			for _, value := range values {
				outgoing.Header.Add(name, value)
			}
		}
	}
	if rule != nil && rule.Direction == "request" {
		var patched []byte
		var patchErr error
		if rule.Action == "jsonPatch" && !jsonMediaType(r.Header.Get("Content-Type")) {
			patchErr = errors.New("JSON_CONTENT_TYPE_REQUIRED")
		} else {
			patched, patchErr = n.applyCapturePatch(ep.workspace, rule, decodedRequest, r.Header.Get("Grpc-Encoding"))
		}
		if patchErr == nil {
			outgoing.Body = io.NopCloser(bytes.NewReader(patched))
			outgoing.ContentLength = int64(len(patched))
			outgoing.Header.Del("Content-Encoding")
			outgoing.Header.Set("Content-Length", strconv.Itoa(len(patched)))
			flow.RequestBody, flow.RequestBodyBase64 = bodyText(patched)
			flow.Patched = true
		} else if rule.OnError != "passThrough" {
			flow.Incomplete = true
			flow.Error = "request_rewrite_not_applied"
			http.Error(w, "request rewrite failed", http.StatusBadGateway)
			n.finishFlow(ep, flow, started, "")
			return
		}
	}
	if webSocketUpgrade(r) {
		n.tunnelWebSocket(w, r, scheme, ep, flow, started, rule, environment)
		return
	}
	tlsConfig, err := upstreamTLSClientConfig(environment)
	if err != nil {
		flow.Error = "upstream_tls_config_error"
		http.Error(w, "upstream TLS trust unavailable", http.StatusBadGateway)
		n.finishFlow(ep, flow, started, "")
		return
	}
	transport := &http.Transport{
		Proxy: func(req *http.Request) (*url.URL, error) {
			if systemProxyBypassed(req.URL.Hostname()) {
				return nil, nil
			}
			return currentSystemProxy(req.Context()).forRequest(req)
		},
		ForceAttemptHTTP2: true,
		TLSClientConfig:   tlsConfig,
	}
	if environment != nil {
		originalHost := outgoing.URL.Hostname()
		if target, ok := environment.hosts[strings.ToLower(originalHost)]; ok {
			originalAuthority := outgoing.URL.Host
			port := outgoing.URL.Port()
			if port == "" {
				port = "443"
				if scheme == "http" {
					port = "80"
				}
			}
			outgoing.URL.Host = net.JoinHostPort(target.String(), port)
			outgoing.Host = originalAuthority
			transport.TLSClientConfig.ServerName = originalHost
		}
	}
	response, err := transport.RoundTrip(outgoing)
	if err != nil {
		flow.Error = "upstream_error"
		n.finishFlow(ep, flow, started, "")
		panic(http.ErrAbortHandler)
	}
	defer response.Body.Close()
	flow.Status = int64(response.StatusCode)
	flow.ResponseHeaders = headerMap(response.Header)
	flow.Grpc = flow.Grpc || grpcMediaType(response.Header.Get("Content-Type"))
	headers := response.Header.Clone()
	removeHop(headers)
	for name, values := range headers {
		for _, value := range values {
			w.Header().Add(name, value)
		}
	}
	for name := range response.Trailer {
		w.Header().Add("Trailer", name)
	}
	responsePatch := rule != nil && (len(rule.JsonPatches) > 0 || rule.Action == "patch") && rule.Direction != "request"
	if responsePatch {
		raw, readErr := io.ReadAll(io.LimitReader(response.Body, captureBodyLimit+1))
		if readErr != nil {
			flow.Incomplete = true
			flow.Error = "response_incomplete"
		}
		if len(raw) > captureBodyLimit {
			flow.Truncated = true
			w.WriteHeader(response.StatusCode)
			_, _ = w.Write(raw)
			_, _ = io.Copy(w, response.Body)
			flow.ResponseBody, flow.ResponseBodyBase64 = bodyText(decodeCapturedBody(raw[:captureBodyLimit], response.Header.Get("Content-Encoding")))
			flow.ResponseTrailers = headerMap(response.Trailer)
			n.finishFlow(ep, flow, started, "")
			return
		}
		decoded := decodeCapturedBody(raw, response.Header.Get("Content-Encoding"))
		flow.ResponseBody, flow.ResponseBodyBase64 = bodyText(decoded)
		var patched []byte
		var patchErr error
		if rule.Action == "jsonPatch" && !jsonMediaType(response.Header.Get("Content-Type")) {
			patchErr = errors.New("JSON_CONTENT_TYPE_REQUIRED")
		} else {
			patched, patchErr = n.applyCapturePatch(ep.workspace, rule, decoded, response.Header.Get("Grpc-Encoding"))
		}
		if patchErr == nil {
			flow.OriginalResponseBody = flow.ResponseBody
			flow.ResponseBody, flow.ResponseBodyBase64 = bodyText(patched)
			flow.Patched = true
			w.Header().Del("Content-Encoding")
			w.Header().Set("Content-Length", strconv.Itoa(len(patched)))
			w.WriteHeader(response.StatusCode)
			_, _ = w.Write(patched)
		} else {
			if rule.OnError != "passThrough" {
				flow.Incomplete = true
				flow.Error = "response_rewrite_not_applied"
				http.Error(w, "response rewrite failed", http.StatusBadGateway)
				n.finishFlow(ep, flow, started, "")
				return
			}
			w.WriteHeader(response.StatusCode)
			_, _ = w.Write(raw)
		}
		flow.ResponseTrailers = headerMap(response.Trailer)
		n.finishFlow(ep, flow, started, "")
		return
	}
	w.WriteHeader(response.StatusCode)
	writer := io.Writer(w)
	if flusher, ok := w.(http.Flusher); ok && (response.ContentLength < 0 || grpcMediaType(response.Header.Get("Content-Type")) || strings.HasPrefix(strings.ToLower(response.Header.Get("Content-Type")), "text/event-stream")) {
		writer = flushWriter{writer: w, flusher: flusher}
	}
	raw, truncated, err := copyCaptureBody(writer, response.Body)
	if err != nil {
		flow.Incomplete = true
		flow.Error = "response_incomplete"
	}
	decoded := decodeCapturedBody(raw, response.Header.Get("Content-Encoding"))
	if truncated {
		flow.Truncated = true
	}
	flow.ResponseBody, flow.ResponseBodyBase64 = bodyText(decoded)
	for name, values := range response.Trailer {
		w.Header()[http.TrailerPrefix+name] = append([]string{}, values...)
	}
	flow.ResponseTrailers = headerMap(response.Trailer)
	n.finishFlow(ep, flow, started, "")
}

type flushWriter struct {
	writer  io.Writer
	flusher http.Flusher
}

func (w flushWriter) Write(body []byte) (int, error) {
	n, err := w.writer.Write(body)
	w.flusher.Flush()
	return n, err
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

func (n *Netplane) finishFlow(ep *captureEndpoint, flow *Flow, started time.Time, failure string) {
	flow.DurationMs = time.Since(started).Milliseconds()
	if failure != "" {
		flow.Error = failure
	}
	ep.mu.Lock()
	ep.flows = append(ep.flows, flow)
	ep.byID[flow.FlowID] = flow
	for len(ep.flows) > captureFlowLimit {
		delete(ep.byID, ep.flows[0].FlowID)
		ep.flows = ep.flows[1:]
	}
	ep.mu.Unlock()
	lifecycle := "closed"
	if flow.Incomplete {
		lifecycle = "interrupted"
	}
	n.publishFlowEvent(ep, flow, lifecycle)
}

func previewText(value string, limit int) (string, bool) {
	runes := []rune(value)
	if len(runes) <= limit {
		return value, false
	}
	return string(runes[:limit]), true
}

func (n *Netplane) publishFlowEvent(ep *captureEndpoint, flow *Flow, lifecycle string) {
	if err := n.DB.Append(context.Background(), ep.workspace, "capture.flow", flow.FlowID, captureFlowEventSummary(flow, lifecycle)); err != nil {
		slog.Warn("Capture flow event append failed", "workspace", ep.workspace, "flowId", flow.FlowID, "error", err)
	}
}

func captureFlowEventSummary(flow *Flow, lifecycle string) contracts.NetworkFlowSummary {
	urlPreview, urlTruncated := previewText(flow.URL, 2048)
	methodPreview, methodTruncated := previewText(flow.Method, 128)
	ruleIDPreview, ruleIDTruncated := previewText(flow.RuleID, 200)
	return contracts.NetworkFlowSummary{
		FlowID: flow.FlowID, DeviceID: flow.DeviceID,
		Status: flow.Status, SourceLevel: flow.SourceLevel, At: flow.At,
		Protocol: flow.Protocol, Grpc: flow.Grpc, Lifecycle: lifecycle, Incomplete: flow.Incomplete,
		Truncated: flow.Truncated, DurationMs: flow.DurationMs,
		Seq: flow.Seq, Method: flow.Method, URL: flow.URL, RuleID: flow.RuleID,
		Mock: flow.Mock, Patched: flow.Patched, Error: flow.Error,
		SizeBytes:  int64(len(flow.RequestBody) + len(flow.ResponseBody)),
		URLPreview: urlPreview, URLTruncated: urlTruncated,
		MethodPreview: methodPreview, MethodTruncated: methodTruncated,
		RuleIDPreview: ruleIDPreview, RuleIDTruncated: ruleIDTruncated,
	}
}

func summarizeFlow(flow *Flow) FlowSummary {
	return FlowSummary{FlowID: flow.FlowID, Seq: flow.Seq, DeviceID: flow.DeviceID, Method: flow.Method,
		URL: flow.URL, Status: flow.Status, At: flow.At, DurationMs: flow.DurationMs,
		SourceLevel: flow.SourceLevel, Truncated: flow.Truncated, Incomplete: flow.Incomplete,
		SizeBytes:  int64(len(flow.RequestBody) + len(flow.ResponseBody)),
		URLPreview: flow.URL, MethodPreview: flow.Method, RuleIDPreview: flow.RuleID,
		Mock: flow.Mock, Patched: flow.Patched, Error: flow.Error}
}

func absoluteURL(r *http.Request, scheme string) string {
	if r.URL.IsAbs() {
		return r.URL.String()
	}
	host := r.Host
	return scheme + "://" + host + r.URL.RequestURI()
}

func captureRequestBody(r *http.Request) ([]byte, io.ReadCloser, bool, error) {
	if r.Body == nil {
		return nil, http.NoBody, false, nil
	}
	limited := io.LimitReader(r.Body, captureBodyLimit+1)
	prefix, err := io.ReadAll(limited)
	if err != nil {
		return nil, nil, false, err
	}
	truncated := len(prefix) > captureBodyLimit
	raw := prefix
	if truncated {
		raw = raw[:captureBodyLimit]
	}
	replay := io.MultiReader(bytes.NewReader(prefix), r.Body)
	return raw, io.NopCloser(replay), truncated, nil
}

func copyCaptureBody(w io.Writer, body io.Reader) ([]byte, bool, error) {
	var captured bytes.Buffer
	buffer := &limitedBuffer{buffer: &captured, limit: captureBodyLimit}
	_, err := io.Copy(io.MultiWriter(w, buffer), body)
	return captured.Bytes(), buffer.truncated, err
}

type limitedBuffer struct {
	buffer    *bytes.Buffer
	limit     int
	truncated bool
}

func (w *limitedBuffer) Write(body []byte) (int, error) {
	remaining := w.limit - w.buffer.Len()
	if remaining > 0 {
		if len(body) < remaining {
			remaining = len(body)
		}
		_, _ = w.buffer.Write(body[:remaining])
		if remaining < len(body) {
			w.truncated = true
		}
	} else if len(body) != 0 {
		w.truncated = true
	}
	return len(body), nil
}

func decodeCapturedBody(raw []byte, encoding string) []byte {
	decoded, err := DecodeHTTPContent(raw, encoding)
	if err != nil {
		return raw
	}
	if len(decoded) > captureBodyLimit {
		return decoded[:captureBodyLimit]
	}
	return decoded
}

func bodyText(body []byte) (string, bool) {
	if utf8.Valid(body) {
		return string(body), false
	}
	return base64.StdEncoding.EncodeToString(body), true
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

func flattenHeader(headers map[string][]string) map[string]string {
	result := map[string]string{}
	for name, values := range headers {
		result[name] = strings.Join(values, ", ")
	}
	return result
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
		command = exec.CommandContext(ctx, "hdc", "-t", device.DebugTarget, "rport", "rm", node, node)
	} else {
		command = exec.CommandContext(ctx, "adb", "-s", device.DebugTarget, "reverse", "--remove", node)
	}
	_, err := command.CombinedOutput()
	return err
}

func (n *Netplane) closeCapture() error {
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
		result = errors.Join(result, ep.server.Close())
	}
	ctx := context.Background()
	for _, device := range devices {
		if n.proxyProvider(device.Device.Platform) != nil {
			if device.SystemSet && device.Device.Platform == "android" {
				result = errors.Join(result, n.clearDeviceProxy(ctx, device.Device))
			}
			if device.Reverse {
				result = errors.Join(result, n.clearDeviceProxy(ctx, device.Device))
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
