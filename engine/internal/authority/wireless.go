package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
	"maps"
	"strings"
)

// discoveredWirelessCarrier selects the network carrier the Engine itself
// discovered for this exact device identity. Callers never supply an IP/port:
// the carrier is a replaceable transport of the same hardware identity, so its
// endpoint comes from current discovery and may change between switches.
func discoveredWirelessCarrier(d contracts.Device) (string, error) {
	selected := ""
	for _, carrier := range d.Presence.Carriers {
		if (carrier.Kind != "wifi" && carrier.Kind != "network") || carrier.State != "available" || carrier.DebugTarget == "" {
			continue
		}
		if !providers.WirelessNetworkAddress(carrier.DebugTarget) {
			continue
		}
		if selected != "" && selected != carrier.DebugTarget {
			return "", errors.New("WIRELESS_CARRIER_AMBIGUOUS")
		}
		selected = carrier.DebugTarget
	}
	if selected == "" {
		return "", errors.New("WIRELESS_CARRIER_NOT_DISCOVERED")
	}
	return selected, nil
}

func (a *Authority) ConnectWireless(ctx context.Context, workspace, device string) (contracts.Device, error) {
	current, err := a.Device(ctx, device)
	if err != nil {
		return contracts.Device{}, err
	}
	if current.Platform == "ios" {
		return a.connectWirelessIOS(ctx, workspace, current)
	}
	if _, ok := a.providers[current.Platform].(providers.WirelessDebugger); !ok {
		return current, errors.New("WIRELESS_DISCOVERY_UNSUPPORTED")
	}
	// The inventory may predate the network carrier. Refresh this exact device
	// through the formal discovery lock before selecting; the refresh records
	// presence only and never selects, retires or settles anything.
	if _, carrierErr := discoveredWirelessCarrier(current); carrierErr != nil && carrierErr.Error() == "WIRELESS_CARRIER_NOT_DISCOVERED" {
		if _, err := a.List(ctx, true, device); err != nil {
			return current, err
		}
	}
	lock := a.lane(device)
	lock.Lock()
	d, err := a.Device(ctx, device)
	if err != nil {
		lock.Unlock()
		return contracts.Device{}, err
	}
	address, err := discoveredWirelessCarrier(d)
	if err != nil {
		lock.Unlock()
		return d, err
	}
	source, err := a.completedPreparationBinding(ctx, d)
	lock.Unlock()
	if err != nil {
		return d, err
	}
	// The existing binding is a prerequisite; a switch records its own independent resource owner.
	// It does not install or rotate native credentials.
	// The carrier changes; the executor's frozen App scope and configuration do not.
	parameters := maps.Clone(source.Parameters)
	parameters["address"] = address
	parameters["binding"] = maps.Clone(source.BindingProof)
	record, err := a.runPreparation(ctx, device, providers.Preparation{WorkspaceID: workspace}, "wireless", parameters, &d)
	return record.CandidateDevice, err
}

func iosWirelessIdentity(d contracts.Device) string {
	if id, ok := strings.CutPrefix(d.PlatformIdentityRef, "ios:"); ok && id != "" {
		return id
	}
	return d.DebugTarget
}

// selectIOSWirelessCandidate chooses one currently paired local-network
// CoreDevice entry for this exact Apple hardware identity. The callable target
// and the hardware UDID differ on CoreDevice, so matching uses both.
func selectIOSWirelessCandidate(d contracts.Device, discovery contracts.WirelessDiscovery) (contracts.WirelessCandidate, error) {
	identity := iosWirelessIdentity(d)
	selected := contracts.WirelessCandidate{}
	for _, candidate := range discovery.Candidates {
		if candidate.Transport != "network" || candidate.PairingState != "paired" {
			continue
		}
		matched := candidate.HardwareID != "" && candidate.HardwareID == identity ||
			candidate.Target == identity || candidate.Target == d.DebugTarget || candidate.Target == d.PlatformIdentityRef
		if !matched {
			continue
		}
		if selected.Target != "" && selected.Target != candidate.Target {
			return contracts.WirelessCandidate{}, errors.New("WIRELESS_DEVICE_NOT_FOUND")
		}
		selected = candidate
	}
	if selected.Target == "" {
		return contracts.WirelessCandidate{}, errors.New("WIRELESS_DEVICE_NOT_FOUND")
	}
	return selected, nil
}

func (a *Authority) connectWirelessIOS(ctx context.Context, workspace string, current contracts.Device) (contracts.Device, error) {
	if current.Kind != "physical" {
		return current, errors.New("WIRELESS_DISCOVERY_UNSUPPORTED")
	}
	debugger, ok := a.providers[current.Platform].(providers.WirelessDebugger)
	if !ok {
		return current, errors.New("WIRELESS_DISCOVERY_UNSUPPORTED")
	}
	discovery, err := debugger.DiscoverWireless(ctx)
	if err != nil {
		return current, err
	}
	candidate, err := selectIOSWirelessCandidate(current, discovery)
	if err != nil {
		return current, err
	}
	// Serialize publication with normal inventory. This observes Apple's
	// current carrier; it does not activate, pair or switch CoreDevice itself.
	if err = a.discovery.LockContext(ctx); err != nil {
		return current, err
	}
	connection, err := debugger.ConnectWirelessDebug(ctx, candidate.Target)
	if err == nil {
		err = a.publishInventory(ctx, discoveryResult{platform: current.Platform, report: connection.Discovery}, nil)
	}
	a.discovery.Unlock()
	if err != nil {
		return current, err
	}
	lock := a.lane(current.DeviceID)
	lock.Lock()
	d, err := a.Device(ctx, current.DeviceID)
	if err != nil {
		lock.Unlock()
		return contracts.Device{}, err
	}
	// The first network connection needs no native switch: Apple's CoreDevice
	// route is already the carrier. A prepared session is switched below.
	if d.PreparationID == "" {
		lock.Unlock()
		return d, nil
	}
	source, err := a.completedPreparationBinding(ctx, d)
	lock.Unlock()
	if err != nil {
		return d, err
	}
	// Apple's CoreDevice route is the carrier; the native session is replaced
	// only through the same recorded preparation owner as Android and Harmony.
	parameters := maps.Clone(source.Parameters)
	if parameters == nil {
		parameters = map[string]any{}
	}
	parameters["address"] = iosWirelessIdentity(d)
	parameters["binding"] = maps.Clone(source.BindingProof)
	record, err := a.runPreparation(ctx, current.DeviceID, providers.Preparation{WorkspaceID: workspace}, "wireless", parameters, &d)
	return record.CandidateDevice, err
}
