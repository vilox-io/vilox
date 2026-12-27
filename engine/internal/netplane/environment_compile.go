package netplane

import (
	"crypto/tls"
	"net/http"
	"net/netip"
	"slices"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
)

type networkEnvironment struct {
	hosts       map[string]netip.Addr
	headers     http.Header
	upstreamCAs []string
	trust       *tls.Config
}

func compileNetworkEnvironment(value contracts.NetworkEnvironment) (*networkEnvironment, error) {
	if err := ValidateNetworkEnvironment(value); err != nil {
		return nil, err
	}
	plan := &networkEnvironment{
		hosts:       make(map[string]netip.Addr, len(value.HostsOverrides)),
		headers:     make(http.Header, len(value.RequestHeaderOverrides)),
		upstreamCAs: slices.Clone(value.UpstreamCAs),
	}
	for host, target := range value.HostsOverrides {
		plan.hosts[strings.ToLower(host)] = netip.MustParseAddr(target)
	}
	for name, values := range value.RequestHeaderOverrides {
		plan.headers[http.CanonicalHeaderKey(name)] = slices.Clone(values)
	}
	return plan, nil
}

func (environment *networkEnvironment) applyHeaders(header http.Header) {
	for name, values := range environment.headers {
		if len(values) == 0 {
			header.Del(name)
		} else {
			header[name] = slices.Clone(values)
		}
	}
}
