package ios

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"time"

	goios "github.com/danielpaulus/go-ios/ios"
	"howett.net/plist"
)

// A completed command can remain buffered in the paired WebInspector service
// until the next service message. This follows Appium's iOS 11+ transport:
// github.com/appium/appium-ios-device/blob/master/lib/webinspector/index.js
// The empty plist is a flush, not another inspector command or an input retry.
type pairedInspectorConnection struct{ io.ReadWriteCloser }

func (c *pairedInspectorConnection) FlushMessage() error {
	body, err := plist.Marshal(" ", plist.XMLFormat)
	if err != nil {
		return err
	}
	frame := make([]byte, 4+len(body))
	binary.BigEndian.PutUint32(frame[:4], uint32(len(body)))
	copy(frame[4:], body)
	for len(frame) > 0 {
		n, err := c.ReadWriteCloser.Write(frame)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		frame = frame[n:]
	}
	return nil
}

// Keep the SDK's pairing/TLS protocol, but give every handshake socket the
// caller's deadline and cancellation. No pairing or trust settings are changed.
func openInspectorMux(ctx context.Context) (*goios.UsbMuxConnection, net.Conn, func(), error) {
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

func openPairedInspector(ctx context.Context, udid string) (io.ReadWriteCloser, error) {
	mux, raw, stop, err := openInspectorMux(ctx)
	if err != nil {
		return nil, err
	}
	defer stop()
	defer raw.Close()
	if err = mux.Send(map[string]any{"MessageType": "ListDevices", "ClientVersionString": "vilox", "ProgName": "Vilox"}); err != nil {
		return nil, err
	}
	message, err := mux.ReadMessage()
	if err != nil {
		return nil, err
	}
	var devices goios.DeviceList
	if _, err = plist.Unmarshal(message.Payload, &devices); err != nil {
		return nil, err
	}
	deviceID := 0
	for _, device := range devices.DeviceList {
		if device.Properties.SerialNumber == udid {
			deviceID = device.DeviceID
			break
		}
	}
	if deviceID <= 0 {
		return nil, errors.New("IOS_WEBINSPECTOR_PAIRED_DEVICE_UNAVAILABLE")
	}
	pair, err := mux.ReadPair(udid)
	if err != nil {
		return nil, err
	}
	lockdown, err := mux.ConnectLockdown(deviceID)
	if err != nil {
		return nil, err
	}
	defer lockdown.Close()
	if _, err = lockdown.StartSession(pair); err != nil {
		return nil, err
	}
	service, err := lockdown.StartService("com.apple.webinspector")
	if err != nil {
		return nil, err
	}
	if service.Port == 0 {
		return nil, errors.New("IOS_WEBINSPECTOR_SERVICE_PORT_INVALID")
	}
	serviceMux, serviceRaw, stopService, err := openInspectorMux(ctx)
	if err != nil {
		return nil, err
	}
	defer stopService()
	accepted := false
	defer func() {
		if !accepted {
			serviceRaw.Close()
		}
	}()
	if err = serviceMux.Connect(deviceID, service.Port); err != nil {
		return nil, err
	}
	connection := serviceMux.ReleaseDeviceConnection()
	if service.EnableServiceSSL {
		if err = connection.EnableSessionSsl(pair); err != nil {
			return nil, err
		}
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if err = serviceRaw.SetDeadline(time.Time{}); err != nil {
		return nil, err
	}
	accepted = true
	return &pairedInspectorConnection{ReadWriteCloser: connection}, nil
}
