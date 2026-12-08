package netplane

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

const macProxyFile = "mac-system-proxy.json"

type macProxySetting struct {
	Enabled bool   `json:"enabled"`
	Server  string `json:"server"`
	Port    int    `json:"port"`
}

type macProxySnapshot struct {
	Service    string          `json:"service"`
	Port       int             `json:"port"`
	Web        macProxySetting `json:"web"`
	Secure     macProxySetting `json:"secure"`
	Socks      macProxySetting `json:"socks"`
	Exceptions []string        `json:"exceptions,omitempty"`
}

var runMacCommand = func(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).Output()
}

var macProxyOwned struct {
	sync.Mutex
	snapshot *macProxySnapshot
}

// primaryNetworkService maps the default route's interface to its
// networksetup service name, e.g. en0 -> "Wi-Fi".
func primaryNetworkService(ctx context.Context) (string, error) {
	route, err := runMacCommand(ctx, "/sbin/route", "-n", "get", "default")
	if err != nil {
		return "", err
	}
	device := ""
	for _, line := range strings.Split(string(route), "\n") {
		if key, value, ok := strings.Cut(strings.TrimSpace(line), ":"); ok && key == "interface" {
			device = strings.TrimSpace(value)
		}
	}
	if device == "" {
		return "", errors.New("MAC_DEFAULT_INTERFACE_UNAVAILABLE")
	}
	order, err := runMacCommand(ctx, "/usr/sbin/networksetup", "-listnetworkserviceorder")
	if err != nil {
		return "", err
	}
	service := ""
	for _, line := range strings.Split(string(order), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "(") && !strings.HasPrefix(line, "(Hardware") {
			if _, name, ok := strings.Cut(line, ") "); ok {
				service = name
			}
			continue
		}
		if strings.Contains(line, "Device: "+device+")") {
			return service, nil
		}
	}
	return "", errors.New("MAC_NETWORK_SERVICE_UNAVAILABLE")
}

// macLANAddress returns the IPv4 address of the first active hardware
// interface in the macOS network service order that has a routable IPv4
// address. The default route is never consulted: a TUN VPN owns it while
// physical devices must reach the Mac over Wi-Fi or Ethernet. Tunnel,
// loopback, bridge and wireless-sidecar interfaces are skipped, as are
// link-local and benchmarking ranges. When no service qualifies the error
// is explicit; no fallback address is ever invented.
func macLANAddress(ctx context.Context) (netip.Addr, error) {
	order, err := runMacCommand(ctx, "/usr/sbin/networksetup", "-listnetworkserviceorder")
	if err != nil {
		return netip.Addr{}, err
	}
	for _, device := range networkServiceDevices(string(order)) {
		if lanInterfaceExcluded(device) {
			continue
		}
		iface, err := net.InterfaceByName(device)
		if err != nil {
			continue
		}
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagRunning == 0 {
			continue
		}
		addresses, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, address := range addresses {
			prefix, ok := address.(*net.IPNet)
			if !ok {
				continue
			}
			ip, ok := netip.AddrFromSlice(prefix.IP)
			if !ok {
				continue
			}
			ip = ip.Unmap()
			if !ip.Is4() || !lanAddressRoutable(ip) {
				continue
			}
			return ip, nil
		}
	}
	return netip.Addr{}, errors.New("CAPTURE_LAN_ADDRESS_UNAVAILABLE")
}

// networkServiceDevices lists the interface devices in network service
// order, skipping disabled services.
func networkServiceDevices(order string) []string {
	devices := []string{}
	disabled := false
	for _, line := range strings.Split(order, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "(") && !strings.HasPrefix(line, "(Hardware") {
			_, name, ok := strings.Cut(line, ") ")
			if !ok {
				disabled = false
				continue
			}
			disabled = strings.HasPrefix(name, "*")
			continue
		}
		if disabled {
			continue
		}
		if !strings.HasPrefix(line, "(Hardware Port: ") {
			continue
		}
		if _, device, ok := strings.Cut(line, "Device: "); ok {
			devices = append(devices, strings.TrimSuffix(device, ")"))
		}
	}
	return devices
}

