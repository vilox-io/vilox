package android

import (
	"context"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"
)

func readADBService(conn net.Conn) (string, error) {
	var size [4]byte
	if _, err := io.ReadFull(conn, size[:]); err != nil {
		return "", err
	}
	n, err := strconv.ParseUint(string(size[:]), 16, 16)
	if err != nil {
		return "", err
	}
	data := make([]byte, int(n))
	_, err = io.ReadFull(conn, data)
	return string(data), err
}

func TestADBStreamSelectsTransportAndCarriesBytesWithoutForward(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	done := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			done <- err
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		for _, want := range []string{"host:transport-id:42", "tcp:37191"} {
			service, err := readADBService(conn)
			if err != nil || service != want {
				done <- fmt.Errorf("service %q, want %q: %v", service, want, err)
				return
			}
			// ADB replies can be split over arbitrary socket reads.
			for _, b := range []byte("OKAY") {
				if _, err := conn.Write([]byte{b}); err != nil {
					done <- err
					return
				}
			}
		}
		body := make([]byte, 4)
		_, err = io.ReadFull(conn, body)
		if err != nil || string(body) != "ping" {
			done <- fmt.Errorf("stream body %q: %v", body, err)
			return
		}
		_, err = conn.Write([]byte("pong"))
		done <- err
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := openADBStream(ctx, "tcp", listener.Addr().String(), "42", "tcp:37191")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	response := make([]byte, 4)
	if _, err := io.ReadFull(conn, response); err != nil || string(response) != "pong" {
		t.Fatalf("response %q: %v", response, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestADBStreamRefusalNeverOpensDeviceService(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	done := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			done <- err
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		_, err = readADBService(conn)
		if err == nil {
			_, err = conn.Write([]byte("FAIL0011transport missing"))
		}
		if err != nil {
			done <- err
			return
		}
		one := make([]byte, 1)
		_, err = conn.Read(one)
		if err != io.EOF {
			done <- fmt.Errorf("client sent after transport refusal: %v", err)
			return
		}
		done <- nil
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := openADBStream(ctx, "tcp", listener.Addr().String(), "42", "tcp:37191")
	if conn != nil || err == nil || !strings.Contains(err.Error(), "transport missing") {
		t.Fatalf("connection %v, error %v", conn, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestADBServerConfiguration(t *testing.T) {
	t.Setenv("ADB_SERVER_SOCKET", "")
	t.Setenv("ANDROID_ADB_SERVER_ADDRESS", "")
	t.Setenv("ANDROID_ADB_SERVER_PORT", "")
	if network, address, err := adbServerAddress(); err != nil || network != "tcp" || address != "127.0.0.1:5037" {
		t.Fatalf("%s %s %v", network, address, err)
	}
	t.Setenv("ADB_SERVER_SOCKET", "localfilesystem:/tmp/vilox-adb-test.sock")
	if network, address, err := adbServerAddress(); err != nil || network != "unix" || address != "/tmp/vilox-adb-test.sock" {
		t.Fatalf("%s %s %v", network, address, err)
	}
	t.Setenv("ADB_SERVER_SOCKET", "tcp:127.0.0.1:5041")
	if network, address, err := adbServerAddress(); err != nil || network != "tcp" || address != "127.0.0.1:5041" {
		t.Fatalf("%s %s %v", network, address, err)
	}
	t.Setenv("ADB_SERVER_SOCKET", "not-a-server")
	if _, _, err := adbServerAddress(); err == nil {
		t.Fatal("invalid configured server silently replaced")
	}
}
