package providers

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"errors"
	"net"
	"runtime"
	"regexp"
	"sort"
	"strings"
	"time"
)

type coreDevice struct {
	Properties struct {
		Hardware struct {
			UDID              string `json:"udid"`
			Reality           string `json:"reality"`
			MarketingName     string `json:"marketingName"`
			Platform          string `json:"platform"`
			SupportedCPUTypes []struct {
				Type    uint64 `json:"type"`
				Subtype uint64 `json:"subtype"`
			} `json:"supportedCPUTypes"`
		} `json:"hardware"`
		Connection struct {
			State                 string `json:"state"`
			PairingState          string `json:"pairingState"`
			TransportType         string `json:"transportType"`
			TunnelIPAddressString string `json:"tunnelIPAddressString"`
		} `json:"connection"`
		Software struct {
			OSVersionNumber struct {
				StringValue string `json:"stringValue"`
			} `json:"osVersionNumber"`
		} `json:"software"`
		State struct {
			Name string `json:"name"`
		} `json:"state"`
	} `json:"properties"`
}

const IOSSimulatorPrefix = "ios:simulator:"

var simulatorUUID = regexp.MustCompile(`^[0-9A-F]{8}-[0-9A-F]{4}-[0-9A-F]{4}-[0-9A-F]{4}-[0-9A-F]{12}$`)

func IOSSimulatorUDID(identity string) (string, bool) {
	if !strings.HasPrefix(identity, IOSSimulatorPrefix) {
		return "", false
	}
	id := strings.TrimPrefix(identity, IOSSimulatorPrefix)
	return id, simulatorUUID.MatchString(id)
}

func DiscoverIOS(ctx context.Context, tool string) (Discovery, error) {
	type coreResult struct {
		devices []coreDevice
		err     error
	}
	type simResult struct {
		devices []contracts.Device
		err     error
	}
	type usbResult struct {
		devices map[string]bool
		err     error
	}
	coreChannel := make(chan coreResult, 1)
	simChannel := make(chan simResult, 1)
	usbChannel := make(chan usbResult, 1)
	go func() { devices, err := coreIOSInventory(ctx, tool); coreChannel <- coreResult{devices, err} }()
	go func() { devices, err := DiscoverIOSSimulators(ctx, tool); simChannel <- simResult{devices, err} }()
	go func() { devices, err := iosUSBPresence(ctx); usbChannel <- usbResult{devices, err} }()
	core, sim, usb := <-coreChannel, <-simChannel, <-usbChannel
	result := Discovery{Devices: []contracts.Device{}, CompletedKinds: []string{}, Failures: []DiscoveryFailure{}}
	if core.err != nil {
		result.Failures = append(result.Failures, DiscoveryFailure{Kind: "physical", Code: "IOS_PLATFORM_INVENTORY_UNCONFIRMED"})
	} else {
		result.Devices = append(result.Devices, physicalIOSDevices(core.devices, usb.devices)...)
		if usb.err == nil {
			result.CompletedKinds = append(result.CompletedKinds, "physical")
		}
	}
	if usb.err != nil {
		result.Failures = append(result.Failures, DiscoveryFailure{Kind: "physical", Code: "IOS_USB_INVENTORY_UNCONFIRMED"})
	}
	if sim.err != nil {
		result.Failures = append(result.Failures, DiscoveryFailure{Kind: "simulator", Code: "IOS_SIMULATOR_INVENTORY_UNCONFIRMED"})
	} else {
		result.CompletedKinds = append(result.CompletedKinds, "simulator")
		for _, device := range sim.devices {
			for _, metadata := range core.devices {
				if metadata.Properties.Hardware.Platform == "iOS" && metadata.Properties.Hardware.Reality == "simulated" && metadata.Properties.Hardware.UDID == device.DebugTarget {
					device.Architectures = coreArchitectures(metadata)
				}
			}
			result.Devices = append(result.Devices, device)
		}
	}
	return result, nil
}

