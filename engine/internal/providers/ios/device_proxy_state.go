package ios

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/vilox-io/vilox/engine/contracts"
)

type deviceProxyState struct {
	SSID         string `json:"ssid,omitempty,omitzero"`
	OriginalMode string `json:"originalMode"`
	OriginalHost string `json:"originalHost,omitempty,omitzero"`
	OriginalPort string `json:"originalPort,omitempty,omitzero"`
	WrittenHost  string `json:"writtenHost"`
	WrittenPort  string `json:"writtenPort"`
}

func (state deviceProxyState) matchesAddress(host, port string) bool {
	return state.WrittenHost == host && state.WrittenPort == port
}

func (state deviceProxyState) originalProxy() (proxyUIState, error) {
	switch state.OriginalMode {
	case "off":
		return proxyUIState{SSID: state.SSID, Off: true}, nil
	case "manual":
		if state.OriginalHost != "" && state.OriginalPort != "" {
			return proxyUIState{SSID: state.SSID, Configured: true, Manual: true, Host: state.OriginalHost, Port: state.OriginalPort}, nil
		}
	}
	return proxyUIState{}, errors.New("IOS_PROXY_ORIGINAL_STATE_UNSUPPORTED")
}

const deviceProxyStateFile = "ios_device_proxy.json"

var deviceProxyStateMu sync.Mutex

func (p *Provider) proxyIdentity(d contracts.Device) (string, error) {
	identity := d.PlatformIdentityRef
	if identity == "" {
		identity = d.DeviceID
	}
	if identity == "" {
		return "", errors.New("IOS_PROXY_DEVICE_IDENTITY_REQUIRED")
	}
	return identity, nil
}

func (p *Provider) SavedDeviceProxy(d contracts.Device) (string, error) {
	if d.Platform != "ios" || d.Kind != "physical" {
		return "", nil
	}
	identity, err := p.proxyIdentity(d)
	if err != nil {
		return "", err
	}
	states, err := p.readProxyStates(identity)
	if err != nil {
		return "", err
	}
	keys := make([]string, 0, len(states))
	for key := range states {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		state := states[key]
		if state.WrittenHost != "" && state.WrittenPort != "" {
			return net.JoinHostPort(state.WrittenHost, state.WrittenPort), nil
		}
	}
	return "", nil
}

func (p *Provider) DeviceProxyPending(d contracts.Device, address string) (bool, error) {
	if d.Platform != "ios" || d.Kind != "physical" {
		return false, nil
	}
	host, port, err := splitIOSProxyAddress(address)
	if err != nil {
		return false, err
	}
	identity, err := p.proxyIdentity(d)
	if err != nil {
		return false, err
	}
	// Any network's record can own this address. Matching only one ordering
	// winner would strand every other network's pending restore.
	states, err := p.readProxyStates(identity)
	if err != nil {
		return false, err
	}
	for _, state := range states {
		if state.matchesAddress(host, port) {
			return true, nil
		}
	}
	return false, nil
}

func (p *Provider) proxyStatePath() string {
	if p.StateRoot == "" {
		return ""
	}
	return filepath.Join(p.StateRoot, deviceProxyStateFile)
}

func readProxyStates(path string) (map[string]deviceProxyState, error) {
	if path == "" {
		return nil, errors.New("IOS_PROXY_STATE_ROOT_UNAVAILABLE")
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]deviceProxyState{}, nil
	}
	if err != nil {
		return nil, err
	}
	var states map[string]deviceProxyState
	if err := json.Unmarshal(raw, &states); err != nil || states == nil {
		return nil, errors.New("IOS_PROXY_STATE_INVALID")
	}
	return states, nil
}

func writeProxyStates(path string, states map[string]deviceProxyState) error {
	raw, err := json.Marshal(states)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return writeProxyStateFile(path, raw)
}

// readProxyStates returns every pending ownership record of one device. The
// network-less first record migrates into its own SSID on the way out, so
// callers always match records by the network they were written on.
func (p *Provider) readProxyStates(identity string) (map[string]deviceProxyState, error) {
	deviceProxyStateMu.Lock()
	defer deviceProxyStateMu.Unlock()
	states, err := readProxyStates(p.proxyStatePath())
	if err != nil {
		return nil, err
	}
	networks := map[string]deviceProxyState{}
	prefix := identity + "\x00"
	if state, ok := states[identity]; ok {
		if state.SSID == "" {
			return nil, errors.New("IOS_PROXY_SAVED_NETWORK_UNKNOWN")
		}
		networks[state.SSID] = state
	}
	for key, state := range states {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		network := strings.TrimPrefix(key, prefix)
		if network == "" || state.SSID == "" {
			return nil, errors.New("IOS_PROXY_SAVED_NETWORK_UNKNOWN")
		}
		networks[network] = state
	}
	return networks, nil
}

func (p *Provider) readProxyState(identity, network string) (deviceProxyState, bool, error) {
	states, err := p.readProxyStates(identity)
	if err != nil {
		return deviceProxyState{}, false, err
	}
	state, ok := states[network]
	return state, ok, nil
}

func (p *Provider) saveProxyState(identity string, state deviceProxyState) error {
	if state.SSID == "" {
		return errors.New("IOS_PROXY_SAVED_NETWORK_UNKNOWN")
	}
	path := p.proxyStatePath()
	deviceProxyStateMu.Lock()
	defer deviceProxyStateMu.Unlock()
	states, err := readProxyStates(path)
	if err != nil {
		return err
	}
	// Keep the original single-network key and avoid duplicating a network
	// when its sibling is removed.
	key := identity + "\x00" + state.SSID
	first, hasFirst := states[identity]
	if _, exists := states[key]; !exists && (!hasFirst || first.SSID == state.SSID) {
		key = identity
	}
	states[key] = state
	return writeProxyStates(path, states)
}

// deleteProxyState consumes exactly one network's ownership record. Other
// networks of the same device keep their pending restore untouched.
func (p *Provider) deleteProxyState(identity, network string) error {
	path := p.proxyStatePath()
	deviceProxyStateMu.Lock()
	defer deviceProxyStateMu.Unlock()
	states, err := readProxyStates(path)
	if err != nil {
		return err
	}
	first, hasFirst := states[identity]
	key := identity + "\x00" + network
	if hasFirst && first.SSID == network {
		delete(states, identity)
	} else if _, ok := states[key]; ok {
		delete(states, key)
	} else {
		return nil
	}
	if len(states) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	return writeProxyStates(path, states)
}

// writeProxyStateFile replaces the state file atomically. A crash while
// recording ownership must not leave a truncated record that a later Engine
// could misread as proof or as absence of ownership.
func writeProxyStateFile(path string, raw []byte) error {
	dir := filepath.Dir(path)
	file, err := os.CreateTemp(dir, ".ios-device-proxy-*")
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
