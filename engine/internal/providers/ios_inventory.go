package providers

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"time"
)

type coreDevice struct {
	Properties struct {
		Hardware struct {
			UDID          string `json:"udid"`
			Reality       string `json:"reality"`
			MarketingName string `json:"marketingName"`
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

func DiscoverIOS(ctx context.Context, tool string) ([]contracts.Device, error) {
	raw, err := Run(ctx, Command{Tool: tool, Args: []string{"devicectl", "list", "devices", "--json-output", "/dev/stdout", "--omit-deprecated-fields-in-json"}, Timeout: 3 * time.Second})
	if err != nil {
		return nil, err
	}
	var response struct {
		Result struct {
			Devices []coreDevice `json:"devices"`
		} `json:"result"`
	}
	if json.Unmarshal(raw, &response) != nil || response.Result.Devices == nil {
		return nil, errors.New("IOS_PLATFORM_INVENTORY_UNCONFIRMED")
	}
	result := []contracts.Device{}
	for _, device := range response.Result.Devices {
		value := device.Properties
		if value.Hardware.Reality == "" || value.Hardware.UDID == "" || value.Connection.State == "" {
			return nil, errors.New("IOS_PLATFORM_INVENTORY_UNCONFIRMED")
		}
		if value.Hardware.Reality != "physical" || value.Connection.State != "connected" {
			continue
		}
		id := value.Hardware.UDID
		if id == "" || strings.ContainsAny(id, " ,\r\n") {
			return nil, errors.New("IOS_HARDWARE_IDENTITY_UNCONFIRMED")
		}
		state := "needs_setup"
		if value.Connection.PairingState == "paired" {
			state = "unknown"
		}
		kind := "platform"
		switch value.Connection.TransportType {
		case "wired":
			kind = "usb"
		case "wireless":
			kind = "wifi"
		}
		carrierState := "available"
		if state == "needs_setup" {
			carrierState = "needs_setup"
		}
		result = append(result, contracts.Device{Platform: "ios", PlatformIdentityRef: "ios:" + id, DebugTarget: id, Model: value.Hardware.MarketingName, OSVersion: value.Software.OSVersionNumber.StringValue, Epoch: "1", Presence: contracts.DevicePresence{Carriers: []contracts.DeviceCarrier{{DebugTarget: id, Kind: kind, State: carrierState}}}, Readiness: map[string]contracts.Readiness{"debug": {Status: state, Basis: "current CoreDevice physical connection observed; execution requires native preparation"}}, Capabilities: map[string]contracts.Capability{}})
	}
	return result, nil
}

// CoreDevice reports the actual per-device tunnel. No guessed LAN endpoint,
// DNS fallback or search across another device is used for native setup.
func IOSControlEndpoint(ctx context.Context, tool, udid string) (string, error) {
	raw, err := Run(ctx, Command{Tool: tool, Args: []string{"devicectl", "device", "info", "details", "--device", udid, "--json-output", "/dev/stdout", "--omit-deprecated-fields-in-json"}, Timeout: 5 * time.Second})
	if err != nil {
		return "", err
	}
	var response struct {
		Result coreDevice `json:"result"`
	}
	if json.Unmarshal(raw, &response) != nil {
		return "", errors.New("IOS_DEVICE_ROUTE_UNCONFIRMED")
	}
	d := response.Result.Properties
	ip := net.ParseIP(d.Connection.TunnelIPAddressString)
	if d.Hardware.UDID != udid || d.Connection.State != "connected" || d.Connection.PairingState != "paired" || ip == nil || ip.IsUnspecified() || ip.IsLoopback() {
		return "", errors.New("IOS_DEVICE_ROUTE_UNCONFIRMED")
	}
	return "https://" + net.JoinHostPort(ip.String(), "37191"), nil
}
