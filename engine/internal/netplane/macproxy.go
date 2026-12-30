package netplane

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const macProxyFile = "mac-system-proxy.json"

// networksetup writes reach the per-service preference before the global
// proxy state scutil exposes; callers racing capture teardown otherwise see
// the dead Vilox endpoint briefly after the restore commands have returned.
// The wait is bounded and read-only, and a takeover during it still wins.
const macProxyPropagationTimeout = 2 * time.Second
const macProxyPropagationPoll = 20 * time.Millisecond

type macProxySetting struct {
	Enabled bool   `json:"enabled"`
	Server  string `json:"server"`
	Port    int    `json:"port"`
}

type macProxySnapshot struct {
	Service    string           `json:"service"`
	Port       int              `json:"port"`
	Web        macProxySetting  `json:"web"`
	Secure     macProxySetting  `json:"secure"`
	Socks      macProxySetting  `json:"socks"`
	Exceptions []string         `json:"exceptions,omitempty"`
	Bypass     *macBypassChange `json:"bypass,omitempty"`
	Uncertain  []string         `json:"uncertain,omitempty"`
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

// macLANAddress prefers active Wi-Fi for physical devices using a WLAN proxy.
// A wired service earlier in the Mac's service order can be on a different
// subnet. Use the other hardware services in order when Wi-Fi has no usable
// IPv4 address. A VPN can own the default route, so it cannot select the LAN.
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

// networkServiceDevices puts enabled Wi-Fi interfaces before other hardware
// services, which keep their macOS service order.
func networkServiceDevices(order string) []string {
	var wifi, devices []string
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
		if hardware, device, ok := strings.Cut(line, ", Device: "); ok {
			device = strings.TrimSuffix(device, ")")
			if hardware == "(Hardware Port: Wi-Fi" {
				wifi = append(wifi, device)
			} else {
				devices = append(devices, device)
			}
		}
	}
	return append(wifi, devices...)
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

func readMacProxySetting(ctx context.Context, service, kind string) (macProxySetting, error) {
	output, err := runMacCommand(ctx, "/usr/sbin/networksetup", "-get"+kind, service)
	if err != nil {
		return macProxySetting{}, err
	}
	var setting macProxySetting
	var hasState, hasServer, hasPort bool
	for _, line := range strings.Split(string(output), "\n") {
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		switch strings.TrimSpace(key) {
		case "Enabled":
			hasState = value == "Yes" || value == "No"
			setting.Enabled = value == "Yes"
		case "Server":
			hasServer = true
			setting.Server = value
		case "Port":
			setting.Port, err = strconv.Atoi(value)
			hasPort = err == nil
		}
	}
	if !hasState || !hasServer || !hasPort {
		return macProxySetting{}, fmt.Errorf("MAC_PROXY_SETTING_INVALID: %s", kind)
	}
	return setting, nil
}

func (snapshot *macProxySnapshot) readSettings(ctx context.Context) error {
	var err error
	if snapshot.Web, err = readMacProxySetting(ctx, snapshot.Service, "webproxy"); err != nil {
		return err
	}
	if snapshot.Secure, err = readMacProxySetting(ctx, snapshot.Service, "securewebproxy"); err != nil {
		return err
	}
	snapshot.Socks, err = readMacProxySetting(ctx, snapshot.Service, "socksfirewallproxy")
	return err
}

func writeMacProxySnapshot(path string, snapshot *macProxySnapshot) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".mac-system-proxy-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if err := errors.Join(json.NewEncoder(file).Encode(snapshot), file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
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

func (n *Netplane) saveMacProxySnapshot(snapshot *macProxySnapshot) error {
	if err := writeMacProxySnapshot(filepath.Join(n.DB.Root, macProxyFile), snapshot); err != nil {
		return err
	}
	macProxyOwned.Lock()
	macProxyOwned.snapshot = snapshot
	macProxyOwned.Unlock()
	return nil
}

func (n *Netplane) enableMacSystemProxy(ctx context.Context, device *captureDevice) error {
	stateDir, port := n.DB.Root, device.Port
	service, err := primaryNetworkService(ctx)
	if err != nil {
		return err
	}
	snapshot := macProxySnapshot{Service: service, Port: port}
	if err := snapshot.readSettings(ctx); err != nil {
		return err
	}
	if macProxySettingIsVilox(snapshot.Web, port) || macProxySettingIsVilox(snapshot.Secure, port) || macProxySettingIsVilox(snapshot.Socks, port) {
		if err := RestoreMacSystemProxy(ctx, stateDir); err != nil {
			return err
		}
		if err := snapshot.readSettings(ctx); err != nil {
			return err
		}
		if macProxySettingIsVilox(snapshot.Web, port) || macProxySettingIsVilox(snapshot.Secure, port) || macProxySettingIsVilox(snapshot.Socks, port) {
			return errors.New("MAC_PROXY_RESTORE_PENDING")
		}
	}
	scutilOutput, err := runMacCommand(ctx, "/usr/sbin/scutil", "--proxy")
	if err != nil {
		return err
	}
	snapshot.Exceptions = parseSystemProxyExceptions(scutilOutput)
	if err := n.saveMacProxySnapshot(&snapshot); err != nil {
		return err
	}
	// A cancelled networksetup can still have changed the first slot.
	n.capture.mu.Lock()
	n.capture.macProxyOwner = device
	n.capture.mu.Unlock()
	own := macProxySetting{Enabled: true, Server: "127.0.0.1", Port: port}
	for _, kind := range []string{"webproxy", "securewebproxy", "socksfirewallproxy"} {
		if err := applyMacProxySetting(ctx, service, kind, own); err != nil {
			return err
		}
	}
	return n.prepareMacBypassLocked(ctx, device, "", nil)
}

// A disabled setting is not in effect, so its leftover endpoint (networksetup
// cannot clear one) is never mistaken for Vilox still owning the proxy.
func macProxySettingIsVilox(setting macProxySetting, port int) bool {
	return setting.Enabled && setting.Port == port && (setting.Server == "127.0.0.1" || setting.Server == "localhost")
}

// RestoreMacSystemProxy reapplies the saved original settings if the system
// proxy still points at Vilox.
func RestoreMacSystemProxy(ctx context.Context, stateDir string) error {
	_, err := restoreMacSystemProxy(ctx, stateDir)
	return err
}

func (snapshot *macProxySnapshot) restoreSlot(ctx context.Context, kind string, original macProxySetting, owned bool) (uncertain bool, err error) {
	pending := slices.Contains(snapshot.Uncertain, kind)
	current, err := readMacProxySetting(ctx, snapshot.Service, kind)
	if err != nil {
		return pending, err
	}
	// networksetup enables the endpoint while restoring it. If disabling
	// failed, only the owner of that partial restore can finish the state
	// change. Do not rewrite an endpoint or adopt another host's snapshot.
	if pending && !original.Enabled && current.Enabled && current.Server == original.Server && current.Port == original.Port {
		if !owned {
			return true, nil
		}
		_, err := runMacCommand(ctx, "/usr/sbin/networksetup", "-set"+kind+"state", snapshot.Service, "off")
		return err != nil, err
	}
	if !current.Enabled || current.Server != "127.0.0.1" || current.Port != snapshot.Port {
		return false, nil
	}
	if err := applyMacProxySetting(ctx, snapshot.Service, kind, original); err != nil {
		actual, readErr := readMacProxySetting(ctx, snapshot.Service, kind)
		if readErr != nil || actual != original {
			return true, errors.Join(err, readErr)
		}
	}
	return false, nil
}

func restoreMacSystemProxy(ctx context.Context, stateDir string) (released bool, err error) {
	path := filepath.Join(stateDir, macProxyFile)
	macProxyOwned.Lock()
	snapshot := macProxyOwned.snapshot
	macProxyOwned.Unlock()
	owned := snapshot != nil
	if snapshot == nil {
		raw, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			return true, nil
		}
		if err != nil {
			return false, err
		}
		snapshot = &macProxySnapshot{}
		if err = json.Unmarshal(raw, snapshot); err != nil {
			return false, err
		}
	}
	var uncertain []string
	restoreErr := snapshot.restoreBypass(ctx)
	if restoreErr != nil {
		uncertain = append(uncertain, "proxybypassdomains")
	}
	for _, slot := range []struct {
		kind     string
		original macProxySetting
	}{
		{"webproxy", snapshot.Web},
		{"securewebproxy", snapshot.Secure},
		{"socksfirewallproxy", snapshot.Socks},
	} {
		pending, slotErr := snapshot.restoreSlot(ctx, slot.kind, slot.original, owned)
		if pending {
			uncertain = append(uncertain, slot.kind)
		}
		restoreErr = errors.Join(restoreErr, slotErr)
	}
	if len(uncertain) != 0 {
		restoreErr = errors.Join(fmt.Errorf("MAC_PROXY_RESTORE_UNCERTAIN: %s", strings.Join(uncertain, ", ")), restoreErr)
	}
	if !slices.Equal(uncertain, snapshot.Uncertain) && restoreErr != nil {
		updated := *snapshot
		updated.Uncertain = uncertain
		macProxyOwned.Lock()
		if macProxyOwned.snapshot == snapshot {
			macProxyOwned.snapshot = &updated
		}
		macProxyOwned.Unlock()
		restoreErr = errors.Join(restoreErr, writeMacProxySnapshot(path, &updated))
	}
	if restoreErr != nil {
		return false, restoreErr
	}
	if err = waitMacProxyPropagated(ctx, snapshot.Port); err != nil {
		return false, err
	}
	macProxyOwned.Lock()
	macProxyOwned.snapshot = nil
	macProxyOwned.Unlock()
	err = os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	return true, err
}