// CoreDevice keeps paired devices after unplugging and may leave a genuinely
// attached phone's execution tunnel disconnected. USB presence is an independent
// fact; discovery does not wake every paired device just to make it enumerable.
func iosUSBPresence(ctx context.Context) (map[string]bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	mux, raw, stop, err := OpenIOSMux(ctx)
	if err != nil {
		return nil, err
	}
	defer stop()
	defer raw.Close()
	devices, err := ReadIOSMuxDevices(mux)
	if err != nil {
		return nil, err
	}
	result := map[string]bool{}
	for _, device := range devices {
		if device.Properties.ConnectionType == "USB" {
			result[device.Properties.SerialNumber] = true
		}
	}
	return result, nil
}

func coreArchitectures(device coreDevice) []string {
	result := []string{}
	seen := map[string]bool{}
	for _, value := range device.Properties.Hardware.SupportedCPUTypes {
		name := ""
		switch value.Type {
		case 0x100000c:
			if value.Subtype&0x00ffffff == 2 {
				name = "arm64e"
			} else if value.Subtype&0x00ffffff <= 1 {
				name = "arm64"
			}
		case 0x1000007:
			name = "x86_64"
		}
		if name != "" && !seen[name] {
			result = append(result, name)
			seen[name] = true
		}
	}
	sort.Strings(result)
	return result
}

// Simulator architecture is the host architecture. On arm64 Macs, the simulator
// runs arm64; on x86_64 Macs, it runs x86_64. Both architectures are listed
// because the delivery artifact is universal.
func simulatorArchitectures() []string {
	switch runtime.GOARCH {
	case "arm64":
		return []string{"arm64", "x86_64"}
	default:
		return []string{"x86_64"}
	}
}

func DiscoverIOSSimulators(ctx context.Context, tool string) ([]contracts.Device, error) {
	raw, err := Run(ctx, Command{Tool: tool, Args: []string{"simctl", "list", "devices", "booted", "--json"}, Timeout: 3 * time.Second})
	if err != nil {
		return nil, err
	}
	var response struct {
		Devices map[string][]struct {
			UDID      string `json:"udid"`
			Name      string `json:"name"`
			State     string `json:"state"`
			Available *bool  `json:"isAvailable"`
		} `json:"devices"`
	}
	if contracts.DecodeJSON(raw, &response) != nil || response.Devices == nil {
		return nil, errors.New("IOS_SIMULATOR_INVENTORY_UNCONFIRMED")
	}
	result := []contracts.Device{}
	seen := map[string]bool{}
	for runtimeName, devices := range response.Devices {
		if !strings.HasPrefix(runtimeName, "com.apple.CoreSimulator.SimRuntime.iOS-") {
			continue
		}
		for _, value := range devices {
			if !simulatorUUID.MatchString(value.UDID) || value.State == "" || value.Available == nil || seen[value.UDID] {
				return nil, errors.New("IOS_SIMULATOR_IDENTITY_UNCONFIRMED")
			}
			seen[value.UDID] = true
			if value.State != "Booted" || !*value.Available {
				continue
			}
			version := strings.ReplaceAll(strings.TrimPrefix(runtimeName, "com.apple.CoreSimulator.SimRuntime.iOS-"), "-", ".")
			result = append(result, contracts.Device{Platform: "ios", Kind: "simulator", Architectures: simulatorArchitectures(), PlatformIdentityRef: IOSSimulatorPrefix + value.UDID, DebugTarget: value.UDID,
				Model: value.Name + " Simulator", OSVersion: version, Epoch: "1",
				Presence:  contracts.DevicePresence{Carriers: []contracts.DeviceCarrier{{DebugTarget: value.UDID, Kind: "local", State: "available"}}},
				Readiness: map[string]contracts.Readiness{"debug": {Status: "unknown", Basis: "selected CoreSimulator is booted; native XCTest preparation is separate"}}, Capabilities: map[string]contracts.Capability{}})
		}
	}
	return result, nil
}

