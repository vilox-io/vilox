package netplane

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const systemProxyRefreshInterval = 5 * time.Second

type systemProxyPolicy struct {
	http               *url.URL
	https              *url.URL
	socks              *url.URL
	ownedSocksSnapshot bool
	exceptions         []string
	bypass             *macBypassChange
}

var systemProxyCache struct {
	sync.Mutex
	loaded   bool
	loadedAt time.Time
	policy   systemProxyPolicy
}

func (p systemProxyPolicy) forRequest(request *http.Request) (*url.URL, error) {
	if request == nil || request.URL == nil {
		return nil, nil
	}
	switch request.URL.Scheme {
	case "http":
		if p.http != nil {
			return p.http, nil
		}
		return p.socks, nil
	case "https":
		if p.https != nil {
			return p.https, nil
		}
		if p.http != nil {
			return p.http, nil
		}
		return p.socks, nil
	default:
		return nil, nil
	}
}

func (p systemProxyPolicy) bypassed(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".local") {
		return true
	}
	ip := net.ParseIP(host)
	if ip != nil && (ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast()) {
		return true
	}
	for _, exception := range p.exceptions {
		if systemProxyExceptionMatches(host, ip, exception) {
			return true
		}
		// Preserve URLSession's direct route for domains temporarily removed
		// from the simulator's exception list. Other upstream rules are unchanged.
		if p.bypass != nil && ip == nil && simulatorParentMatches(host, exception) &&
			!slices.Contains(p.bypass.Applied, exception) {
			return true
		}
	}
	return false
}

func systemProxyExceptionMatches(host string, ip net.IP, exception string) bool {
	exception = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(exception)), ".")
	if exception == "" {
		return false
	}
	if exception == "<local>" {
		return !strings.Contains(host, ".")
	}
	if strings.HasPrefix(exception, "*.") {
		suffix := strings.TrimPrefix(exception, "*.")
		return host == suffix || strings.HasSuffix(host, "."+suffix)
	}
	if strings.Contains(exception, "/") {
		if ip == nil {
			return false
		}
		_, network, err := net.ParseCIDR(exception)
		return err == nil && network.Contains(ip)
	}
	if exceptionIP := net.ParseIP(exception); exceptionIP != nil {
		return ip != nil && ip.Equal(exceptionIP)
	}
	return host == exception
}

func currentSystemProxy(ctx context.Context) systemProxyPolicy {
	if policy, owned := ownedUpstream(); owned {
		return policy
	}
	systemProxyCache.Lock()
	defer systemProxyCache.Unlock()
	now := time.Now()
	if systemProxyCache.loaded && now.Sub(systemProxyCache.loadedAt) < systemProxyRefreshInterval {
		return systemProxyCache.policy
	}
	if ctx.Err() != nil {
		return systemProxyPolicy{}
	}
	output, err := exec.CommandContext(ctx, "/usr/sbin/scutil", "--proxy").Output()
	if err != nil {
		systemProxyCache.loaded = true
		systemProxyCache.loadedAt = now
		systemProxyCache.policy = systemProxyPolicy{}
		return systemProxyPolicy{}
	}
	policy := parseSystemProxy(output)
	// Outside Vilox's ownership the SOCKS slot belongs to software Vilox does
	// not control. It is never consumed as an upstream; it remains in the
	// parsed policy only for the takeover check and live diagnostics, which
	// read scutil directly instead of this cache.
	policy.socks = nil
	systemProxyCache.loaded = true
	systemProxyCache.loadedAt = now
	systemProxyCache.policy = policy
	return policy
}

func parseSystemProxyValues(data []byte) map[string]string {
	values := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		values[strings.TrimSpace(key)] = strings.Trim(strings.TrimSpace(value), `"`)
	}
	return values
}

func parseSystemProxy(data []byte) systemProxyPolicy {
	values := parseSystemProxyValues(data)
	return systemProxyPolicy{
		http:       parseSystemProxyEndpoint(values, "HTTP"),
		https:      parseSystemProxyEndpoint(values, "HTTPS"),
		socks:      parseSystemProxySOCKS(values),
		exceptions: parseSystemProxyExceptions(data),
	}
}

func parseSystemProxyExceptions(data []byte) []string {
	lines := strings.Split(string(data), "\n")
	for index, line := range lines {
		key, value, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok || strings.TrimSpace(key) != "ExceptionsList" {
			continue
		}
		if strings.TrimSpace(value) != "<array> {" {
			return nil
		}
		var exceptions []string
		closed := false
		for _, entry := range lines[index+1:] {
			entry = strings.TrimSpace(entry)
			if entry == "}" {
				closed = true
				break
			}
			_, item, ok := strings.Cut(entry, ":")
			if !ok {
				continue
			}
			item = strings.Trim(strings.TrimSpace(item), `"`)
			if validSystemProxyException(item) {
				exceptions = append(exceptions, item)
			}
		}
		if closed {
			return exceptions
		}
		return nil
	}
	return nil
}

