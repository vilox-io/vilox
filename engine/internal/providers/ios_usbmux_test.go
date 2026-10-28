package providers

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"howett.net/plist"
)

// A real socket exercises the SDK framing and request, without reading the
// developer's actual devices or pairing records from an inventory unit test.
func iosMuxInventoryFixture(t *testing.T, response map[string]any) *atomic.Int32 {
	t.Helper()
	body, err := plist.Marshal(response, plist.XMLFormat)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	finished := make(chan struct{})
	t.Cleanup(func() { listener.Close(); <-finished })
	t.Setenv("USBMUXD_SOCKET_ADDRESS", "tcp://"+listener.Addr().String())
	requests := &atomic.Int32{}
	go func() {
		defer close(finished)
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			connection.SetDeadline(time.Now().Add(time.Second))
			header := make([]byte, 16)
			if _, err = io.ReadFull(connection, header); err == nil {
				request := make([]byte, binary.LittleEndian.Uint32(header)-16)
				_, err = io.ReadFull(connection, request)
				var message map[string]any
				if err == nil {
					_, err = plist.Unmarshal(request, &message)
				}
				if err == nil && message["MessageType"] == "ListDevices" {
					requests.Add(1)
					binary.LittleEndian.PutUint32(header, uint32(len(body)+16))
					_, _ = connection.Write(append(header, body...))
				}
			}
			connection.Close()
		}
	}()
	return requests
}

func usbInventoryDevice(id int, udid, connection string) map[string]any {
	return map[string]any{"DeviceID": id, "Properties": map[string]any{"SerialNumber": udid, "ConnectionType": connection}}
}

func TestIOSDiscoveryKeepsAttachedPhoneWithInactiveCoreDeviceTunnel(t *testing.T) {
	tool, args := coreDeviceTool(t, map[string]any{"devices": []any{
		coreDeviceFixture("attached", "physical", "disconnected", "paired", "wired", ""),
		coreDeviceFixture("unplugged", "physical", "disconnected", "paired", "wired", ""),
		coreDeviceFixture("network-only", "physical", "disconnected", "paired", "wireless", ""),
	}})
	reads := iosMuxInventoryFixture(t, map[string]any{"DeviceList": []any{
		usbInventoryDevice(1, "attached", "USB"),
		usbInventoryDevice(2, "network-only", "Network"),
	}})
	discovery, err := DiscoverIOS(context.Background(), tool)
	if err != nil || len(discovery.Devices) != 1 || len(discovery.Failures) != 0 {
		t.Fatal(discovery, err)
	}
	d := discovery.Devices[0]
	if d.DebugTarget != "attached" || d.Presence.Carriers[0].Kind != "usb" || d.Readiness["debug"].Status != "unknown" || d.SessionID != "" || reads.Load() != 1 {
		t.Fatal("USB presence became a native readiness claim or used stale paired metadata", d, reads.Load())
	}
	commands, err := os.ReadFile(args)
	if err != nil || strings.Contains(string(commands), "details") || strings.Contains(string(commands), "pair") {
		t.Fatal("inventory activated a paired device or attempted to pair it", commands, err)
	}
}

func TestIOSUSBInventoryFailureIsNotSuccessfulAbsence(t *testing.T) {
	for _, response := range []map[string]any{
		{},
		{"DeviceList": []any{usbInventoryDevice(0, "invalid", "USB")}},
		{"DeviceList": []any{usbInventoryDevice(1, "bad identity", "USB")}},
	} {
		t.Run("unconfirmed", func(t *testing.T) {
			tool, _ := coreDeviceTool(t, map[string]any{"devices": []any{coreDeviceFixture("live-wifi", "physical", "connected", "paired", "wireless", "")}})
			iosMuxInventoryFixture(t, response)
			discovery, err := DiscoverIOS(context.Background(), tool)
			if err != nil || len(discovery.Devices) != 1 || len(discovery.Failures) != 1 || discovery.Failures[0].Code != "IOS_USB_INVENTORY_UNCONFIRMED" {
				t.Fatal("failed USB source hid a live CoreDevice connection", discovery, err)
			}
			for _, kind := range discovery.CompletedKinds {
				if kind == "physical" {
					t.Fatal("failed USB source claimed a complete physical inventory")
				}
			}
		})
	}
}