func VerifyIOSSimulator(ctx context.Context, tool string, d contracts.Device) error {
	id, ok := IOSSimulatorUDID(d.PlatformIdentityRef)
	if !ok || d.Platform != "ios" || d.Kind != "simulator" || d.DebugTarget != id {
		return errors.New("IOS_SIMULATOR_TARGET_IDENTITY_REQUIRED")
	}
	devices, err := DiscoverIOSSimulators(ctx, tool)
	if err != nil {
		return err
	}
	for _, current := range devices {
		if current.PlatformIdentityRef == d.PlatformIdentityRef && current.DebugTarget == id && (d.OSVersion == "" || d.OSVersion == current.OSVersion) {
			return nil
		}
	}
	return errors.New("IOS_SELECTED_SIMULATOR_NOT_BOOTED")
}

func VerifyIOSNativeRuntime(expected, reported contracts.Device) error {
	if expected.Platform != "ios" || reported.Platform != "ios" {
		return errors.New("IOS_NATIVE_RUNTIME_PLATFORM_MISMATCH")
	}
	_, simulator := IOSSimulatorUDID(expected.PlatformIdentityRef)
	if strings.HasPrefix(expected.PlatformIdentityRef, IOSSimulatorPrefix) || strings.HasPrefix(reported.PlatformIdentityRef, IOSSimulatorPrefix) {
		if !simulator || expected.Kind != "simulator" || reported.Kind != "simulator" || reported.Platform != "ios" || reported.PlatformIdentityRef != expected.PlatformIdentityRef {
			return errors.New("IOS_SIMULATOR_NATIVE_IDENTITY_MISMATCH")
		}
	}
	if expected.Kind != "physical" && expected.Kind != "simulator" || reported.Kind != expected.Kind {
		return errors.New("IOS_NATIVE_RUNTIME_KIND_MISMATCH")
	}
	if len(expected.Architectures) > 0 {
		matched := false
		for _, actual := range reported.Architectures {
			for _, supported := range expected.Architectures {
				if actual == supported {
					matched = true
				}
			}
		}
		if !matched {
			return errors.New("IOS_NATIVE_RUNTIME_ABI_MISMATCH")
		}
	}
	return nil
}

func coreIOSInventory(ctx context.Context, tool string) ([]coreDevice, error) {
	raw, err := Run(ctx, Command{Tool: tool, Args: []string{"devicectl", "list", "devices", "--json-output", "/dev/stdout", "--omit-deprecated-fields-in-json"}, Timeout: 3 * time.Second})
	if err != nil {
		return nil, err
	}
	var response struct {
		Result struct {
			Devices []coreDevice `json:"devices"`
		} `json:"result"`
	}
	if contracts.DecodeJSON(raw, &response) != nil || response.Result.Devices == nil {
		return nil, errors.New("IOS_PLATFORM_INVENTORY_UNCONFIRMED")
	}
	for _, device := range response.Result.Devices {
		value := device.Properties
		if value.Hardware.Platform != "iOS" {
			if value.Hardware.Platform == "" {
				return nil, errors.New("IOS_PLATFORM_INVENTORY_UNCONFIRMED")
			}
			continue
		}
		if value.Hardware.Reality == "" || value.Hardware.UDID == "" || value.Connection.State == "" {
			return nil, errors.New("IOS_PLATFORM_INVENTORY_UNCONFIRMED")
		}
		if value.Hardware.Reality != "physical" && value.Hardware.Reality != "simulated" || strings.ContainsAny(value.Hardware.UDID, " ,\t\r\n") {
			return nil, errors.New("IOS_PLATFORM_INVENTORY_UNCONFIRMED")
		}
	}
	return response.Result.Devices, nil
}