func validSystemProxyException(exception string) bool {
	exception = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(exception)), ".")
	if exception == "" || strings.ContainsAny(exception, " \t\r\n\"'") {
		return false
	}
	if exception == "<local>" {
		return true
	}
	if strings.Count(exception, "*") > 1 || (strings.Contains(exception, "*") && !strings.HasPrefix(exception, "*.")) {
		return false
	}
	if strings.HasPrefix(exception, "*.") {
		return validSystemProxyExceptionSuffix(strings.TrimPrefix(exception, "*."))
	}
	if _, network, err := net.ParseCIDR(exception); err == nil && network != nil {
		return true
	}
	if net.ParseIP(exception) != nil {
		return true
	}
	return validSystemProxyExceptionSuffix(exception)
}

func validSystemProxyExceptionSuffix(suffix string) bool {
	if suffix == "" || strings.ContainsAny(suffix, "/@?#\\") {
		return false
	}
	for _, label := range strings.Split(suffix, ".") {
		if label == "" {
			return false
		}
		for _, char := range label {
			if (char >= 'a' && char <= 'z') || (char >= '0' && char <= '9') || char == '-' {
				continue
			}
			return false
		}
	}
	return true
}

func parseSystemProxyEndpoint(values map[string]string, prefix string) *url.URL {
	if values[prefix+"Enable"] != "1" {
		return nil
	}
	host := values[prefix+"Proxy"]
	port, err := strconv.Atoi(values[prefix+"Port"])
	if err != nil || host == "" || strings.TrimSpace(host) != host ||
		strings.ContainsAny(host, "/@?#\\") || port < 1 || port > 65535 {
		return nil
	}
	// macOS HTTP(S) proxy preferences specify a plain HTTP proxy even for
	// HTTPS destinations. HTTPS reaches the upstream through CONNECT.
	return &url.URL{Scheme: "http", Host: net.JoinHostPort(host, strconv.Itoa(port))}
}

// SOCKS endpoints come from scutil's SOCKSProxy/SOCKSPort keys. The upstream
// forwarding path only uses the SOCKS endpoint saved in Vilox's own mac
// proxy snapshot: macOS presents an enabled SOCKS proxy as the cascade
// fallback after HTTP(S), so dropping it changes which route Mac traffic
// would have taken while Vilox temporarily owns the manual slots. A live
// SOCKS value outside Vilox's ownership is still never consumed, because
// forwarding back through a third party's slot would pass the user's
// unrelated traffic into software Vilox does not control.
func parseSystemProxySOCKS(values map[string]string) *url.URL {
	if values["SOCKSEnable"] != "1" {
		return nil
	}
	host := values["SOCKSProxy"]
	port, err := strconv.Atoi(values["SOCKSPort"])
	if err != nil || host == "" || strings.TrimSpace(host) != host ||
		strings.ContainsAny(host, "/@?#\\") || port < 1 || port > 65535 {
		return nil
	}
	return &url.URL{Scheme: "socks5", Host: net.JoinHostPort(host, strconv.Itoa(port))}
}

// macProxyPointsAtVilox reads the live system proxy instead of the cached
// upstream policy: a takeover has to be visible at the next network step. All
// three slots must point at Vilox; a third party rewriting any one of them is
// reported as a takeover.
func macProxyPointsAtVilox(ctx context.Context, port int) (bool, error) {
	output, err := runMacCommand(ctx, "/usr/sbin/scutil", "--proxy")
	if err != nil {
		return false, err
	}
	policy := parseSystemProxy(output)
	want := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	macProxyOwned.Lock()
	snapshot := macProxyOwned.snapshot
	macProxyOwned.Unlock()
	if snapshot != nil && snapshot.Bypass != nil && !slices.Equal(policy.exceptions, snapshot.Bypass.Applied) {
		return false, nil
	}
	return policy.http != nil && policy.http.Host == want &&
		policy.https != nil && policy.https.Host == want &&
		policy.socks != nil && policy.socks.Host == want, nil
}

// LiveSystemProxy reports the host's current HTTP, HTTPS and SOCKS proxy
// endpoints. It reads the live preference instead of the forwarding cache so
// diagnostics show the value the user would see, and it never changes the
// preference.
func LiveSystemProxy(ctx context.Context) (httpEndpoint, httpsEndpoint, socksEndpoint string, err error) {
	output, err := runMacCommand(ctx, "/usr/sbin/scutil", "--proxy")
	if err != nil {
		return "", "", "", err
	}
	policy := parseSystemProxy(output)
	if policy.http != nil {
		httpEndpoint = policy.http.String()
	}
	if policy.https != nil {
		httpsEndpoint = policy.https.String()
	}
	if policy.socks != nil {
		socksEndpoint = policy.socks.String()
	}
	return httpEndpoint, httpsEndpoint, socksEndpoint, nil
}
