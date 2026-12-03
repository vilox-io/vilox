package netplane

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

const systemProxyRefreshInterval = 5 * time.Second

type systemProxyPolicy struct {
	http  *url.URL
	https *url.URL
}

var systemProxyCache struct {
	sync.Mutex
	loaded   bool
	loadedAt time.Time
	policy   systemProxyPolicy
}

// proxyForRequest retains the shared-host capture snapshot as the only source
// while that lifecycle owns the Mac proxy. Otherwise, external test traffic
// follows the Mac's current fixed HTTP(S) proxy automatically. Private and
// loopback destinations stay direct so fixture and device routes never leave
// the host.
func (b *runtimeBinding) proxyForRequest(request *http.Request) (*url.URL, error) {
	if request == nil || request.URL == nil {
		return nil, nil
	}
	host := request.URL.Hostname()
	if target, pinned := b.environment.hosts[strings.ToLower(host)]; pinned {
		// hostsOverrides pins the destination address; a system proxy would
		// resolve the name itself and lose the pin.
		host = target.String()
	}
	if systemProxyBypassed(host) {
		return nil, nil
	}
	policy := currentSystemProxy(request.Context())
	return policy.forRequest(request)
}

func (p systemProxyPolicy) forRequest(request *http.Request) (*url.URL, error) {
	if request == nil || request.URL == nil {
		return nil, nil
	}
	switch request.URL.Scheme {
	case "http":
		return p.http, nil
	case "https":
		if p.https != nil {
			return p.https, nil
		}
		return p.http, nil
	default:
		return nil, nil
	}
}

func systemProxyBypassed(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".local") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast())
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
	systemProxyCache.loaded = true
	systemProxyCache.loadedAt = now
	systemProxyCache.policy = policy
	return policy
}

func parseSystemProxy(data []byte) systemProxyPolicy {
	values := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		values[strings.TrimSpace(key)] = strings.Trim(strings.TrimSpace(value), `"`)
	}
	return systemProxyPolicy{
		http:  parseSystemProxyEndpoint(values, "HTTP"),
		https: parseSystemProxyEndpoint(values, "HTTPS"),
	}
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
