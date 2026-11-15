package netplane

import (
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
)

const appProxyProtocolHeader = "Vilox-App-Proxy-Protocol"

// This endpoint is supplied by the App's connect API, before proxy DNS or a
// socket dial. It must never be reported as an original kernel IP destination.
func (n *Netplane) connectAppProxy(l *listener, c *boundConn, w http.ResponseWriter, r *http.Request) {
	values := r.Header.Values(appProxyProtocolHeader)
	host, port, err := net.SplitHostPort(r.URL.Host)
	number, portErr := strconv.ParseUint(port, 10, 16)
	_, transparent := r.Header[http.CanonicalHeaderKey(transparentProtocolHeader)]
	if c.capture == nil || c.explicitProxy != nil || transparent || len(values) != 1 ||
		(values[0] != "http" && values[0] != "tls" && values[0] != "opaque") ||
		err != nil || portErr != nil || number == 0 || strconv.FormatUint(number, 10) != port ||
		host == "" || strings.ContainsAny(host, "\x00\r\n\t /\\") ||
		(!validApplicationEndpointHost(host)) {
		http.Error(w, "APP_PROXY_ENDPOINT_INVALID", http.StatusBadRequest)
		return
	}
	n.connectStream(l, c, w, r, values[0], netip.AddrPort{}, net.JoinHostPort(host, port))
}

func (t *transparentIngress) originalDestination() string {
	if t.original.IsValid() {
		return t.original.String()
	}
	return ""
}

func (t *transparentIngress) endpoint() string {
	if t.applicationEndpoint != "" {
		return t.applicationEndpoint
	}
	return t.original.String()
}

func (t *transparentIngress) endpointHost() string {
	host, _, _ := net.SplitHostPort(t.endpoint())
	return host
}

func (t *transparentIngress) endpointPort() string {
	_, port, _ := net.SplitHostPort(t.endpoint())
	return port
}

func (t *transparentIngress) addEndpointFacts(data map[string]any) {
	if t.applicationEndpoint != "" {
		data["applicationEndpoint"] = t.applicationEndpoint
	} else {
		data["originalDestination"] = t.original.String()
	}
}

func validStreamEndpoint(original, application string) bool {
	return (original != "") != (application != "")
}

func sameStreamEndpoint(original, application, otherOriginal, otherApplication string) bool {
	return validStreamEndpoint(original, application) && validStreamEndpoint(otherOriginal, otherApplication) &&
		original == otherOriginal && application == otherApplication
}

func validApplicationEndpointHost(host string) bool {
	if _, err := netip.ParseAddr(host); err == nil {
		return true
	}
	return validEnvironmentHost(host)
}
