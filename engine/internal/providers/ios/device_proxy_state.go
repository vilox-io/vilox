package ios

import (
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync"

	"github.com/vilox-io/vilox/engine/contracts"
)

// deviceProxyState records only proxy configuration that Vilox itself wrote.
// It is the ownership proof used after an Engine restart; an identical Manual
// endpoint on the phone is not enough, because the user may have owned that
// configuration before capture started.
type deviceProxyState struct {
	OriginalMode string `json:"originalMode"`
	OriginalHost string `json:"originalHost,omitempty,omitzero"`
	OriginalPort string `json:"originalPort,omitempty,omitzero"`
	WrittenHost  string `json:"writtenHost"`
	WrittenPort  string `json:"writtenPort"`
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

func (p *Provider) proxyStatePath() string {
	if p.StateRoot == "" {
		return ""
	}
	return filepath.Join(p.StateRoot, deviceProxyStateFile)
}

func (p *Provider) loadProxyState(identity string) (deviceProxyState, bool) {
	path := p.proxyStatePath()
	if path == "" {
		return deviceProxyState{}, false
	}
	deviceProxyStateMu.Lock()
	defer deviceProxyStateMu.Unlock()
	raw, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			slog.Warn("ios proxy state unreadable", "path", path, "error", err)
		}
		return deviceProxyState{}, false
	}
	states := map[string]deviceProxyState{}
	if err := json.Unmarshal(raw, &states); err != nil {
		slog.Warn("ios proxy state invalid", "path", path, "error", err)
		return deviceProxyState{}, false
	}
	state, ok := states[identity]
	return state, ok
}

func (p *Provider) saveProxyState(identity string, state deviceProxyState) error {
	path := p.proxyStatePath()
	if path == "" {
		return errors.New("IOS_PROXY_STATE_ROOT_UNAVAILABLE")
	}
	deviceProxyStateMu.Lock()
	defer deviceProxyStateMu.Unlock()
	states := map[string]deviceProxyState{}
	raw, err := os.ReadFile(path)
	switch {
	case err == nil:
		if err := json.Unmarshal(raw, &states); err != nil {
			slog.Warn("ios proxy state invalid; replacing it", "path", path, "error", err)
			states = map[string]deviceProxyState{}
		}
	case !errors.Is(err, os.ErrNotExist):
		return err
	}
	states[identity] = state
	raw, err = json.Marshal(states)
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
	if path == "" {
		return nil
	}
	deviceProxyStateMu.Lock()
	defer deviceProxyStateMu.Unlock()
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	states := map[string]deviceProxyState{}
	if err := json.Unmarshal(raw, &states); err != nil {
		slog.Warn("ios proxy state invalid; dropping it", "path", path, "error", err)
		return os.Remove(path)
	}
	delete(states, identity)
	if len(states) == 0 {
		return os.Remove(path)
	}
	raw, err = json.Marshal(states)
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
