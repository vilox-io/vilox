package network

import (
	"errors"
	"net/http"
	"net/netip"
	"net/textproto"
	"path/filepath"
	"strings"

	"github.com/vilox-io/vilox/sdk/types"
	"golang.org/x/net/http/httpguts"
)

func ValidEnvironmentHost(host string) bool {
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

// ValidRequestHeaderOverrideName reports whether an outgoing request-header
// override may set or delete name. Hop-by-hop and framing headers, Host, and
// proxy headers are reserved and must retain their captured values.
func ValidRequestHeaderOverrideName(name string) bool {
	lower := strings.ToLower(name)
	if !httpguts.ValidHeaderFieldName(name) || strings.HasPrefix(lower, "proxy-") {
		return false
	}
	switch lower {
	case "host", "connection", "keep-alive", "te", "trailer", "transfer-encoding", "upgrade", "content-length":
		return false
	default:
		return true
	}
}

// ValidateNetworkEnvironment is the standalone validation form of the capture
// environment contract. It is part of the public codec surface so plugins can
// reject invalid overrides before they reach a workspace.
func ValidateNetworkEnvironment(value types.NetworkEnvironment) error {
	if len(value.UpstreamCAs) > types.MaxUpstreamCAs {
		return errors.New("NETWORK_UPSTREAM_CA_LIMIT_EXCEEDED")
	}
	seenCAs := map[string]bool{}
	for _, path := range value.UpstreamCAs {
		if !filepath.IsAbs(path) || seenCAs[path] {
			return errors.New("NETWORK_UPSTREAM_CA_PATH_INVALID")
		}
		seenCAs[path] = true
	}
	hosts := map[string]bool{}
	for host, target := range value.HostsOverrides {
		if !ValidEnvironmentHost(host) {
			return errors.New("NETWORK_HOST_OVERRIDE_INVALID")
		}
		name := strings.ToLower(host)
		if hosts[name] {
			return errors.New("NETWORK_HOST_OVERRIDE_DUPLICATE")
		}
		if _, err := netip.ParseAddr(target); err != nil {
			return errors.New("NETWORK_HOST_OVERRIDE_ADDRESS_INVALID")
		}
		hosts[name] = true
	}
	headers := map[string]bool{}
	for name, values := range value.RequestHeaderOverrides {
		if !ValidRequestHeaderOverrideName(name) {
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
