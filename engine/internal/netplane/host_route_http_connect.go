package netplane

import (
	"net/http"
)

func (t *hostRouteIngress) roundTripHTTP(original, outgoing *http.Request) (*http.Response, error) {
	proxyForm, _ := original.Context().Value(hostRouteProxyFormKey{}).(bool)
	if !proxyForm {
		return t.transport.RoundTrip(outgoing)
	}
	// These credentials belong to the original proxy, not to the origin. The
	// shared forwarding path removes hop headers; restore only this hop's
	// original authorization. Evidence's header filter still excludes it.
	outgoing.Header["Proxy-Authorization"] = original.Header.Values("Proxy-Authorization")
	return t.transport.RoundTrip(outgoing)
}
