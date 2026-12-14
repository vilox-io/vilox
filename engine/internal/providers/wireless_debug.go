package providers

import (
	"context"
	"github.com/vilox-io/vilox/engine/contracts"
	"net"
	"net/netip"
	"strconv"
)

// WirelessDebugger manages first platform debug access, not a prepared native
// execution session. Each platform preserves its own trust/transport semantics.
type WirelessDiscovery struct {
	Platform   string                        `json:"platform"`
	Candidates []contracts.WirelessCandidate `json:"candidates"`
	CheckedAt  string                        `json:"checkedAt"`
}

type WirelessDebugger interface {
	DiscoverWireless(context.Context) (WirelessDiscovery, error)
	ConnectWirelessDebug(context.Context, string) (WirelessDebugConnection, error)
}

// WirelessPairer exists only where the official platform exposes pairing.
// HDC's device-side authorization is not a synthetic host pairing operation.
type WirelessPairResult struct {
	Platform        string
	Stage           string
	Target          string
	PairingIdentity string
	CheckedAt       string
}

type WirelessPairer interface {
	PairWireless(context.Context, string, string) (WirelessPairResult, error)
}

type WirelessDebugConnection struct {
	Discovery Discovery
	Identity  string
}

// WirelessNetworkAddress requires an explicit remote endpoint. A local
// emulator or USB serial is never evidence of a wireless carrier.
func WirelessNetworkAddress(address string) bool {
	host, port, err := net.SplitHostPort(address)
	n, numberErr := strconv.ParseUint(port, 10, 16)
	ip, addressErr := netip.ParseAddr(host)
	if err != nil || numberErr != nil || n == 0 || strconv.FormatUint(n, 10) != port || addressErr != nil {
		return false
	}
	// A zone selects the interface for a link-local IPv6 endpoint.
	if ip.Zone() != "" && (ip.Is4In6() || !ip.IsLinkLocalUnicast()) {
		return false
	}
	ip = ip.Unmap()
	return !ip.IsUnspecified() && !ip.IsLoopback() && !ip.IsMulticast()
}

// WirelessDebugError never includes command output or the ephemeral pair code.
// Dispatched means the command may have changed platform trust/connectivity;
// failure cannot authorize automatic replay, even when no native input exists.
type WirelessDebugError struct {
	Code       string
	Dispatched bool
	Cause      error
}

func (e *WirelessDebugError) Error() string { return e.Code }
func (e *WirelessDebugError) Unwrap() error { return e.Cause }
