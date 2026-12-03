package authority

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image/jpeg"
	"image/png"
	"strconv"
	"sync/atomic"
	"time"

	"dev.vilox/engine/internal/contracts"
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

var actionSequence atomic.Int64

func (a *Authority) ObserveDevice(ctx context.Context, id string, tree bool) (Observation, error) {
	release, err := a.holdDevice(id, "studio")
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
	sequence := actionSequence.Add(1)
	command := contracts.NativeCommand{
		ProtocolVersion: contracts.NativeProtocolVersion,
		RequestID:       "act-" + strconv.FormatInt(sequence, 10),
		SessionID:       device.SessionID,
		Sequence:        strconv.FormatInt(sequence, 10),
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

func (a *Authority) ConnectDevice(ctx context.Context, platform, address, pairingCode string) (contracts.Device, error) {
	if a.providers[platform] == nil {
		return contracts.Device{}, errors.New("PLATFORM_UNSUPPORTED")
	}
	if address == "" {
		return contracts.Device{}, errors.New("DEVICE_ADDRESS_REQUIRED")
	}
	var identity string
	switch platform {
	case "android":
		if pairingCode != "" {
			if _, err := providers.Run(ctx, providers.Command{Tool: "adb", Args: []string{"pair", address}, Stdin: []byte(pairingCode + "\n"), Timeout: 30 * time.Second}); err != nil {
				return contracts.Device{}, err
			}
		}
		if _, err := providers.Run(ctx, providers.Command{Tool: "adb", Args: []string{"connect", address}, Timeout: 30 * time.Second}); err != nil {
			return contracts.Device{}, err
		}
	case "harmony":
		if _, err := providers.Run(ctx, providers.Command{Tool: "hdc", Args: []string{"tconn", address}, Timeout: 30 * time.Second}); err != nil {
			return contracts.Device{}, err
		}
	case "ios":
		raw, err := providers.Run(ctx, providers.Command{Tool: "xcrun", Args: []string{"devicectl", "list", "devices", "--json-output", "/dev/stdout", "--omit-deprecated-fields-in-json"}, Timeout: 15 * time.Second})
		if err != nil {
			return contracts.Device{}, err
		}
		var response struct {
			Result struct {
				Devices []struct {
					Identifier string `json:"identifier"`
					Properties struct {
						Hardware struct {
							UDID string `json:"udid"`
						} `json:"hardware"`
						Connection struct {
							State         string `json:"state"`
							PairingState  string `json:"pairingState"`
							TransportType string `json:"transportType"`
						} `json:"connection"`
					} `json:"properties"`
				} `json:"devices"`
			} `json:"result"`
		}
		if err = json.Unmarshal(raw, &response); err != nil {
			return contracts.Device{}, err
		}
		for _, device := range response.Result.Devices {
			if device.Identifier != address {
				continue
			}
			connection := device.Properties.Connection
			if connection.TransportType != "localNetwork" || connection.PairingState != "paired" || connection.State != "connected" {
				return contracts.Device{}, errors.New("IOS_WIRELESS_NOT_CONNECTED")
			}
			identity = "ios:" + device.Properties.Hardware.UDID
		}
		if identity == "" {
			return contracts.Device{}, ErrDeviceNotFound
		}
	default:
		return contracts.Device{}, errors.New("PLATFORM_UNSUPPORTED")
	}
	devices, err := a.discoverLive(ctx)
	if err != nil {
		return contracts.Device{}, err
	}
	for _, device := range devices {
		if device.DeviceID == "" {
			device.DeviceID = stableDeviceID(device.Platform, device.PlatformIdentityRef)
		}
		if platform == "ios" {
			if device.PlatformIdentityRef == identity {
				return device, nil
			}
			continue
		}
		if device.DebugTarget == address {
			return device, nil
		}
	}
	return contracts.Device{}, ErrDeviceNotFound
}

func (a *Authority) holdDevice(deviceID, owner string) (func(), error) {
	current := a.occupancy.Owner(deviceID)
	if current == owner {
		return func() {}, nil
	}
	if current != "" {
		return nil, errors.New("DEVICE_BUSY")
	}
	return a.occupancy.Acquire(deviceID, owner)
}
