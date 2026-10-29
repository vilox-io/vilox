package android

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func shellPacket(kind byte, body []byte) []byte {
	packet := make([]byte, 5+len(body))
	packet[0] = kind
	binary.LittleEndian.PutUint32(packet[1:], uint32(len(body)))
	copy(packet[5:], body)
	return packet
}

// A real, isolated smart-socket server exercises transport selection, shell
// framing and socket closure without accessing an attached device.
func serveADBShell(t *testing.T, handle func(string, net.Conn)) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var clients sync.WaitGroup
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			clients.Add(1)
			go func() {
				defer clients.Done()
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
				service, err := readADBService(conn)
				if err != nil || service != "host:transport-id:42" {
					t.Errorf("wrong selected transport: %q: %v", service, err)
					return
				}
				_, _ = conn.Write([]byte("OKAY"))
				service, err = readADBService(conn)
				if err != nil || !strings.HasPrefix(service, "shell,v2,raw:") {
					t.Errorf("wrong device service: %q: %v", service, err)
					return
				}
				_, _ = conn.Write([]byte("OKAY"))
				handle(strings.TrimPrefix(service, "shell,v2,raw:"), conn)
			}()
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		<-done
		clients.Wait()
	})
	return listener.Addr().String()
}

func TestADBShellRequiresDeviceExitAndPreservesSeparatedBytes(t *testing.T) {
	for _, mode := range []string{"success", "remote-failure", "no-exit", "truncated-body", "invalid-exit", "invalid-packet"} {
		t.Run(mode, func(t *testing.T) {
			address := serveADBShell(t, func(script string, conn net.Conn) {
				if script != "read-only command" {
					t.Error("changed command", script)
				}
				frames := append(shellPacket(1, []byte("first\x00")), shellPacket(2, []byte("diagnostic"))...)
				frames = append(frames, shellPacket(1, []byte("second\n"))...)
				switch mode {
				case "success":
					frames = append(frames, shellPacket(3, []byte{0})...)
				case "remote-failure":
					frames = append(frames, shellPacket(3, []byte{17})...)
				case "truncated-body":
					frames = append(frames, shellPacket(1, []byte("incomplete"))[:7]...)
				case "invalid-exit":
					frames = append(frames, shellPacket(3, nil)...)
				case "invalid-packet":
					frames = append(frames, shellPacket(5, nil)...)
				}
				// Arbitrary segmentation must not change payload or exit parsing.
				for _, b := range frames {
					if _, err := conn.Write([]byte{b}); err != nil {
						return
					}
				}
			})
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			result, err := readADBShell(ctx, "tcp", address, "42", "read-only command")
			if mode == "success" {
				if err != nil || !bytes.Equal(result, []byte("first\x00second\n")) {
					t.Fatalf("result %q: %v", result, err)
				}
			} else if result != nil || err == nil {
				t.Fatalf("partial read published: %q: %v", result, err)
			} else if mode == "remote-failure" && !strings.Contains(err.Error(), "exit 17: diagnostic") {
				t.Fatal("lost remote failure", err)
			}
		})
	}
}

func TestADBShellCancellationClosesActiveStream(t *testing.T) {
	entered, closed := make(chan struct{}), make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	address := serveADBShell(t, func(_ string, conn net.Conn) {
		close(entered)
		var b [1]byte
		_, err := conn.Read(b[:])
		closed <- err
	})
	result := make(chan error, 1)
	go func() { _, err := readADBShell(ctx, "tcp", address, "42", "blocked read"); result <- err }()
	<-entered
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatal("lost cancellation", err)
	}
	// Cancellation may race an unread OKAY reply, in which case TCP reports
	// reset rather than FIN. Both prove the client closed, unlike a timeout.
	if err := <-closed; !errors.Is(err, io.EOF) && !errors.Is(err, syscall.ECONNRESET) {
		t.Fatal("stream still open", err)
	}
}
