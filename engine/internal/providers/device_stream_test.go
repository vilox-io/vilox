package providers

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/devicestream"
	goios "github.com/danielpaulus/go-ios/ios"
	"howett.net/plist"
)

const streamUDID = "00008101-000949A43CC0001E"

type muxStreamFixture struct {
	selected atomic.Int32
	paired   atomic.Bool
	connects atomic.Int32
	mu       sync.Mutex
	conns    map[net.Conn]bool
}

func deviceStreamMux(t *testing.T) *muxStreamFixture {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &muxStreamFixture{conns: map[net.Conn]bool{}}
	f.selected.Store(42)
	f.paired.Store(true)
	t.Setenv("USBMUXD_SOCKET_ADDRESS", "tcp://"+l.Addr().String())
	t.Cleanup(func() {
		l.Close()
		f.mu.Lock()
		for c := range f.conns {
			c.Close()
		}
		f.mu.Unlock()
	})
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			f.mu.Lock()
			f.conns[c] = true
			f.mu.Unlock()
			go f.serve(c)
		}
	}()
	return f
}

func (f *muxStreamFixture) serve(c net.Conn) {
	defer func() { c.Close(); f.mu.Lock(); delete(f.conns, c); f.mu.Unlock() }()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	for {
		var header [16]byte
		if _, err := io.ReadFull(c, header[:]); err != nil {
			return
		}
		size := binary.LittleEndian.Uint32(header[:4])
		if size < 16 || size > 1<<20 {
			return
		}
		raw := make([]byte, size-16)
		if _, err := io.ReadFull(c, raw); err != nil {
			return
		}
		var request map[string]any
		if _, err := plist.Unmarshal(raw, &request); err != nil {
			return
		}
		var response any
		connected := false
		switch request["MessageType"] {
		case "ListDevices":
			devices := []any{usbInventoryDevice(7, "neighbor-udid", "USB")}
			if id := f.selected.Load(); id > 0 {
				devices = append(devices, usbInventoryDevice(int(id), streamUDID, "USB"))
			}
			response = map[string]any{"DeviceList": devices}
		case "ReadPairRecord":
			if request["PairRecordID"] != streamUDID || !f.paired.Load() {
				response = map[string]any{"Number": 2}
			} else {
				pair, _ := plist.Marshal(goios.PairRecord{HostID: "fixture-host", SystemBUID: "fixture-buid", DeviceCertificate: []byte("fixture-certificate")}, plist.XMLFormat)
				response = map[string]any{"PairRecordData": pair}
			}
		case "Connect":
			id, idOK := request["DeviceID"].(uint64)
			port, portOK := request["PortNumber"].(uint64)
			if !idOK || !portOK || id != uint64(f.selected.Load()) || id != 42 || port != uint64(goios.Ntohs(19820)) {
				response = map[string]any{"Number": 3}
			} else {
				f.connects.Add(1)
				response, connected = map[string]any{"Number": 0}, true
			}
		default:
			return
		}
		body, _ := plist.Marshal(response, plist.XMLFormat)
		binary.LittleEndian.PutUint32(header[:4], uint32(len(body)+16))
		if _, err := c.Write(append(header[:], body...)); err != nil {
			return
		}
		if connected {
			_, _ = io.Copy(c, c)
			return
		}
	}
}

