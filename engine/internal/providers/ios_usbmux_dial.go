package providers

import (
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"time"
)

// This is the standard reachability model every working iOS automation
// stack converges on: WebDriverAgent, iproxy and iphone-use all reach the
// on-device listener through usbmuxd's Connect while the phone is attached
// over USB, and through the CoreDevice tunnel only when it is not. Vilox
// previously skipped the USB half and dialed the tunnel directly, which made
// every session a hostage of the tunnel address frozen at prepare time.

// USBMuxRefusedError means usbmuxd reached the device but nothing was
// listening on the target port. The carrier is fine; the executor process
// is gone or never started.
type USBMuxRefusedError struct {
	Port int
}

func (e *USBMuxRefusedError) Error() string { return "IOS_USBMUX_DEVICE_REFUSED" }

// iosUSBDeviceID resolves the usbmux device id of one USB-attached phone.
// The id is usbmuxd's own counter — it changes when the cable is replugged,
// so it is read fresh for every connection rather than remembered.
func iosUSBDeviceID(ctx context.Context, udid string) (int, error) {
	mux, raw, stop, err := OpenIOSMux(ctx)
	if err != nil {
		return 0, err
	}
	defer stop()
	defer raw.Close()
	devices, err := ReadIOSMuxDevices(mux)
	if err != nil {
		return 0, err
	}
	network := 0
	for _, device := range devices {
		if !strings.EqualFold(device.Properties.SerialNumber, udid) {
			continue
		}
		if device.Properties.ConnectionType == "USB" {
			return device.DeviceID, nil
		}
		if device.DeviceID > 0 {
			network = device.DeviceID
		}
	}
	if network != 0 {
		// A network attachment reaches lockdownd only; connecting it for an
		// executor port never answers. Report absence instead of dialing a
		// carrier that cannot serve this traffic.
		return 0, errors.New("IOS_USBMUX_NETWORK_ATTACHMENT_ONLY")
	}
	return 0, errors.New("IOS_USBMUX_DEVICE_NOT_ATTACHED")
}

// DialIOSUSBMux opens one raw TCP stream to `port` on the USB-attached phone
// `udid` through macOS's own usbmuxd. The returned connection is the tunnel
// itself: usbmuxd answers the Connect handshake and then forwards bytes in
// both directions. No pairing record or service negotiation is involved —
// the runner's listener is a plain TCP server, exactly what iproxy forwards
// to for WebDriverAgent.
func DialIOSUSBMux(ctx context.Context, udid string, port int) (net.Conn, error) {
	if port < 1 || port > 65535 {
		return nil, errors.New("NATIVE_DEBUG_CARRIER_ENDPOINT_REQUIRED")
	}
	deviceID, err := iosUSBDeviceID(ctx, udid)
	if err != nil {
		return nil, err
	}
	mux, raw, stop, err := OpenIOSMux(ctx)
	if err != nil {
		return nil, err
	}
	// From a successful Connect on, the stream's lifetime belongs to the
	// caller, not to this handshake's deadline or cancellation hook.
	succeeded := false
	defer func() {
		stop()
		if !succeeded {
			raw.Close()
		}
	}()
	if err = mux.Connect(deviceID, uint16(port)); err != nil {
		if strings.Contains(err.Error(), "error code:3") {
			return nil, &USBMuxRefusedError{Port: port}
		}
		if strings.Contains(err.Error(), "error code:2") {
			return nil, errors.New("IOS_USBMUX_DEVICE_NOT_ATTACHED")
		}
		return nil, err
	}
	// Clear the handshake deadline so long-lived reads outlive the dial.
	if err = raw.SetDeadline(time.Time{}); err != nil {
		return nil, err
	}
	succeeded = true
	return raw, nil
}

// IOSPhysicalDialer reaches the physical executor's fixed device port by the
// best carrier the phone currently offers: usbmuxd while the cable is
// attached, the CoreDevice tunnel otherwise. The tunnel branch re-reads the
// address on every connection because Apple reassigns it when the tunnel
// rebuilds; the USB branch is indifferent to tunnel state entirely.
//
// usbAvailable reports whether usbmuxd currently lists the phone on USB.
// tunnelAddress re-reads the CoreDevice tunnel endpoint. Both are platform
// observations, resolved per connection — there is no cached carrier state
// to go stale.
func IOSPhysicalDialer(udid string, port int, usbAvailable func(context.Context) bool, tunnelAddress func(context.Context) (string, error)) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		if usbAvailable(ctx) {
			conn, err := DialIOSUSBMux(ctx, udid, port)
			if err == nil {
				return conn, nil
			}
			var refused *USBMuxRefusedError
			if errors.As(err, &refused) {
				// The carrier reached the device and the device answered:
				// nothing listens. Falling through to the tunnel cannot help —
				// the same missing listener answers there.
				return nil, &CarrierDialError{Host: "usbmux", Cause: err}
			}
			// The USB listing raced a replug or usbmuxd itself is restarting:
			// the tunnel is the remaining carrier and may still serve.
		}
		host, err := tunnelAddress(ctx)
		if err != nil {
			return nil, &EndpointResolutionError{Cause: err}
		}
		ip := net.ParseIP(host)
		if ip == nil || !(ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()) {
			return nil, &EndpointResolutionError{Cause: errors.New("IOS_DEVICE_TUNNEL_ADDRESS_INVALID")}
		}
		conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(ip.String(), strconv.Itoa(port)))
		if err != nil {
			return nil, &CarrierDialError{Host: ip.String(), Cause: err}
		}
		return conn, nil
	}
}
