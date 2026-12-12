package ios

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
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
	state, found, err := p.readProxyState(identity)
	if err != nil {
		return false, err
	}
	return found && state.matchesAddress(host, port), nil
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

func (p *Provider) readProxyState(identity string) (deviceProxyState, bool, error) {
	deviceProxyStateMu.Lock()
	defer deviceProxyStateMu.Unlock()
	states, err := readProxyStates(p.proxyStatePath())
	if err != nil {
		return deviceProxyState{}, false, err
	}
	state, ok := states[identity]
	if ok && state.SSID == "" {
		return state, true, errors.New("IOS_PROXY_SAVED_NETWORK_UNKNOWN")
	}
	return state, ok, nil
}

func (p *Provider) saveProxyState(identity string, state deviceProxyState) error {
	path := p.proxyStatePath()
	deviceProxyStateMu.Lock()
	defer deviceProxyStateMu.Unlock()
	states, err := readProxyStates(path)
	if err != nil {
		return err
	}
	states[identity] = state
	raw, err := json.Marshal(states)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return writeProxyStateFile(path, raw)
}

func (p *Provider) deleteProxyState(identity string) error {
	path := p.proxyStatePath()
	deviceProxyStateMu.Lock()
	defer deviceProxyStateMu.Unlock()
	states, err := readProxyStates(path)
	if err != nil {
		return err
	}
	if _, ok := states[identity]; !ok {
		return nil
	}
	delete(states, identity)
	if len(states) == 0 {
		return os.Remove(path)
	}
	raw, err := json.Marshal(states)
	if err != nil {
		return err
	}
	return writeProxyStateFile(path, raw)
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
