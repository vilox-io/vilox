package ios

import (
	"context"
	"dev.vilox/engine/internal/proxyroute"
	"testing"
)

func TestProxyAbsenceSupportsOnlyDirectDescriptor(t *testing.T) {
	p := &Provider{}
	if proof, err := p.ConfirmProxyRouteAbsent(context.Background(), proxyroute.Route{Kind: "direct"}); err != nil || proof == "" {
		t.Fatal(proof, err)
	}
	if proof, err := p.ConfirmProxyRouteAbsent(context.Background(), proxyroute.Route{Kind: "reverse"}); err == nil || proof != "" {
		t.Fatal("iOS reverse silently accepted", proof, err)
	}
}
