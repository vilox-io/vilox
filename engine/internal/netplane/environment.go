package netplane

import (
	"context"
	"errors"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"net/textproto"
	"slices"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"golang.org/x/net/http/httpguts"
)

type networkEnvironment struct {
	hosts   map[string]netip.Addr
	headers http.Header
	value   contracts.NetworkEnvironment
}

func validEnvironmentHost(host string) bool {
	name := strings.TrimSuffix(host, ".")
	if len(name) == 0 || len(name) > 253 {
		return false
	}
	for _, label := range strings.Split(name, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, char := range label {
			if !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '-') {
				return false
			}
		}
	}
	return true
}

func compileNetworkEnvironment(value contracts.NetworkEnvironment) (*networkEnvironment, error) {
	if err := contracts.Validate("NetworkEnvironment", value); err != nil {
		return nil, err
	}
	plan := &networkEnvironment{hosts: map[string]netip.Addr{}, headers: http.Header{}, value: contracts.NetworkEnvironment{HostsOverrides: map[string]string{}, RequestHeaderOverrides: map[string][]string{}}}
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
		plan.value.HostsOverrides[name] = address.String()
	}
	blocked := map[string]bool{"host": true, "connection": true, "keep-alive": true, "te": true, "trailer": true, "transfer-encoding": true, "upgrade": true, "content-length": true}
	for name, values := range value.RequestHeaderOverrides {
		lower := strings.ToLower(name)
		if !httpguts.ValidHeaderFieldName(name) || blocked[lower] || strings.HasPrefix(lower, "proxy-") {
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
		plan.value.RequestHeaderOverrides[canonical] = slices.Clone(values)
	}
	return plan, nil
}

func ValidateNetworkEnvironment(value contracts.NetworkEnvironment) error {
	_, err := compileNetworkEnvironment(value)
	return err
}

func cloneNetworkEnvironment(value *contracts.NetworkEnvironment) *contracts.NetworkEnvironment {
	if value == nil {
		return nil
	}
	copy := *value
	copy.HostsOverrides = maps.Clone(value.HostsOverrides)
	copy.RequestHeaderOverrides = map[string][]string{}
	for name, values := range value.RequestHeaderOverrides {
		copy.RequestHeaderOverrides[name] = slices.Clone(values)
	}
	return &copy
}

func (environment *networkEnvironment) effectiveAddress(address string) (string, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return "", err
	}
	if target, exists := environment.hosts[strings.ToLower(host)]; exists {
		return net.JoinHostPort(target.String(), port), nil
	}
	return address, nil
}

func (environment *networkEnvironment) dial(dialer *net.Dialer) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		address, err := environment.effectiveAddress(address)
		if err != nil {
			return nil, err
		}
		return dialer.DialContext(ctx, network, address)
	}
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