func lanInterfaceExcluded(device string) bool {
	for _, prefix := range []string{"utun", "ipsec", "bridge", "awdl", "llw", "lo"} {
		if strings.HasPrefix(device, prefix) {
			return true
		}
	}
	return false
}

// lanAddressRoutable reports whether ip is a routable IPv4 a phone on the
// LAN can dial: no loopback, no link-local, no benchmarking range.
func lanAddressRoutable(ip netip.Addr) bool {
	if ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		return false
	}
	octets := ip.As4()
	if octets[0] == 198 && octets[1]&0xfe == 18 {
		return false
	}
	return true
}

func parseMacProxySetting(output []byte) macProxySetting {
	var setting macProxySetting
	for _, line := range strings.Split(string(output), "\n") {
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		switch strings.TrimSpace(key) {
		case "Enabled":
			setting.Enabled = value == "Yes"
		case "Server":
			setting.Server = value
		case "Port":
			setting.Port, _ = strconv.Atoi(value)
		}
	}
	return setting
}

// applyMacProxySetting writes the saved endpoint before the state, including
// for a disabled original, so its server and port survive the restore.
func applyMacProxySetting(ctx context.Context, service, kind string, setting macProxySetting) error {
	if setting.Server != "" && setting.Port > 0 {
		if _, err := runMacCommand(ctx, "/usr/sbin/networksetup", "-set"+kind, service, setting.Server, strconv.Itoa(setting.Port)); err != nil {
			return err
		}
	}
	state := "off"
	if setting.Enabled {
		state = "on"
	}
	_, err := runMacCommand(ctx, "/usr/sbin/networksetup", "-set"+kind+"state", service, state)
	return err
}

// EnableMacSystemProxy points the primary service's HTTP, HTTPS and SOCKS
// proxy slots at 127.0.0.1:port. The current settings are the original only
// when they are not Vilox's own endpoint; a leftover Vilox endpoint is
// reported instead of being recorded as the original.
func EnableMacSystemProxy(ctx context.Context, stateDir string, port int) error {
	service, err := primaryNetworkService(ctx)
	if err != nil {
		return err
	}
	web, err := runMacCommand(ctx, "/usr/sbin/networksetup", "-getwebproxy", service)
	if err != nil {
		return err
	}
	secure, err := runMacCommand(ctx, "/usr/sbin/networksetup", "-getsecurewebproxy", service)
	if err != nil {
		return err
	}
	socks, err := runMacCommand(ctx, "/usr/sbin/networksetup", "-getsocksfirewallproxy", service)
	if err != nil {
		return err
	}
	scutilOutput, err := runMacCommand(ctx, "/usr/sbin/scutil", "--proxy")
	if err != nil {
		return err
	}
	snapshot := macProxySnapshot{
		Service:    service,
		Port:       port,
		Web:        parseMacProxySetting(web),
		Secure:     parseMacProxySetting(secure),
		Socks:      parseMacProxySetting(socks),
		Exceptions: parseSystemProxyExceptions(scutilOutput),
	}
	if macProxySettingIsVilox(snapshot.Web, port) || macProxySettingIsVilox(snapshot.Secure, port) || macProxySettingIsVilox(snapshot.Socks, port) {
		if err := RestoreMacSystemProxy(ctx, stateDir); err != nil {
			return err
		}
		web, err = runMacCommand(ctx, "/usr/sbin/networksetup", "-getwebproxy", service)
		if err != nil {
			return err
		}
		secure, err = runMacCommand(ctx, "/usr/sbin/networksetup", "-getsecurewebproxy", service)
		if err != nil {
			return err
		}
		socks, err = runMacCommand(ctx, "/usr/sbin/networksetup", "-getsocksfirewallproxy", service)
		if err != nil {
			return err
		}
		snapshot.Web = parseMacProxySetting(web)
		snapshot.Secure = parseMacProxySetting(secure)
		snapshot.Socks = parseMacProxySetting(socks)
	}
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(stateDir, macProxyFile), raw, 0o600); err != nil {
		return err
	}
	macProxyOwned.Lock()
	macProxyOwned.snapshot = &snapshot
	macProxyOwned.Unlock()
	own := macProxySetting{Enabled: true, Server: "127.0.0.1", Port: port}
	for _, kind := range []string{"webproxy", "securewebproxy", "socksfirewallproxy"} {
		if err = applyMacProxySetting(ctx, service, kind, own); err != nil {
			return errors.Join(err, RestoreMacSystemProxy(context.WithoutCancel(ctx), stateDir))
		}
	}
	return nil
}

