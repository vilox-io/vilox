package authority

import (
	"bytes"
	"context"
	"errors"
	"image/jpeg"
	"image/png"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/occupy"
	"dev.vilox/engine/internal/providers"
)

type Observation struct {
	Screenshot []byte
	Tree       []contracts.UINode
	AppID      string
}

type ActRequest struct {
	Action   string
	Selector any
	X, Y     *float64
	Text     string
	Key      string
	To       *Point
}

type Point struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

func (a *Authority) ObserveDevice(ctx context.Context, id string, tree bool) (Observation, error) {
	release, err := a.holdDeviceRead(id, "studio")
	if err != nil {
		return Observation{}, err
	}
	defer release()
	device, err := a.LiveDevice(ctx, id)
	if err != nil {
		return Observation{}, err
	}
	projection := contracts.ObservePixels
	if tree {
		projection = contracts.ObserveCombined
	}
	native, err := a.providers[device.Platform].Observe(ctx, device, projection, providers.CaptureOptions{Keyboard: true})
	if err != nil {
		return Observation{}, err
	}
	screenshot := native.Screenshot
	if len(screenshot) != 0 {
		if image, decodeErr := png.Decode(bytes.NewReader(screenshot)); decodeErr == nil {
			var encoded bytes.Buffer
			if encodeErr := jpeg.Encode(&encoded, image, &jpeg.Options{Quality: 82}); encodeErr == nil {
				screenshot = encoded.Bytes()
			}
		}
	}
	return Observation{Screenshot: screenshot, Tree: native.Tree, AppID: native.AppContext}, nil
}

func (a *Authority) ActDevice(ctx context.Context, id string, request ActRequest) error {
	release, err := a.holdDevice(id, "studio")
	if err != nil {
		return err
	}
	defer release()
	device, err := a.LiveDevice(ctx, id)
	if err != nil {
		return err
	}
	provider := a.providers[device.Platform]
	app, err := provider.AppContext(ctx, device)
	if err != nil {
		return err
	}
	params := map[string]any{"app": app, "timeoutMs": int64(30000)}
	target := map[string]any{}
	if request.Selector != nil {
		target["selector"] = request.Selector
	} else if request.X != nil && request.Y != nil {
		target["point"] = []float64{*request.X, *request.Y}
	}
	action := map[string]any{}
	switch request.Action {
	case "tap":
		action["kind"] = "tap"
	case "longPress":
		action["kind"] = "longPress"
		action["durationMs"] = int64(1500)
	case "type":
		action["kind"] = "type"
		action["text"] = request.Text
		action["mode"] = "append"
	case "key":
		action["kind"] = "key"
		action["key"] = request.Key
	case "back":
		action["kind"] = "key"
		action["key"] = "Back"
	case "home":
		action["kind"] = "key"
		action["key"] = "Home"
	case "swipe":
		action["kind"] = "swipe"
		action["direction"] = "up"
		if request.To != nil {
			action["kind"] = "drag"
			action["durationMs"] = int64(800)
			action["to"] = map[string]any{"point": []float64{request.To.X, request.To.Y}}
		}
	default:
		return errors.New("DEVICE_ACTION_UNSUPPORTED")
	}
	if len(target) != 0 {
		params["target"] = target
	}
	params["action"] = action
	sequence, err := a.NextNativeSequence(device.DeviceID)
	if err != nil {
		return err
	}
	command := contracts.NativeCommand{
		ProtocolVersion: contracts.NativeProtocolVersion,
		RequestID:       "act-" + sequence,
		SessionID:       device.SessionID,
		Sequence:        sequence,
		Operation:       "act",
		Params:          params,
		TimeoutMs:       30000,
	}
	reply, err := provider.Execute(ctx, device, command)
	if err != nil {
		return err
	}
	if reply.Status != "completed" {
		if reply.Code != "" {
			return errors.New(reply.Code)
		}
		return errors.New("DEVICE_ACTION_FAILED")
	}
	return nil
}

func wirelessNetworkDevice(connection providers.WirelessDebugConnection, target string) (contracts.Device, bool) {
	for _, device := range connection.Discovery.Devices {
		if device.PlatformIdentityRef != connection.Identity || device.Kind == "simulator" {
			continue
		}
		if device.DeviceID == "" {
			device.DeviceID = stableDeviceID(device.Platform, device.PlatformIdentityRef)
		}
		for _, carrier := range device.Presence.Carriers {
			if target != "" && carrier.DebugTarget != target {
				continue
			}
			if carrier.State == "available" && (carrier.Kind == "network" || carrier.Kind == "wifi") {
				return device, true
			}
		}
	}
	return contracts.Device{}, false
}

