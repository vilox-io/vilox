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
		return nil, &providers.CodedCause{Code: "IOS_WIRELESS_DISCOVERY_UNCONFIRMED", Cause: err}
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

func (p *Provider) DiscoverWireless(ctx context.Context) (contracts.WirelessDiscovery, error) {
	devices, err := p.wirelessCoreDevices(ctx)
	if err != nil {
		return contracts.WirelessDiscovery{}, err
	}
	candidates := []contracts.WirelessCandidate{}
	for _, device := range devices {
		properties := device.Properties
		candidate := contracts.WirelessCandidate{Kind: "device", Name: properties.State.Name, Target: device.Identifier,
			Transport: "unknown", PairingState: "unknown", ConnectionState: "unknown"}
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
	return contracts.WirelessDiscovery{Platform: "ios", Candidates: candidates, CheckedAt: store.Now()}, nil
}

func (p *Provider) PairWireless(ctx context.Context, target, code string) (contracts.WirelessPairResult, error) {
	devices, err := p.wirelessCoreDevices(ctx)
	if err != nil {
		return contracts.WirelessPairResult{}, err
	}
	before, err := selectWirelessCoreDevice(devices, target)
	if err != nil {
		return contracts.WirelessPairResult{}, err
	}
	if code != "" {
		return contracts.WirelessPairResult{}, errors.New("IOS_PAIRING_CODE_UNSUPPORTED")
	}
	if err := ctx.Err(); err != nil {
		return contracts.WirelessPairResult{}, &providers.WirelessDebugError{Code: "IOS_PAIRING_NOT_DISPATCHED", Cause: err}
	}
	failed := func(err error) (contracts.WirelessPairResult, error) {
		return contracts.WirelessPairResult{}, &providers.WirelessDebugError{Code: "IOS_PAIRING_UNCONFIRMED", Dispatched: true, Cause: err}
	}
	raw, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"devicectl", "manage", "pair", "--device", target, "--json-output", "/dev/stdout", "--omit-deprecated-fields-in-json"}, Timeout: 60 * time.Second})
	if err != nil {
		return failed(err)
	}
	var response struct {
		Info struct{ Outcome string } `json:"info"`
	}
	if contracts.DecodeJSON(raw, &response) != nil || response.Info.Outcome != "success" {
		return failed(errors.New("IOS_PAIRING_COMMAND_UNCONFIRMED"))
	}
	devices, err = p.wirelessCoreDevices(ctx)
	if err != nil {
		return failed(err)
	}
	after, err := selectWirelessCoreDevice(devices, target)
	if err != nil {
		return failed(err)
	}
	properties := after.Properties
	udid := properties.Hardware.UDID
	if udid == "" || strings.ContainsAny(udid, " ,\t\r\n\x00") || properties.Connection.PairingState != "paired" ||
		before.Properties.Hardware.UDID != "" && before.Properties.Hardware.UDID != udid {
		return failed(errors.New("IOS_PAIRING_READBACK_UNCONFIRMED"))
	}
	return contracts.WirelessPairResult{Platform: "ios", Stage: "paired", Target: target, PairingIdentity: udid, CheckedAt: store.Now()}, nil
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
	matched := false
	for _, device := range report.Devices {
		if device.PlatformIdentityRef == identity && device.Kind == "physical" {
			for _, carrier := range device.Presence.Carriers {
				matched = matched || carrier.DebugTarget == device.DebugTarget && carrier.Kind == "wifi" && carrier.State == "available"
			}
		}
	}
	if !matched {
		return providers.WirelessDebugConnection{}, errors.New("IOS_WIRELESS_CARRIER_UNCONFIRMED")
	}
	devices, err = p.wirelessCoreDevices(ctx)
	if err != nil {
		return providers.WirelessDebugConnection{}, err
	}
	after, err := selectWirelessCoreDevice(devices, target)
	if err != nil || after.Properties.Hardware.UDID != before.Properties.Hardware.UDID {
		return providers.WirelessDebugConnection{}, errors.New("IOS_WIRELESS_IDENTITY_CHANGED_OR_UNCONFIRMED")
	}
	if err := requireWirelessCoreDevice(after); err != nil {
		return providers.WirelessDebugConnection{}, err
	}
	return providers.WirelessDebugConnection{Discovery: report, Identity: identity}, nil
}
