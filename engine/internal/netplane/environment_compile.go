package netplane

import (
	"errors"
	"net/http"
	"net/netip"
	"net/textproto"
	"path/filepath"
	"slices"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	public "github.com/vilox-io/vilox/engine/netplane"
	"golang.org/x/net/http/httpguts"
)

type networkEnvironment struct {
	hosts       map[string]netip.Addr
	headers     http.Header
	upstreamCAs []string
}

func compileNetworkEnvironment(value contracts.NetworkEnvironment) (*networkEnvironment, error) {
	if err := contracts.Validate("NetworkEnvironment", value); err != nil {
		return nil, err
	}
	plan := &networkEnvironment{hosts: map[string]netip.Addr{}, headers: http.Header{}}
	seenCAs := map[string]bool{}
	for _, path := range value.UpstreamCAs {
		if !filepath.IsAbs(path) || seenCAs[path] {
			return nil, errors.New("NETWORK_UPSTREAM_CA_PATH_INVALID")
		}
		seenCAs[path] = true
		plan.upstreamCAs = append(plan.upstreamCAs, path)
	}
	for host, target := range value.HostsOverrides {
		if !public.ValidEnvironmentHost(host) {
			return nil, errors.New("NETWORK_HOST_OVERRIDE_INVALID")
		}
		name := strings.ToLower(host)
		if _, exists := plan.hosts[name]; exists {
			return nil, errors.New("NETWORK_HOST_OVERRIDE_DUPLICATE")
		}
		address, err := netip.ParseAddr(target)
		if err != nil {
			return nil, errors.New("NETWORK_HOST_OVERRIDE_ADDRESS_INVALID")
		}
		plan.hosts[name] = address
	}
	for name, values := range value.RequestHeaderOverrides {
		lower := strings.ToLower(name)
		if !httpguts.ValidHeaderFieldName(name) || BlockedRequestHeaders[lower] || strings.HasPrefix(lower, "proxy-") {
			return nil, errors.New("NETWORK_REQUEST_HEADER_OVERRIDE_INVALID")
		}
		canonical := http.CanonicalHeaderKey(name)
		if _, exists := plan.headers[canonical]; exists {
			return nil, errors.New("NETWORK_REQUEST_HEADER_OVERRIDE_DUPLICATE")
		}
		for _, value := range values {
			if !httpguts.ValidHeaderFieldValue(value) || textproto.TrimString(value) != value {
				return nil, errors.New("NETWORK_REQUEST_HEADER_OVERRIDE_VALUE_INVALID")
			}
		}
		plan.headers[canonical] = slices.Clone(values)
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