func (a *Authority) ConnectDevice(ctx context.Context, platform, address, pairingAddress, pairingCode string) (contracts.Device, error) {
	if a.providers[platform] == nil {
		return contracts.Device{}, errors.New("PLATFORM_UNSUPPORTED")
	}
	if address == "" && platform != "ios" {
		return contracts.Device{}, errors.New("DEVICE_ADDRESS_REQUIRED")
	}
	debugger, ok := a.providers[platform].(providers.WirelessDebugger)
	if !ok {
		return contracts.Device{}, errors.New("WIRELESS_PLATFORM_UNSUPPORTED")
	}
	if pairingCode != "" {
		if platform != "android" {
			return contracts.Device{}, errors.New("WIRELESS_PAIRING_UNSUPPORTED")
		}
		if pairingAddress == "" {
			return contracts.Device{}, errors.New("DEVICE_PAIRING_ADDRESS_REQUIRED")
		}
	}
	if pairingAddress != "" && platform != "android" {
		return contracts.Device{}, errors.New("WIRELESS_PAIRING_UNSUPPORTED")
	}
	if platform == "android" && !providers.WirelessNetworkAddress(address) {
		return contracts.Device{}, errors.New("EXPLICIT_DEVICE_NETWORK_ADDRESS_REQUIRED")
	}
	target := address
	switch platform {
	case "android":
		if pairingCode != "" {
			pairer, ok := a.providers[platform].(providers.WirelessPairer)
			if !ok {
				return contracts.Device{}, errors.New("WIRELESS_PAIRING_UNSUPPORTED")
			}
			if _, err := pairer.PairWireless(ctx, pairingAddress, pairingCode); err != nil {
				return contracts.Device{}, err
			}
		}
	case "harmony":
		if !providers.WirelessNetworkAddress(address) {
			return contracts.Device{}, errors.New("EXPLICIT_REMOTE_NETWORK_ENDPOINT_REQUIRED")
		}
	case "ios":
		if target == "" {
			discovery, err := debugger.DiscoverWireless(ctx)
			if err != nil {
				return contracts.Device{}, err
			}
			candidates := []contracts.WirelessCandidate{}
			for _, candidate := range discovery.Candidates {
				if candidate.Kind == "device" && candidate.Transport == "network" && candidate.PairingState == "paired" && candidate.ConnectionState == "connected" {
					candidates = append(candidates, candidate)
				}
			}
			switch len(candidates) {
			case 0:
				return contracts.Device{}, errors.New("IOS_WIRELESS_NOT_CONNECTED")
			case 1:
				target = candidates[0].Target
			default:
				return contracts.Device{}, errors.New("IOS_EXPLICIT_COREDEVICE_TARGET_REQUIRED")
			}
		}
	default:
		return contracts.Device{}, errors.New("PLATFORM_UNSUPPORTED")
	}
	connection, err := debugger.ConnectWirelessDebug(ctx, target)
	if err != nil {
		return contracts.Device{}, err
	}
	matchTarget := target
	if platform == "ios" {
		matchTarget = ""
	}
	device, ok := wirelessNetworkDevice(connection, matchTarget)
	if !ok {
		return contracts.Device{}, ErrDeviceNotFound
	}
	return device, nil
}

func (a *Authority) holdDevice(deviceID, owner string) (func(), error) {
	return a.occupancy.Acquire(deviceID, owner, occupy.Operate)
}

// holdDeviceRead is observation's hold: watching never blocks a run, and a
// run never blocks watching. It conflicts only with manual operation, which
// is what "the screen is being driven" means.
func (a *Authority) holdDeviceRead(deviceID, owner string) (func(), error) {
	return a.occupancy.AcquireRead(deviceID, owner)
}

// holdDeviceExecute is the write hold of preparation: nothing else may write
// or operate the device while its executor is being installed, but a viewer
// already attached keeps its frames.
func (a *Authority) holdDeviceExecute(deviceID, owner string) (func(), error) {
	return a.occupancy.Acquire(deviceID, owner, occupy.Execute)
}
