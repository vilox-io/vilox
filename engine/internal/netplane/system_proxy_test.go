package netplane

import (
	"net/http"
	"net/netip"
	"testing"
)

func TestPinnedHostBypassesSystemProxyToLoopback(t *testing.T) {
	b := &runtimeBinding{environment: &networkEnvironment{hosts: map[string]netip.Addr{"lab.vilox.test": netip.MustParseAddr("127.0.0.1")}}}
	request, err := http.NewRequest(http.MethodPost, "https://lab.vilox.test:9443/api/login", nil)
	if err != nil {
		t.Fatal(err)
	}
	proxy, err := b.proxyForRequest(request)
	if err != nil || proxy != nil {
		t.Fatalf("pinned loopback host proxy = %v, %v; want direct", proxy, err)
	}
}
