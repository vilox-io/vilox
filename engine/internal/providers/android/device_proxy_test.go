package android

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vilox-io/vilox/engine/contracts"
)

func writeFakeADB(t *testing.T, reverseList string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "adb.log")
	reverseFile := filepath.Join(dir, "reverse-list")
	if err := os.WriteFile(reverseFile, []byte(reverseList), 0600); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
log="$FAKE_ADB_LOG"
reverse_file="$FAKE_ADB_REVERSE_FILE"
printf '%s\n' "$*" >> "$log"
serial=""
if [ "$1" = "-s" ]; then
  serial="$2"
  shift 2
fi
case "$1" in
  reverse)
    case "$2" in
      --list)
        cat "$reverse_file"
        ;;
      --remove)
        node="$3"
        : > "$reverse_file"
        ;;
      tcp:*)
        printf '%s %s %s\n' "$serial" "$2" "$3" >> "$reverse_file"
        ;;
    esac
    ;;
  shell)
    if [ "$2" = "settings" ] && [ "$3" = "put" ]; then
      if [ -n "$FAKE_ADB_FAIL_PROXY_PUT" ]; then
        exit 1
      fi
      printf '%s\n' "$6" > "$FAKE_ADB_PROXY_VALUE"
    fi
    if [ "$2" = "settings" ] && [ "$3" = "get" ]; then
      cat "$FAKE_ADB_PROXY_VALUE" 2>/dev/null || printf '127.0.0.1:9101\n'
    fi
    ;;
esac
`
	tool := filepath.Join(dir, "adb")
	if err := os.WriteFile(tool, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_ADB_LOG", log)
	t.Setenv("FAKE_ADB_REVERSE_FILE", reverseFile)
	t.Setenv("FAKE_ADB_PROXY_VALUE", filepath.Join(dir, "proxy-value"))
	return tool, log
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestSetDeviceProxySimulatorCreatesReverseRoute(t *testing.T) {
	tool, log := writeFakeADB(t, "")
	p := New(tool, nil, "")
	device := contracts.Device{Platform: "android", Kind: "simulator", DeviceID: "device-1", DebugTarget: "emulator-5556"}
	if err := p.SetDeviceProxy(context.Background(), device, "127.0.0.1:9101"); err != nil {
		t.Fatal(err)
	}
	commands := readFile(t, log)
	for _, expected := range []string{
		"reverse --list",
		"reverse tcp:9101 tcp:9101",
		"shell settings put global http_proxy 127.0.0.1:9101",
	} {
		if !strings.Contains(commands, expected) {
			t.Fatalf("expected command %q in:\n%s", expected, commands)
		}
	}
	if got := p.proxyPort(device.DeviceID); got != 9101 {
		t.Fatalf("expected proxy port 9101, got %d", got)
	}
}

func TestClearDeviceProxySimulatorRemovesReverseRoute(t *testing.T) {
	tool, log := writeFakeADB(t, "emulator-5556 tcp:9101 tcp:9101\n")
	p := New(tool, nil, "")
	device := contracts.Device{Platform: "android", Kind: "simulator", DeviceID: "device-1", DebugTarget: "emulator-5556"}
	p.setProxyPort(device.DeviceID, 9101)
	if err := p.ClearDeviceProxy(context.Background(), device); err != nil {
		t.Fatal(err)
	}
	commands := readFile(t, log)
	if !strings.Contains(commands, "shell settings put global http_proxy :0") {
		t.Fatalf("expected proxy clear in:\n%s", commands)
	}
	if !strings.Contains(commands, "reverse --remove tcp:9101") {
		t.Fatalf("expected reverse removal in:\n%s", commands)
	}
	if got := p.proxyPort(device.DeviceID); got != 0 {
		t.Fatalf("expected proxy port forgotten, got %d", got)
	}
}

func TestSetDeviceProxyPhysicalDoesNotCreateReverseRoute(t *testing.T) {
	tool, log := writeFakeADB(t, "")
	p := New(tool, nil, "")
	device := contracts.Device{Platform: "android", Kind: "physical", DeviceID: "device-1", DebugTarget: "serial-1"}
	if err := p.SetDeviceProxy(context.Background(), device, "192.168.1.20:9102"); err != nil {
		t.Fatal(err)
	}
	commands := readFile(t, log)
	if strings.Contains(commands, "reverse tcp:") {
		t.Fatalf("physical device must not create a reverse route:\n%s", commands)
	}
	if got := p.proxyPort(device.DeviceID); got != 0 {
		t.Fatalf("physical device must not retain reverse state, got %d", got)
	}
}

func TestSetDeviceProxySimulatorRollsBackReverseRouteWhenProxyWriteFails(t *testing.T) {
	tool, log := writeFakeADB(t, "")
	t.Setenv("FAKE_ADB_FAIL_PROXY_PUT", "1")
	p := New(tool, nil, "")
	device := contracts.Device{Platform: "android", Kind: "simulator", DeviceID: "device-1", DebugTarget: "emulator-5556"}
	if err := p.SetDeviceProxy(context.Background(), device, "127.0.0.1:9101"); err == nil {
		t.Fatal("expected proxy write failure")
	}
	commands := readFile(t, log)
	if !strings.Contains(commands, "reverse tcp:9101 tcp:9101") {
		t.Fatalf("expected reverse setup before the failed proxy write:\n%s", commands)
	}
	if !strings.Contains(commands, "reverse --remove tcp:9101") {
		t.Fatalf("expected reverse rollback after the failed proxy write:\n%s", commands)
	}
	if got := p.proxyPort(device.DeviceID); got != 0 {
		t.Fatalf("expected rollback to forget proxy port, got %d", got)
	}
}

func TestSetDeviceProxyRejectsInvalidAddress(t *testing.T) {
	tool, _ := writeFakeADB(t, "")
	p := New(tool, nil, "")
	device := contracts.Device{Platform: "android", Kind: "simulator", DeviceID: "device-1", DebugTarget: "emulator-5556"}
	for _, address := range []string{"127.0.0.1", "127.0.0.1:0", "127.0.0.1:65536", "127.0.0.1:09101"} {
		if err := p.SetDeviceProxy(context.Background(), device, address); err == nil || !strings.Contains(err.Error(), "ANDROID_PROXY_ADDRESS_INVALID") {
			t.Fatalf("expected ANDROID_PROXY_ADDRESS_INVALID for %q, got %v", address, err)
		}
	}
}
