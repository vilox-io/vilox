package ios

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"errors"
	"sort"
	"strings"
	"time"
)

// Setup discovery includes unpaired physical CoreDevices that execution
// discovery deliberately cannot call ready. A CoreDevice identifier is an
// explicit setup target, never a guessed name, LAN endpoint or native session.
type wirelessCoreDevice struct {
	Identifier string `json:"identifier"`
	Properties struct {
		Hardware   struct{ UDID, Platform, Reality string }            `json:"hardware"`
		Connection struct{ State, PairingState, TransportType string } `json:"connection"`
		State      struct{ Name string }                               `json:"state"`
	} `json:"properties"`
}

func (p *Provider) wirelessCoreDevices(ctx context.Context) ([]wirelessCoreDevice, error) {
	raw, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"devicectl", "list", "devices", "--json-output", "/dev/stdout", "--omit-deprecated-fields-in-json"}, Timeout: 5 * time.Second})
	if err != nil {
		return nil, err
	}
	var response struct {
		Info   struct{ Outcome string } `json:"info"`
		Result struct {
			Devices []wirelessCoreDevice `json:"devices"`
		} `json:"result"`
	}
	if contracts.DecodeJSON(raw, &response) != nil || response.Info.Outcome != "success" || response.Result.Devices == nil {
		return nil, errors.New("IOS_WIRELESS_DISCOVERY_INVALID")
	}
	devices := []wirelessCoreDevice{}
	seen := map[string]bool{}
	for _, device := range response.Result.Devices {
		properties := device.Properties
		if properties.Hardware.Platform == "" || properties.Hardware.Platform == "iOS" &&
			properties.Hardware.Reality != "physical" && properties.Hardware.Reality != "simulated" {
			return nil, errors.New("IOS_WIRELESS_DISCOVERY_INVALID")
		}
		if properties.Hardware.Platform != "iOS" || properties.Hardware.Reality == "simulated" {
			continue
		}
		if !coreDeviceUUID.MatchString(device.Identifier) || seen[device.Identifier] || len(properties.State.Name) > 256 || len(devices) == 1024 {
			return nil, errors.New("IOS_WIRELESS_DISCOVERY_INVALID")
		}
		seen[device.Identifier] = true
		devices = append(devices, device)
	}
	return devices, nil
}

func selectWirelessCoreDevice(devices []wirelessCoreDevice, target string) (wirelessCoreDevice, error) {
	if coreDeviceUUID.MatchString(target) {
		for _, device := range devices {
			if device.Identifier == target {
				return device, nil
			}
		}
	}
	return wirelessCoreDevice{}, errors.New("IOS_DISCOVERED_COREDEVICE_TARGET_REQUIRED")
}

func (p *Provider) DiscoverWireless(ctx context.Context) (providers.WirelessDiscovery, error) {
	devices, err := p.wirelessCoreDevices(ctx)
	if err != nil {
		return providers.WirelessDiscovery{}, err
	}
	candidates := []contracts.WirelessCandidate{}
	for _, device := range devices {
		properties := device.Properties
		candidate := contracts.WirelessCandidate{Kind: "device", Name: properties.State.Name, Target: device.Identifier,
			HardwareID: properties.Hardware.UDID, Transport: "unknown", PairingState: "unknown", ConnectionState: "unknown"}
		switch properties.Connection.TransportType {
		case "wired":
			candidate.Transport = "usb"
		case "localNetwork":
			candidate.Transport = "network"
		}
		switch properties.Connection.PairingState {
		case "paired", "unpaired":
			candidate.PairingState = properties.Connection.PairingState
		}
		switch properties.Connection.State {
		case "connected", "disconnected":
			candidate.ConnectionState = properties.Connection.State
		}
		candidates = append(candidates, candidate)
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].Target < candidates[j].Target })
	return providers.WirelessDiscovery{Platform: "ios", Candidates: candidates, CheckedAt: store.Now()}, nil
}

func (p *Provider) PairWireless(ctx context.Context, target, code string) (providers.WirelessPairResult, error) {
	devices, err := p.wirelessCoreDevices(ctx)
	if err != nil {
		return providers.WirelessPairResult{}, err
	}
	before, err := selectWirelessCoreDevice(devices, target)
	if err != nil {
		return providers.WirelessPairResult{}, err
	}
	if code != "" {
		return providers.WirelessPairResult{}, errors.New("IOS_PAIRING_CODE_UNSUPPORTED")
	}
	if err := ctx.Err(); err != nil {
		return providers.WirelessPairResult{}, &providers.WirelessDebugError{Code: "IOS_PAIRING_NOT_DISPATCHED", Cause: err}
	}
	raw, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"devicectl", "manage", "pair", "--device", target, "--json-output", "/dev/stdout", "--omit-deprecated-fields-in-json"}, Timeout: 60 * time.Second})
	if err != nil {
		return providers.WirelessPairResult{}, err
	}
	var response struct {
		Info struct{ Outcome string } `json:"info"`
	}
	if contracts.DecodeJSON(raw, &response) != nil || response.Info.Outcome != "success" {
		return providers.WirelessPairResult{}, errors.New("devicectl pair returned an unsuccessful response")
	}
	properties := before.Properties
	udid := properties.Hardware.UDID
	if udid == "" || strings.ContainsAny(udid, " ,\t\r\n\x00") {
		return providers.WirelessPairResult{}, errors.New("devicectl pair returned an invalid UDID")
	}
	return providers.WirelessPairResult{Platform: "ios", Stage: "paired", Target: target, PairingIdentity: udid, CheckedAt: store.Now()}, nil
}

func requireWirelessCoreDevice(device wirelessCoreDevice) error {
	properties := device.Properties
	if properties.Connection.State != "connected" || properties.Connection.TransportType != "localNetwork" {
		return errors.New("IOS_WIRELESS_NOT_CONNECTED")
	}
	if properties.Connection.PairingState != "paired" || properties.Hardware.UDID == "" || strings.ContainsAny(properties.Hardware.UDID, " ,\t\r\n\x00") {
		return errors.New("IOS_WIRELESS_PAIRING_REQUIRED")
	}
	return nil
}

func (p *Provider) ConnectWirelessDebug(ctx context.Context, target string) (providers.WirelessDebugConnection, error) {
	devices, err := p.wirelessCoreDevices(ctx)
	if err != nil {
		return providers.WirelessDebugConnection{}, err
	}
	before, err := selectWirelessCoreDevice(devices, target)
	if err != nil {
		return providers.WirelessDebugConnection{}, err
	}
	// Apple manages network activation. Pair success or a USB tunnel cannot
	// substitute for a currently connected wireless CoreDevice readback.
	if err := requireWirelessCoreDevice(before); err != nil {
		return providers.WirelessDebugConnection{}, err
	}
	identity := "ios:" + before.Properties.Hardware.UDID
	report, err := p.Discover(ctx)
	if err != nil {
		return providers.WirelessDebugConnection{}, err
	}
	return providers.WirelessDebugConnection{Discovery: report, Identity: identity}, nil
}
