package netplane

import (
	"errors"
	"net/http"
	"net/netip"
	"net/textproto"
	"path/filepath"
	"slices"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"golang.org/x/net/http/httpguts"
)

type networkEnvironment struct {
	hosts       map[string]netip.Addr
	headers     http.Header
	upstreamCAs []string
}

var blockedRequestHeaders = map[string]bool{"host": true, "connection": true, "keep-alive": true, "te": true, "trailer": true, "transfer-encoding": true, "upgrade": true, "content-length": true}

func validEnvironmentHost(host string) bool {
	name := strings.TrimSuffix(host, ".")
	if len(name) == 0 || len(name) > 253 || strings.Contains(name, "*") {
		return false
	}
	return captureHostPattern.MatchString(strings.ToLower(name))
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
		if !validEnvironmentHost(host) {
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
		if !httpguts.ValidHeaderFieldName(name) || blockedRequestHeaders[lower] || strings.HasPrefix(lower, "proxy-") {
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

func ValidateNetworkEnvironment(value contracts.NetworkEnvironment) error {
	_, err := compileNetworkEnvironment(value)
	return err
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
