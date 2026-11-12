package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"errors"
)

func (a *Authority) wirelessDebugger(platform string) (providers.WirelessDebugger, error) {
	debugger, ok := a.providers[platform].(providers.WirelessDebugger)
	if !ok {
		return nil, errors.New("WIRELESS_DEBUG_PLATFORM_UNAVAILABLE")
	}
	return debugger, nil
}

func (a *Authority) DiscoverWireless(ctx context.Context, platform string) (contracts.WirelessDiscovery, error) {
	debugger, err := a.wirelessDebugger(platform)
	if err != nil {
		return contracts.WirelessDiscovery{}, err
	}
	return debugger.DiscoverWireless(ctx)
}

func wirelessDebugError(request string, err error) error {
	if err == nil {
		return nil
	}
	var failure *providers.WirelessDebugError
	if errors.As(err, &failure) {
		settlement := "rejected_before_effect"
		if failure.Dispatched {
			settlement = "effects_unknown"
		}
		return &Error{Code: failure.Code, InputID: request, Settlement: settlement, NotAdmitted: !failure.Dispatched, Cause: err}
	}
	return err
}

func (a *Authority) PairWireless(ctx context.Context, request, platform, target, code string) (contracts.WirelessPairResult, error) {
	debugger, err := a.wirelessDebugger(platform)
	if err != nil {
		return contracts.WirelessPairResult{}, err
	}
	pairer, ok := debugger.(providers.WirelessPairer)
	if !ok {
		return contracts.WirelessPairResult{}, errors.New("WIRELESS_PAIRING_PLATFORM_UNSUPPORTED")
	}
	result, err := pairer.PairWireless(ctx, target, code)
	return result, wirelessDebugError(request, err)
}

func (a *Authority) ConnectWirelessDebug(ctx context.Context, request, platform, target string) (contracts.WirelessConnectResult, error) {
	debugger, err := a.wirelessDebugger(platform)
	if err != nil {
		return contracts.WirelessConnectResult{}, err
	}
	// Serialize publication with normal inventory. This changes presence only;
	// existing holds, native bindings and uncertain input fences remain intact.
	if err = a.discovery.LockContext(ctx); err != nil {
		return contracts.WirelessConnectResult{}, err
	}
	defer a.discovery.Unlock()
	connection, err := debugger.ConnectWirelessDebug(ctx, target)
	if err != nil {
		return contracts.WirelessConnectResult{}, wirelessDebugError(request, err)
	}
	failed := func(err error) (contracts.WirelessConnectResult, error) {
		return contracts.WirelessConnectResult{}, &Error{Code: "WIRELESS_INVENTORY_UNCONFIRMED", InputID: request, Settlement: "effects_unknown", Cause: err}
	}
	if err = a.publishInventory(ctx, discoveryResult{platform: platform, report: connection.Discovery}, nil); err != nil {
		return failed(err)
	}
	devices, err := a.List(ctx, false)
	if err != nil {
		return failed(err)
	}
	for _, device := range devices {
		if device.Platform == platform && device.PlatformIdentityRef == connection.Identity {
			return contracts.WirelessConnectResult{Platform: platform, Stage: "debug_connected", Target: target, Device: device, Transport: "network", CheckedAt: store.Now()}, nil
		}
	}
	return failed(errors.New("WIRELESS_HARDWARE_NOT_PUBLISHED"))
}
