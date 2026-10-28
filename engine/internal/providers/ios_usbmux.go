package providers

import (
	"context"
	"errors"
	"net"
	"strings"
	"time"

	goios "github.com/danielpaulus/go-ios/ios"
	"howett.net/plist"
)

// OpenIOSMux keeps the SDK's pairing and service protocol while bounding its
// otherwise synchronous socket calls by the caller's cancellation/deadline.
// The caller closes the socket and stops the cancellation hook when it hands
// an established service connection to its own lifetime owner.
func OpenIOSMux(ctx context.Context) (*goios.UsbMuxConnection, net.Conn, func(), error) {
	network, address, ok := strings.Cut(goios.GetUsbmuxdSocket(), "://")
	if !ok {
		return nil, nil, nil, errors.New("IOS_USBMUX_ADDRESS_INVALID")
	}
	connection, err := (&net.Dialer{}).DialContext(ctx, network, address)
	if err != nil {
		return nil, nil, nil, err
	}
	deadline := time.Now().Add(8 * time.Second)
	if value, ok := ctx.Deadline(); ok && value.Before(deadline) {
		deadline = value
	}
	if err = connection.SetDeadline(deadline); err != nil {
		connection.Close()
		return nil, nil, nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = connection.Close() })
	return goios.NewUsbMuxConnection(goios.NewDeviceConnectionWithConn(connection)), connection, func() { stop() }, nil
}

// ReadIOSMuxDevices reads current device carriers without opening a device service,
// consulting pair records, or activating a CoreDevice execution tunnel.
func ReadIOSMuxDevices(mux *goios.UsbMuxConnection) ([]goios.DeviceEntry, error) {
	if err := mux.Send(map[string]any{"MessageType": "ListDevices", "ClientVersionString": "vilox", "ProgName": "Vilox"}); err != nil {
		return nil, err
	}
	message, err := mux.ReadMessage()
	if err != nil {
		return nil, err
	}
	var devices goios.DeviceList
	if _, err := plist.Unmarshal(message.Payload, &devices); err != nil || devices.DeviceList == nil {
		return nil, errors.New("IOS_USBMUX_INVENTORY_UNCONFIRMED")
	}
	for _, device := range devices.DeviceList {
		if device.DeviceID <= 0 || device.Properties.SerialNumber == "" || strings.ContainsAny(device.Properties.SerialNumber, " \t\r\n") {
			return nil, errors.New("IOS_USBMUX_INVENTORY_UNCONFIRMED")
		}
	}
	return devices.DeviceList, nil
}
