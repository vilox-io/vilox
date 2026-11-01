package android

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"dev.vilox/engine/internal/devicestream"
)

func TestDeviceStreamUsesExistingADBTransportAndLiteralDeclaredPort(t *testing.T) {
	tool, commands, _ := lifecycleTool(t, "healthy")
	c := New(tool, nil).DeviceStreamCarrier()
	d := lifecycleDevice()
	plan, err := c.Plan(context.Background(), d, 19820, "127.0.0.1:34567")
	if err != nil || plan.Kind != "socket" || plan.Metadata["transportId"] != "42" {
		t.Fatal(plan, err)
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	t.Setenv("ADB_SERVER_SOCKET", "tcp:"+l.Addr().String())
	done := make(chan error, 1)
	var accepts atomic.Int32
	go func() {
		peer, err := l.Accept()
		if err != nil {
			done <- err
			return
		}
		accepts.Add(1)
		defer peer.Close()
		peer.SetDeadline(time.Now().Add(3 * time.Second))
		for _, want := range []string{"host:transport-id:42", "tcp:19820"} {
			got, err := readADBService(peer)
			if err != nil || got != want {
				done <- fmt.Errorf("service %q want %q: %v", got, want, err)
				return
			}
			for _, b := range []byte("OKAY") {
				if _, err := peer.Write([]byte{b}); err != nil {
					done <- err
					return
				}
			}
		}
		_, err = io.Copy(peer, peer)
		done <- err
	}()
	r := devicestream.Record{Platform: d.Platform, RuntimeKind: d.Kind, PlatformIdentityRef: d.PlatformIdentityRef, DebugTarget: d.DebugTarget,
		BootIdentity: d.BootIdentity, DevicePort: 19820, Kind: plan.Kind, Metadata: plan.Metadata}
	conn, proof, err := c.Open(context.Background(), r)
	if err != nil || proof == "" || conn == nil {
		t.Fatal(proof, err)
	}
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	want := []byte{0, 0, 0, 4, 0xff, 0, 0x80, '\n'}
	if _, err := conn.Write(want); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(want))
	if _, err := io.ReadFull(conn, got); err != nil || !bytes.Equal(got, want) {
		t.Fatal(got, err)
	}
	conn.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(commands); err != nil || strings.Contains(string(raw), "forward") || accepts.Load() != 1 {
		t.Fatal("SDK stream created parallel forward or connection", string(raw), err, accepts.Load())
	}
}

func TestDeviceStreamRejectsChangedPinnedTransportBeforeAnySocket(t *testing.T) {
	tool, _, _ := lifecycleTool(t, "healthy")
	c := New(tool, nil).DeviceStreamCarrier()
	d := lifecycleDevice()
	plan, err := c.Plan(context.Background(), d, 12345, "127.0.0.1:34567")
	if err != nil {
		t.Fatal(err)
	}
	plan.Metadata["transportId"] = "99"
	r := devicestream.Record{Platform: d.Platform, RuntimeKind: d.Kind, PlatformIdentityRef: d.PlatformIdentityRef, DebugTarget: d.DebugTarget,
		BootIdentity: d.BootIdentity, DevicePort: 12345, Kind: plan.Kind, Metadata: plan.Metadata}
	t.Setenv("ADB_SERVER_SOCKET", "tcp:127.0.0.1:1")
	if conn, _, err := c.Open(context.Background(), r); err == nil || conn != nil || !devicestream.BeforeEffect(err) {
		t.Fatal("changed transport silently reselected", conn, err)
	}
}

func TestDeviceStreamRejectsInvalidRestoredPortBeforeADBService(t *testing.T) {
	tool, _, _ := lifecycleTool(t, "healthy")
	c := New(tool, nil).DeviceStreamCarrier()
	d := lifecycleDevice()
	plan, err := c.Plan(context.Background(), d, 12345, "127.0.0.1:34567")
	if err != nil {
		t.Fatal(err)
	}
	for _, port := range []int{-1, 0, 65536} {
		r := devicestream.Record{Platform: d.Platform, RuntimeKind: d.Kind, PlatformIdentityRef: d.PlatformIdentityRef, DebugTarget: d.DebugTarget,
			BootIdentity: d.BootIdentity, DevicePort: port, Kind: plan.Kind, Metadata: plan.Metadata}
		if conn, _, err := c.Open(context.Background(), r); err == nil || conn != nil || !devicestream.BeforeEffect(err) {
			t.Fatal("invalid restored port reached ADB service", port, conn, err)
		}
	}
}

func TestDeviceStreamUnknownBootDoesNotInventAdditionalFactRequirement(t *testing.T) {
	tool, commands, _ := lifecycleTool(t, "healthy")
	c := New(tool, nil).DeviceStreamCarrier()
	d := lifecycleDevice()
	d.BootIdentity = ""
	p, err := c.Plan(context.Background(), d, 12345, "127.0.0.1:34567")
	if err != nil || p.Metadata["boot"] != "" {
		t.Fatal(p, err)
	}
	r := devicestream.Record{Platform: d.Platform, RuntimeKind: d.Kind, PlatformIdentityRef: d.PlatformIdentityRef, DebugTarget: d.DebugTarget,
		DevicePort: 12345, Kind: p.Kind, Metadata: p.Metadata}
	if err := c.Verify(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(commands); err != nil || strings.Contains(string(raw), "/proc/sys/kernel/random/boot_id") {
		t.Fatal("unknown boot became an implicit probe/default", string(raw), err)
	}
}