func streamCoreTool(t *testing.T) string {
	t.Helper()
	doc := map[string]any{"info": map[string]any{"outcome": "success"}, "result": map[string]any{"identifier": "paired-core-identity", "properties": map[string]any{
		"hardware":   map[string]any{"udid": streamUDID, "platform": "iOS", "reality": "physical"},
		"connection": map[string]any{"state": "disconnected", "pairingState": "paired", "tunnelIPAddressString": "192.0.2.222"}}}}
	raw, _ := json.Marshal(doc)
	root := t.TempDir()
	tool := filepath.Join(root, "xcrun")
	body := "#!/bin/sh\n[ \"$1 $2 $3 $4 $5 $6\" = 'devicectl device info details --device " + streamUDID + "' ] || exit 9\nprintf '%s\\n' '" + string(raw) + "'\n"
	if err := os.WriteFile(tool, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	return tool
}

func streamPhysical() contracts.Device {
	return contracts.Device{DeviceID: "paired-phone", Platform: "ios", Kind: "physical", PlatformIdentityRef: "ios:" + streamUDID, DebugTarget: streamUDID}
}

func streamRecord(d contracts.Device, p devicestream.Plan) devicestream.Record {
	return devicestream.Record{Platform: d.Platform, RuntimeKind: d.Kind, PlatformIdentityRef: d.PlatformIdentityRef, DebugTarget: d.DebugTarget,
		DevicePort: 19820, Kind: p.Kind, Metadata: p.Metadata}
}

func TestDeviceStreamIOSUsesExactPairedMuxDeviceAndRealProtocolBytes(t *testing.T) {
	f := deviceStreamMux(t)
	c := &IOSDeviceStreamCarrier{Tool: streamCoreTool(t)}
	d := streamPhysical()
	p, err := c.Plan(context.Background(), d, 19820, "127.0.0.1:34567")
	if err != nil || p.Kind != "socket" || p.Metadata["muxDeviceId"] != "42" {
		t.Fatal(p, err)
	}
	conn, proof, err := c.Open(context.Background(), streamRecord(d, p))
	if err != nil || conn == nil || proof == "" {
		t.Fatal(proof, err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	want := append([]byte{0, 0, 0, 12}, []byte("SDK bytes\x00\xff🙂")...)
	if _, err := conn.Write(want); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(want))
	if _, err := io.ReadFull(conn, got); err != nil || !bytes.Equal(got, want) || f.connects.Load() != 1 {
		t.Fatal(got, err, f.connects.Load())
	}
}

func TestDeviceStreamIOSNeverSelectsSoleNeighborOrUnpairedDevice(t *testing.T) {
	for _, mode := range []string{"neighbor-only", "unpaired", "device-id-replaced"} {
		t.Run(mode, func(t *testing.T) {
			f := deviceStreamMux(t)
			c := &IOSDeviceStreamCarrier{Tool: streamCoreTool(t)}
			d := streamPhysical()
			p, err := c.Plan(context.Background(), d, 19820, "127.0.0.1:34567")
			if err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "neighbor-only":
				f.selected.Store(0)
			case "unpaired":
				f.paired.Store(false)
			case "device-id-replaced":
				f.selected.Store(99)
			}
			if conn, _, err := c.Open(context.Background(), streamRecord(d, p)); err == nil || conn != nil || !devicestream.BeforeEffect(err) || f.connects.Load() != 0 {
				t.Fatal("unproven carrier opened an App port", conn, err, f.connects.Load())
			}
		})
	}
}

func TestDeviceStreamIOSSimulatorPlanIsExplicitSharedHost(t *testing.T) {
	const udid = "AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE"
	root := t.TempDir()
	tool := filepath.Join(root, "xcrun")
	body := fmt.Sprintf("#!/bin/sh\n[ \"$1 $2 $3 $4\" = 'simctl list devices booted' ] || exit 9\nprintf '%%s\\n' '{\"devices\":{\"com.apple.CoreSimulator.SimRuntime.iOS-26-1\":[{\"udid\":\"%s\",\"state\":\"Booted\",\"isAvailable\":true}]}}'\n", udid)
	if err := os.WriteFile(tool, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	c := &IOSDeviceStreamCarrier{Tool: tool}
	d := contracts.Device{Platform: "ios", Kind: "simulator", PlatformIdentityRef: IOSSimulatorPrefix + udid, DebugTarget: udid}
	p, err := c.Plan(context.Background(), d, 19820, "127.0.0.1:34567")
	if err != nil || p.Kind != "shared-host" || p.Metadata["sdkAddress"] != net.JoinHostPort("127.0.0.1", strconv.Itoa(19820)) {
		t.Fatal(p, err)
	}
}

func TestDeviceStreamIOSRejectsInvalidRestoredPortWithoutWrappingUint16(t *testing.T) {
	f := deviceStreamMux(t)
	c := &IOSDeviceStreamCarrier{Tool: streamCoreTool(t)}
	d := streamPhysical()
	p, err := c.Plan(context.Background(), d, 19820, "127.0.0.1:34567")
	if err != nil {
		t.Fatal(err)
	}
	for _, port := range []int{-1, 0, 65536, 19820 + 65536} {
		r := streamRecord(d, p)
		r.DevicePort = port
		if conn, _, err := c.Open(context.Background(), r); err == nil || conn != nil || !devicestream.BeforeEffect(err) || f.connects.Load() != 0 {
			t.Fatal("invalid port was truncated to a different App service", port, conn, err, f.connects.Load())
		}
	}
}
