package netplane

import (
	"errors"
	"net/http"
	"net/netip"
	"net/textproto"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"golang.org/x/net/http/httpguts"
)

func ValidateNetworkEnvironment(value contracts.NetworkEnvironment) error {
	hosts := map[string]netip.Addr{}
	for host, target := range value.HostsOverrides {
		if !validEnvironmentHost(host) {
			return errors.New("NETWORK_HOST_OVERRIDE_INVALID")
		}
		name := strings.ToLower(host)
		if _, exists := hosts[name]; exists {
			return errors.New("NETWORK_HOST_OVERRIDE_DUPLICATE")
		}
		address, err := netip.ParseAddr(target)
		if err != nil {
			return errors.New("NETWORK_HOST_OVERRIDE_ADDRESS_INVALID")
		}
		hosts[name] = address
	}
	blocked := map[string]bool{"host": true, "connection": true, "keep-alive": true, "te": true, "trailer": true, "transfer-encoding": true, "upgrade": true, "content-length": true}
	headers := map[string]bool{}
	for name, values := range value.RequestHeaderOverrides {
		lower := strings.ToLower(name)
		if !httpguts.ValidHeaderFieldName(name) || blocked[lower] || strings.HasPrefix(lower, "proxy-") {
			return errors.New("NETWORK_REQUEST_HEADER_OVERRIDE_INVALID")
		}
		canonical := http.CanonicalHeaderKey(name)
		if headers[canonical] {
			return errors.New("NETWORK_REQUEST_HEADER_OVERRIDE_DUPLICATE")
		}
		headers[canonical] = true
		for _, item := range values {
			if !httpguts.ValidHeaderFieldValue(item) || textproto.TrimString(item) != item {
				return errors.New("NETWORK_REQUEST_HEADER_OVERRIDE_VALUE_INVALID")
			}
		}
	}
	return nil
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
