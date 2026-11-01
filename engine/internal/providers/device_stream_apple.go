package providers

import (
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/devicestream"
	goios "github.com/danielpaulus/go-ios/ios"
	"howett.net/plist"
)

// IOSDeviceStreamCarrier uses the already paired USBMux device. CoreDevice is
// read only to validate the selected physical identity; its tunnel/native-agent
// address is never treated as a route to arbitrary App ports.
type IOSDeviceStreamCarrier struct{ Tool string }

func (c *IOSDeviceStreamCarrier) core(ctx context.Context, d contracts.Device) (string, error) {
	udid := strings.TrimPrefix(d.PlatformIdentityRef, "ios:")
	if d.Platform != "ios" || d.Kind != "physical" || udid == "" || d.PlatformIdentityRef != "ios:"+udid || d.DebugTarget != udid || strings.ContainsAny(udid, " :/\t\r\n") {
		return "", devicestream.Reject("IOS_DEVICE_STREAM_EXACT_UDID_REQUIRED")
	}
	raw, err := Run(ctx, Command{Tool: c.Tool, Args: []string{"devicectl", "device", "info", "details", "--device", udid, "--json-output", "/dev/stdout", "--omit-deprecated-fields-in-json"}, Timeout: 5 * time.Second})
	if err != nil {
		return "", err
	}
	var response struct {
		Info   struct{ Outcome string } `json:"info"`
		Result struct {
			Identifier string `json:"identifier"`
			coreDevice
		} `json:"result"`
	}
	if contracts.DecodeJSON(raw, &response) != nil || response.Info.Outcome != "success" || response.Result.Identifier == "" {
		return "", devicestream.Reject("IOS_DEVICE_STREAM_PAIRING_UNCONFIRMED")
	}
	p := response.Result.Properties
	if p.Hardware.Platform != "iOS" || p.Hardware.Reality != "physical" || p.Hardware.UDID != udid || p.Connection.State == "" || p.Connection.PairingState != "paired" {
		return "", devicestream.Reject("IOS_DEVICE_STREAM_PAIRING_UNCONFIRMED")
	}
	return response.Result.Identifier, nil
}

func exactMuxDevice(mux *goios.UsbMuxConnection, udid string) (int, error) {
	devices, err := ReadIOSMuxDevices(mux)
	if err != nil {
		return 0, err
	}
	found := 0
	for _, d := range devices {
		if d.Properties.SerialNumber != udid {
			continue
		}
		if found != 0 || d.Properties.ConnectionType != "USB" {
			return 0, devicestream.Reject("IOS_DEVICE_STREAM_CARRIER_AMBIGUOUS")
		}
		found = d.DeviceID
	}
	if found == 0 {
		return 0, devicestream.Reject("IOS_DEVICE_STREAM_SELECTED_USB_UNAVAILABLE")
	}
	// Read existing pairing only. Never initiate pairing, trust, or registration.
	if err := mux.Send(map[string]any{"MessageType": "ReadPairRecord", "PairRecordID": udid, "ClientVersionString": "vilox", "ProgName": "Vilox"}); err != nil {
		return 0, err
	}
	message, err := mux.ReadMessage()
	if err != nil {
		return 0, err
	}
	var data struct{ PairRecordData []byte }
	var pair goios.PairRecord
	if _, err := plist.Unmarshal(message.Payload, &data); err != nil || len(data.PairRecordData) == 0 {
		return 0, devicestream.Reject("IOS_DEVICE_STREAM_PAIR_RECORD_REQUIRED")
	}
	if _, err := plist.Unmarshal(data.PairRecordData, &pair); err != nil || pair.HostID == "" || pair.SystemBUID == "" || len(pair.DeviceCertificate) == 0 {
		return 0, devicestream.Reject("IOS_DEVICE_STREAM_PAIR_RECORD_REQUIRED")
	}
	return found, nil
}

func (c *IOSDeviceStreamCarrier) Plan(ctx context.Context, d contracts.Device, port int, _ string) (devicestream.Plan, error) {
	if port < 1 || port > 65535 {
		return devicestream.Plan{}, devicestream.Reject("DEVICE_STREAM_DECLARATION_INVALID")
	}
	if d.Kind == "simulator" {
		if err := VerifyIOSSimulator(ctx, c.Tool, d); err != nil {
			return devicestream.Plan{}, err
		}
		return devicestream.Plan{Kind: "shared-host", Metadata: map[string]string{"sdkAddress": net.JoinHostPort("127.0.0.1", strconv.Itoa(port))}}, nil
	}
	core, err := c.core(ctx, d)
	if err != nil {
		return devicestream.Plan{}, err
	}
	mux, raw, stop, err := OpenIOSMux(ctx)
	if err != nil {
		return devicestream.Plan{}, err
	}
	defer stop()
	defer raw.Close()
	id, err := exactMuxDevice(mux, d.DebugTarget)
	if err != nil {
		return devicestream.Plan{}, err
	}
	return devicestream.Plan{Kind: "socket", Metadata: map[string]string{"muxDeviceId": strconv.Itoa(id), "coreDeviceId": core, "udid": d.DebugTarget}}, nil
}

