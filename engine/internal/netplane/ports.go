package netplane

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
)

const MacProxyPort = 9100

const devicePortsFile = "ports.json"

var devicePortsMu sync.Mutex

// DevicePort returns the fixed proxy port of a device identity, assigning the
// next unused port on first use and keeping it in the Engine state directory.
func DevicePort(root, identity string) (int, error) {
	devicePortsMu.Lock()
	defer devicePortsMu.Unlock()
	path := filepath.Join(root, devicePortsFile)
	ports := map[string]int{}
	raw, err := os.ReadFile(path)
	if err == nil {
		if err = json.Unmarshal(raw, &ports); err != nil {
			return 0, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return 0, err
	}
	if port, ok := ports[identity]; ok {
		return port, nil
	}
	used := map[int]bool{MacProxyPort: true}
	for _, port := range ports {
		used[port] = true
	}
	port := MacProxyPort + 1
	for used[port] {
		port++
	}
	ports[identity] = port
	raw, err = json.Marshal(ports)
	if err != nil {
		return 0, err
	}
	return port, os.WriteFile(path, raw, 0o600)
}