// waitMacProxyPropagated blocks until scutil no longer reports Vilox's
// endpoint in any of the three slots, or the bounded timeout expires.
// networksetup applies to the service preference synchronously while the
// system proxy state propagates asynchronously, so the restore is only safe
// to hand back once no slot can still dial the capture listener that is
// about to close. A third party rewriting a slot mid-wait is never undone:
// the poll only reads, and a value pointing away from Vilox ends the wait.
func waitMacProxyPropagated(ctx context.Context, port int) error {
	deadline := time.Now().Add(macProxyPropagationTimeout)
	for {
		output, err := runMacCommand(ctx, "/usr/sbin/scutil", "--proxy")
		if err != nil {
			return err
		}
		if !systemProxyPointsAtVilox(output, port) {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("MAC_PROXY_RESTORE_NOT_PROPAGATED")
		}
		timer := time.NewTimer(macProxyPropagationPoll)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

// systemProxyPointsAtVilox reports whether any live scutil proxy slot still
// points at Vilox's capture endpoint.
func systemProxyPointsAtVilox(scutilOutput []byte, port int) bool {
	values := parseSystemProxyValues(scutilOutput)
	checks := [][3]string{
		{"HTTPEnable", "HTTPProxy", "HTTPPort"},
		{"HTTPSEnable", "HTTPSProxy", "HTTPSPort"},
		{"SOCKSEnable", "SOCKSProxy", "SOCKSPort"},
	}
	wantPort := strconv.Itoa(port)
	for _, check := range checks {
		if values[check[0]] != "1" {
			continue
		}
		server := values[check[1]]
		if (server == "127.0.0.1" || server == "localhost") && values[check[2]] == wantPort {
			return true
		}
	}
	return false
}

// ownedUpstream returns the original Mac proxy while Vilox owns the system
// proxy, so forwarding never loops back into Vilox.
func ownedUpstream() (systemProxyPolicy, bool) {
	macProxyOwned.Lock()
	defer macProxyOwned.Unlock()
	if macProxyOwned.snapshot == nil {
		return systemProxyPolicy{}, false
	}
	endpoint := func(s macProxySetting, scheme string) *url.URL {
		if !s.Enabled || s.Server == "" || s.Port <= 0 {
			return nil
		}
		return &url.URL{Scheme: scheme, Host: net.JoinHostPort(s.Server, strconv.Itoa(s.Port))}
	}
	socks := endpoint(macProxyOwned.snapshot.Socks, "socks5")
	return systemProxyPolicy{
		http:               endpoint(macProxyOwned.snapshot.Web, "http"),
		https:              endpoint(macProxyOwned.snapshot.Secure, "http"),
		socks:              socks,
		ownedSocksSnapshot: socks != nil,
		exceptions:         macProxyOwned.snapshot.Exceptions,
		bypass:             macProxyOwned.snapshot.Bypass,
	}, true
}
