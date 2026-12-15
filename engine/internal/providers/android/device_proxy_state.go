package android

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
)

// deviceProxyState preserves the value that was on the device before capture
// wrote its own proxy. A recorded value also identifies a proxy left behind by
// an Engine that never reached ClearDeviceProxy.
type deviceProxyState struct {
	Original string `json:"original"`
	Written  string `json:"written"`
}

const deviceProxyStateFile = "device_proxy.json"

var deviceProxyStateMu sync.Mutex

func (p *Provider) proxyIdentity(d contracts.Device) (string, error) {
	identity := d.PlatformIdentityRef
	if identity == "" {
		identity = d.DeviceID
	}
	if identity == "" {
		return "", errors.New("ANDROID_PROXY_DEVICE_IDENTITY_REQUIRED")
	}
	return identity, nil
}

func (p *Provider) proxyStatePath() string {
	if p.StateRoot == "" {
		return ""
	}
	return filepath.Join(p.StateRoot, deviceProxyStateFile)
}

// readProxyStatesLocked parses the complete state file while the caller holds
// deviceProxyStateMu. Read-modify-write operations must share this exact
// parse; substituting an empty map after a read or parse failure would erase
// proxy snapshots belonging to other devices.
func readProxyStatesLocked(path string) (map[string]deviceProxyState, error) {
	if path == "" {
		return nil, errors.New("ANDROID_PROXY_STATE_ROOT_UNAVAILABLE")
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]deviceProxyState{}, nil
	}
	if err != nil {
		slog.Warn("android proxy state unreadable", "path", path, "error", err)
		return nil, err
	}
	states := map[string]deviceProxyState{}
	if err := json.Unmarshal(raw, &states); err != nil || states == nil {
		slog.Warn("android proxy state invalid", "path", path, "error", err)
		return nil, errors.New("ANDROID_PROXY_STATE_INVALID")
	}
	return states, nil
}

func writeProxyStatesLocked(path string, states map[string]deviceProxyState) error {
	raw, err := json.Marshal(states)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return writeStateFile(path, raw)
}

func (p *Provider) loadProxyState(identity string) (deviceProxyState, bool, error) {
	path := p.proxyStatePath()
	deviceProxyStateMu.Lock()
	defer deviceProxyStateMu.Unlock()
	states, err := readProxyStatesLocked(path)
	if err != nil {
		return deviceProxyState{}, false, err
	}
	state, ok := states[identity]
	return state, ok, nil
}

// SavedDeviceProxy returns the exact endpoint persisted before the Engine
// stopped. The stable platform identity, rather than the current ADB carrier or
// DeviceID, selects the record. Restoring an emulator's port also lets the
// normal clear path remove its ADB reverse route after an Engine restart.
func (p *Provider) SavedDeviceProxy(d contracts.Device) (string, error) {
	if d.Platform != "android" {
		return "", nil
	}
	identity, err := p.proxyIdentity(d)
	if err != nil {
		return "", err
	}
	state, saved, err := p.loadProxyState(identity)
	if err != nil || !saved {
		return "", err
	}
	host, port, err := androidProxyAddress(state.Written)
	if err != nil {
		return "", errors.New("ANDROID_PROXY_SAVED_ADDRESS_INVALID")
	}
	address, _ := netip.ParseAddr(host)
	switch d.Kind {
	case "simulator":
		if !address.IsLoopback() {
			return "", errors.New("ANDROID_PROXY_SAVED_ADDRESS_INVALID")
		}
		p.setProxyPort(d.DeviceID, port)
	case "physical":
		if address.IsLoopback() {
			return "", errors.New("ANDROID_PROXY_SAVED_ADDRESS_INVALID")
		}
	default:
		return "", errors.New("ANDROID_PROXY_DEVICE_KIND_INVALID")
	}
	return state.Written, nil
}

