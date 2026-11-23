package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
	"maps"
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
	// iOS native carriers are owned by Apple CoreDevice: the Engine cannot
	// select or switch them, so this is an explicit platform fact, not a retry.
	if current.Platform == "ios" {
		return current, errors.New("WIRELESS_DISCOVERY_UNSUPPORTED")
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
	record, err := a.runPreparation(ctx, device, providers.Preparation{WorkspaceID: workspace}, "wireless", parameters, false, &d)
	return record.CandidateDevice, err
}
