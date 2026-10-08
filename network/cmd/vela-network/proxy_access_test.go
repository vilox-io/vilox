package main

import (
	"net"
	"testing"
)

func TestProxyListenerPreservesRequestedIPFamily(t *testing.T) {
	for _, requested := range []string{"0.0.0.0", "127.0.0.1", "::1"} {
		t.Run(requested, func(t *testing.T) {
			listener, err := listenProxy(net.JoinHostPort(requested, "0"))
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			actual := listener.Addr().(*net.TCPAddr)
			if actual.IP.String() != requested || actual.Port == 0 {
				t.Fatalf("requested %s, published %s", requested, actual)
			}
		})
	}
}