func (c *IOSDeviceStreamCarrier) Verify(ctx context.Context, r devicestream.Record) error {
	if r.DevicePort < 1 || r.DevicePort > 65535 {
		return devicestream.Reject("IOS_DEVICE_STREAM_BINDING_INVALID")
	}
	if r.Kind == "shared-host" {
		if r.Metadata["sdkAddress"] != net.JoinHostPort("127.0.0.1", strconv.Itoa(r.DevicePort)) {
			return devicestream.Reject("IOS_DEVICE_STREAM_BINDING_INVALID")
		}
		return VerifyIOSSimulator(ctx, c.Tool, devicestream.Device(r))
	}
	core, err := c.core(ctx, devicestream.Device(r))
	if err != nil || core != r.Metadata["coreDeviceId"] || r.Metadata["udid"] != r.DebugTarget || r.Kind != "socket" {
		return errors.Join(err, devicestream.Reject("IOS_DEVICE_STREAM_CARRIER_CHANGED"))
	}
	mux, raw, stop, err := OpenIOSMux(ctx)
	if err != nil {
		return err
	}
	defer stop()
	defer raw.Close()
	id, err := exactMuxDevice(mux, r.DebugTarget)
	if err != nil || strconv.Itoa(id) != r.Metadata["muxDeviceId"] {
		return errors.Join(err, devicestream.Reject("IOS_DEVICE_STREAM_CARRIER_CHANGED"))
	}
	return nil
}

func (c *IOSDeviceStreamCarrier) Open(ctx context.Context, r devicestream.Record) (net.Conn, string, error) {
	if err := c.Verify(ctx, r); err != nil {
		return nil, "", &devicestream.Error{Code: "IOS_DEVICE_STREAM_PRECHECK_FAILED", BeforeEffect: true, Cause: err}
	}
	if r.Kind == "shared-host" {
		conn, err := (&net.Dialer{}).DialContext(ctx, "tcp4", r.Metadata["sdkAddress"])
		if err != nil {
			return nil, "", &devicestream.Error{Code: "IOS_DEVICE_STREAM_OPEN_FAILED_CLOSED", ClosedProof: devicestream.Proof("shared-host-socket-closed", r), Cause: err}
		}
		return conn, devicestream.Proof("shared-host-stream-unpaired", r), nil
	}
	mux, raw, stop, err := OpenIOSMux(ctx)
	if err != nil {
		return nil, "", &devicestream.Error{Code: "IOS_DEVICE_STREAM_PRECHECK_FAILED", BeforeEffect: true, Cause: err}
	}
	defer stop()
	id, err := exactMuxDevice(mux, r.DebugTarget)
	if err == nil && strconv.Itoa(id) != r.Metadata["muxDeviceId"] {
		err = errors.New("IOS_DEVICE_STREAM_CARRIER_CHANGED")
	}
	if err == nil {
		err = mux.Connect(id, uint16(r.DevicePort))
	}
	if err == nil {
		_, err = c.core(ctx, devicestream.Device(r))
	}
	if err == nil {
		stop()
		err = raw.SetDeadline(time.Time{})
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		closeErr := raw.Close()
		if closeErr != nil {
			return nil, "", errors.Join(err, closeErr)
		}
		return nil, "", &devicestream.Error{Code: "IOS_DEVICE_STREAM_OPEN_FAILED_CLOSED", ClosedProof: devicestream.Proof("owned-usbmux-stream-closed", r), Cause: err}
	}
	return raw, devicestream.Proof("paired-usbmux-stream", r), nil
}
func (*IOSDeviceStreamCarrier) Close(context.Context, devicestream.Record) (string, error) {
	return "", devicestream.Reject("DEVICE_STREAM_LOCAL_SOCKET_OWNER_REQUIRED")
}
func (*IOSDeviceStreamCarrier) ConfirmAbsent(context.Context, devicestream.Record) (string, error) {
	return "", errors.New("DEVICE_STREAM_ORIGINAL_SOCKET_OWNER_UNCONFIRMED")
}
