package netplane

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// MacProxyPort is the fixed port the Mac system proxy points at. Device
// listeners use the following ports, one per device identity.
const MacProxyPort = 9100

const devicePortsFile = "device-ports.json"

var devicePortsMu sync.Mutex

// DevicePort returns the fixed proxy port of a device identity, assigning the
// next unused port on first use and keeping it in the state directory.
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

// ListenerAt returns the live session listening on address.
func (n *Netplane) ListenerAt(address string) (workspace, sessionID string, ok bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for id, l := range n.listeners {
		if listenerLive(l) && l.session.Address == address {
			return l.session.WorkspaceID, id, true
		}
	}
	return "", "", false
}

// SetDecryptHosts limits TLS decryption of a session listener to hosts.
func (n *Netplane) SetDecryptHosts(sessionID string, hosts []string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if l := n.listeners[sessionID]; l != nil {
		l.decryptHosts = hosts
	}
}

// listenerDecrypts also decrypts hosts that the current binding mocks or pins,
// including Mock rules an attempt registers while it runs.
func (n *Netplane) listenerDecrypts(l *listener, b *runtimeBinding, host string) bool {
	n.mu.Lock()
	listed := l.decrypts(host)
	n.mu.Unlock()
	if listed {
		return true
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if _, pinned := b.environment.hosts[host]; pinned {
		return true
	}
	b.admission.Lock()
	rules := append([]Rule{}, b.Rules...)
	if b.dynamic != nil && b.dynamic.current != nil {
		for _, part := range b.dynamic.current.parts {
			rules = append(rules, part.plan.rules...)
		}
	}
	b.admission.Unlock()
	for _, rule := range rules {
		if strings.EqualFold(rule.Host, host) {
			return true
		}
	}
	return false
}
