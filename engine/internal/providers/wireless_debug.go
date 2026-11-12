package providers

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"net"
	"strconv"
)

// WirelessDebugger manages first platform debug access, not a prepared native
// execution session. Each platform preserves its own trust/transport semantics.
type WirelessDebugger interface {
	DiscoverWireless(context.Context) (contracts.WirelessDiscovery, error)
	ConnectWirelessDebug(context.Context, string) (WirelessDebugConnection, error)
}

// WirelessPairer exists only where the official platform exposes pairing.
// HDC's device-side authorization is not a synthetic host pairing operation.
type WirelessPairer interface {
	PairWireless(context.Context, string, string) (contracts.WirelessPairResult, error)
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
	ip := net.ParseIP(host)
	return err == nil && numberErr == nil && n != 0 && strconv.FormatUint(n, 10) == port &&
		ip != nil && !ip.IsUnspecified() && !ip.IsLoopback() && !ip.IsMulticast()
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