func (p *Provider) saveProxyState(identity string, state deviceProxyState) error {
	path := p.proxyStatePath()
	deviceProxyStateMu.Lock()
	defer deviceProxyStateMu.Unlock()
	states, err := readProxyStatesLocked(path)
	if err != nil {
		return err
	}
	states[identity] = state
	return writeProxyStatesLocked(path, states)
}

func (p *Provider) deleteProxyState(identity string) error {
	path := p.proxyStatePath()
	if path == "" {
		return nil
	}
	deviceProxyStateMu.Lock()
	defer deviceProxyStateMu.Unlock()
	states, err := readProxyStatesLocked(path)
	if err != nil {
		return err
	}
	if _, ok := states[identity]; !ok {
		return nil
	}
	delete(states, identity)
	if len(states) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	return writeProxyStatesLocked(path, states)
}

// writeStateFile replaces the state file atomically. A crash while recording
// the user's original must not leave a truncated record that the next Engine
// would misread as "no saved proxy".
func writeStateFile(path string, raw []byte) error {
	dir := filepath.Dir(path)
	file, err := os.CreateTemp(dir, ".device_proxy-*")
	if err != nil {
		return err
	}
	temp := file.Name()
	defer os.Remove(temp)
	if _, err := file.Write(raw); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Chmod(0600); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(temp, path)
}

// normalizeProxySetting maps every spelling of "no proxy" to the empty value.
// Android's settings command prints "null" for an absent setting, while a
// cleared proxy is conventionally stored as ":0".
func normalizeProxySetting(raw string) string {
	value := strings.TrimSpace(raw)
	if value == ":0" || strings.EqualFold(value, "null") {
		return ""
	}
	return value
}

func proxySettingValue(value string) string {
	if value == "" {
		return ":0"
	}
	return value
}

func splitProxySetting(value string) (string, int, bool) {
	host, portText, err := net.SplitHostPort(value)
	if err != nil || host == "" {
		return "", 0, false
	}
	if _, err := netip.ParseAddr(host); err != nil {
		return "", 0, false
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return "", 0, false
	}
	return host, port, true
}

// allocatedPorts reads netplane's durable assignment. A proxy value is only
// treated as Vilox-owned when its port belongs to this record or matches the
// exact value Vilox previously wrote.
func (p *Provider) allocatedPorts() map[int]bool {
	if p.StateRoot == "" {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(p.StateRoot, "ports.json"))
	if err != nil {
		return nil
	}
	ports := map[string]int{}
	if err := json.Unmarshal(raw, &ports); err != nil {
		return nil
	}
	allocated := map[int]bool{}
	for _, port := range ports {
		allocated[port] = true
	}
	return allocated
}

func localProxyHost(host string) bool {
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	if addr.IsLoopback() {
		return true
	}
	interfaces, err := net.Interfaces()
	if err != nil {
		return false
	}
	for _, iface := range interfaces {
		addresses, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, address := range addresses {
			prefix, ok := address.(*net.IPNet)
			if !ok {
				continue
			}
			current, ok := netip.AddrFromSlice(prefix.IP)
			if ok && current.Unmap() == addr {
				return true
			}
		}
	}
	return false
}

// isViloxProxy distinguishes a proxy Vilox owns from a user's own proxy. The
// exact recorded value survives a Mac LAN address change; the allocation
// record plus a local/loopback host covers an orphan whose state file is gone.
func (p *Provider) isViloxProxy(value string, state deviceProxyState, hasState bool, allocated map[int]bool) bool {
	if value == "" {
		return false
	}
	if hasState && value == state.Written {
		return true
	}
	host, port, ok := splitProxySetting(value)
	if !ok || !allocated[port] {
		return false
	}
	return localProxyHost(host)
}

// portListening is a liveness check for a stale proxy's capture port. The
// caller only uses the result for diagnostics: overwriting a dead value with
// the current capture address already removes it.
func portListening(port int) bool {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 300*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}
