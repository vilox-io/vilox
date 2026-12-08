package ios

import (
	"context"
	"github.com/vilox-io/vilox/engine/internal/providers"
	"encoding/binary"
	"errors"
	"howett.net/plist"
	"io"
	"time"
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

func openPairedInspector(ctx context.Context, udid, webInspector string) (io.ReadWriteCloser, error) {
	mux, raw, stop, err := providers.OpenIOSMux(ctx)
	if err != nil {
		return nil, err
	}
	defer stop()
	defer raw.Close()
	devices, err := providers.ReadIOSMuxDevices(mux)
	if err != nil {
		return nil, err
	}
	deviceID := 0
	for _, device := range devices {
		if device.Properties.SerialNumber == udid {
			deviceID = device.DeviceID
			break
		}
	}
	if deviceID <= 0 {
		// Select from current carrier inventory, before opening either service.
		// CoreDevice can expose the current carrier outside legacy usbmux.
		return openNativeInspector(ctx, udid, webInspector)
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
	serviceMux, serviceRaw, stopService, err := providers.OpenIOSMux(ctx)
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