func iosCarrierKind(transport string) string {
	switch transport {
	case "wired":
		return "usb"
	case "localNetwork":
		return "wifi"
	default:
		return "platform"
	}
}

func physicalIOSDevices(devices []coreDevice, usb map[string]bool) []contracts.Device {
	result := []contracts.Device{}
	for _, device := range devices {
		value := device.Properties
		if value.Hardware.Platform != "iOS" || value.Hardware.Reality != "physical" || value.Connection.State != "connected" && !usb[value.Hardware.UDID] {
			continue
		}
		id := value.Hardware.UDID
		if id == "" || strings.ContainsAny(id, " ,\r\n") {
			continue
		}
		state := "needs_setup"
		if value.Connection.PairingState == "paired" && value.Connection.State == "connected" {
			state = "unknown"
		}
		kind := "platform"
		basis := "Apple 执行连接当前未连接。"
		if value.Connection.State == "connected" {
			kind = iosCarrierKind(value.Connection.TransportType)
			switch kind {
			case "usb":
				basis = "Apple 当前执行连接：USB。"
			case "wifi":
				basis = "Apple 当前执行连接：无线。"
			default:
				basis = "Apple 当前执行载体类型待确认。"
			}
		}
		if usb[id] {
			basis += " 已检测到 USB 硬件；这不表示 Apple 正通过 USB 执行。"
		}
		carrierState := "available"
		if state == "needs_setup" {
			carrierState = "needs_setup"
		}
		result = append(result, contracts.Device{Platform: "ios", Kind: "physical", Architectures: coreArchitectures(device), PlatformIdentityRef: "ios:" + id, DebugTarget: id, Model: value.Hardware.MarketingName, OSVersion: value.Software.OSVersionNumber.StringValue, Epoch: "1", Presence: contracts.DevicePresence{Basis: basis, Carriers: []contracts.DeviceCarrier{{DebugTarget: id, Kind: kind, State: carrierState}}}, Readiness: map[string]contracts.Readiness{"debug": {Status: state, Basis: basis}}, Capabilities: map[string]contracts.Capability{}})
	}
	return result
}

// CoreDevice reports the actual per-device tunnel. No guessed LAN endpoint,
// DNS fallback or search across another device is used for native setup.
func IOSControlEndpoint(ctx context.Context, tool, udid string) (string, error) {
	endpoint, _, err := IOSControlRoute(ctx, tool, udid)
	return endpoint, err
}

// Endpoint and carrier come from the same exact CoreDevice observation.
func IOSControlRoute(ctx context.Context, tool, udid string) (string, contracts.DeviceCarrier, error) {
	raw, err := Run(ctx, Command{Tool: tool, Args: []string{"devicectl", "device", "info", "details", "--device", udid, "--json-output", "/dev/stdout", "--omit-deprecated-fields-in-json"}, Timeout: 5 * time.Second})
	if err != nil {
		return "", contracts.DeviceCarrier{}, err
	}
	var response struct {
		Result coreDevice `json:"result"`
	}
	if json.Unmarshal(raw, &response) != nil {
		return "", contracts.DeviceCarrier{}, errors.New("IOS_DEVICE_ROUTE_UNCONFIRMED")
	}
	d := response.Result.Properties
	ip := net.ParseIP(d.Connection.TunnelIPAddressString)
	if d.Hardware.Platform != "iOS" || d.Hardware.Reality != "physical" || d.Hardware.UDID != udid || d.Connection.State != "connected" || d.Connection.PairingState != "paired" || ip == nil || ip.IsUnspecified() || ip.IsLoopback() {
		return "", contracts.DeviceCarrier{}, errors.New("IOS_DEVICE_ROUTE_UNCONFIRMED")
	}
	return "http://" + net.JoinHostPort(ip.String(), "37191"), contracts.DeviceCarrier{DebugTarget: udid, Kind: iosCarrierKind(d.Connection.TransportType), State: "available"}, nil
}