// A disabled setting is not in effect, so its leftover endpoint (networksetup
// cannot clear one) is never mistaken for Vilox still owning the proxy.
func macProxySettingIsVilox(setting macProxySetting, port int) bool {
	return setting.Enabled && setting.Port == port && (setting.Server == "127.0.0.1" || setting.Server == "localhost")
}

// RestoreMacSystemProxy reapplies the saved original settings if the system
// proxy still points at Vilox.
func RestoreMacSystemProxy(ctx context.Context, stateDir string) error {
	path := filepath.Join(stateDir, macProxyFile)
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var snapshot macProxySnapshot
	if err = json.Unmarshal(raw, &snapshot); err != nil {
		return err
	}
	web, err := runMacCommand(ctx, "/usr/sbin/networksetup", "-getwebproxy", snapshot.Service)
	if err != nil {
		return err
	}
	secure, err := runMacCommand(ctx, "/usr/sbin/networksetup", "-getsecurewebproxy", snapshot.Service)
	if err != nil {
		return err
	}
	socks, err := runMacCommand(ctx, "/usr/sbin/networksetup", "-getsocksfirewallproxy", snapshot.Service)
	if err != nil {
		return err
	}
	currentWeb := parseMacProxySetting(web)
	if currentWeb.Enabled && currentWeb.Server == "127.0.0.1" && currentWeb.Port == snapshot.Port {
		if err = applyMacProxySetting(ctx, snapshot.Service, "webproxy", snapshot.Web); err != nil {
			return err
		}
	}
	currentSecure := parseMacProxySetting(secure)
	if currentSecure.Enabled && currentSecure.Server == "127.0.0.1" && currentSecure.Port == snapshot.Port {
		if err = applyMacProxySetting(ctx, snapshot.Service, "securewebproxy", snapshot.Secure); err != nil {
			return err
		}
	}
	currentSocks := parseMacProxySetting(socks)
	if currentSocks.Enabled && currentSocks.Server == "127.0.0.1" && currentSocks.Port == snapshot.Port {
		if err = applyMacProxySetting(ctx, snapshot.Service, "socksfirewallproxy", snapshot.Socks); err != nil {
			return err
		}
	}
	macProxyOwned.Lock()
	macProxyOwned.snapshot = nil
	macProxyOwned.Unlock()
	return os.Remove(path)
}

// ownedUpstream returns the original Mac proxy while Vilox owns the system
// proxy, so forwarding never loops back into Vilox.
func ownedUpstream() (systemProxyPolicy, bool) {
	macProxyOwned.Lock()
	defer macProxyOwned.Unlock()
	if macProxyOwned.snapshot == nil {
		return systemProxyPolicy{}, false
	}
	endpoint := func(s macProxySetting) *url.URL {
		if !s.Enabled || s.Server == "" || s.Port <= 0 {
			return nil
		}
		return &url.URL{Scheme: "http", Host: net.JoinHostPort(s.Server, strconv.Itoa(s.Port))}
	}
	return systemProxyPolicy{
		http:       endpoint(macProxyOwned.snapshot.Web),
		https:      endpoint(macProxyOwned.snapshot.Secure),
		exceptions: macProxyOwned.snapshot.Exceptions,
	}, true
}
