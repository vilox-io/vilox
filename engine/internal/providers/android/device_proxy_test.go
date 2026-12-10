package android

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vilox-io/vilox/engine/contracts"
)

func writeFakeADB(t *testing.T, reverseList, initialProxy string) (string, string, string) {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "adb.log")
	reverseFile := filepath.Join(dir, "reverse-list")
	proxyFile := filepath.Join(dir, "proxy-value")
	if err := os.WriteFile(reverseFile, []byte(reverseList), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(proxyFile, []byte(initialProxy+"\n"), 0600); err != nil {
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
    elif [ "$2" = "settings" ] && [ "$3" = "get" ]; then
      cat "$FAKE_ADB_PROXY_VALUE" 2>/dev/null || printf 'null\n'
    elif [ -n "$FAKE_ADB_NO_NC" ]; then
      printf 'VILOX_PROXY_PROBE_TOOL_MISSING\n'
    elif [ -z "$FAKE_ADB_PROBE_FAIL" ]; then
      printf 'HTTP/1.1 200 OK\r\nContent-Type: application/x-x509-ca-cert\r\n\r\n'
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
	t.Setenv("FAKE_ADB_PROXY_VALUE", proxyFile)
	return tool, log, proxyFile
}

func newTestProvider(t *testing.T, tool string) *Provider {
	t.Helper()
	p := New(tool, nil, "")
	p.StateRoot = t.TempDir()
	return p
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func simulatorDevice() contracts.Device {
	return contracts.Device{Platform: "android", Kind: "simulator", DeviceID: "device-1", DebugTarget: "emulator-5556"}
}

func physicalDevice() contracts.Device {
	return contracts.Device{Platform: "android", Kind: "physical", DeviceID: "device-1", DebugTarget: "serial-1"}
}

func writePorts(t *testing.T, p *Provider, ports map[string]int) {
	t.Helper()
	raw, err := json.Marshal(ports)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.StateRoot, "ports.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestSetDeviceProxySimulatorCreatesReverseRoute(t *testing.T) {
	tool, log, _ := writeFakeADB(t, "", ":0")
	p := newTestProvider(t, tool)
	device := simulatorDevice()
	if err := p.SetDeviceProxy(context.Background(), device, "127.0.0.1:9101"); err != nil {
		t.Fatal(err)
	}
	commands := readFile(t, log)
	for _, expected := range []string{
		"reverse --list",
		"reverse tcp:9101 tcp:9101",
		"shell settings put global http_proxy 127.0.0.1:9101",
		"vilox.ca",
	} {
		if !strings.Contains(commands, expected) {
			t.Fatalf("expected command %q in:\n%s", expected, commands)
		}
	}
	if !strings.Contains(commands, "{ printf 'HEAD http://vilox.ca/ HTTP/1.1\\r\\nHost: vilox.ca\\r\\nConnection: close\\r\\n\\r\\n'; sleep 2; } |") {
		t.Fatalf("probe must keep nc stdin open long enough to read the response:\n%s", commands)
	}
	if got := p.proxyPort(device.DeviceID); got != 9101 {
		t.Fatalf("expected proxy port 9101, got %d", got)
	}
}

func TestClearDeviceProxyRestoresUserOriginal(t *testing.T) {
	tool, log, proxyFile := writeFakeADB(t, "emulator-5556 tcp:9101 tcp:9101\n", "10.0.0.9:8080")
	p := newTestProvider(t, tool)
	device := simulatorDevice()
	if err := p.SetDeviceProxy(context.Background(), device, "127.0.0.1:9101"); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(readFile(t, proxyFile)); got != "127.0.0.1:9101" {
		t.Fatalf("expected capture proxy, got %q", got)
	}
	if err := p.ClearDeviceProxy(context.Background(), device); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(readFile(t, proxyFile)); got != "10.0.0.9:8080" {
		t.Fatalf("expected user proxy restored, got %q", got)
	}
	commands := readFile(t, log)
	if !strings.Contains(commands, "shell settings put global http_proxy 10.0.0.9:8080") {
		t.Fatalf("expected original proxy write in:\n%s", commands)
	}
	if !strings.Contains(commands, "reverse --remove tcp:9101") {
		t.Fatalf("expected reverse removal in:\n%s", commands)
	}
	if _, err := os.Stat(filepath.Join(p.StateRoot, deviceProxyStateFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected proxy state removed, got %v", err)
	}
	if got := p.proxyPort(device.DeviceID); got != 0 {
		t.Fatalf("expected proxy port forgotten, got %d", got)
	}
	if err := p.ClearDeviceProxy(context.Background(), device); err != nil {
		t.Fatalf("second clear must be a no-op: %v", err)
	}
	if got := strings.TrimSpace(readFile(t, proxyFile)); got != "10.0.0.9:8080" {
		t.Fatalf("second clear must keep the user proxy, got %q", got)
	}
}

func TestSetDeviceProxyIsIdempotentWhileCapturing(t *testing.T) {
	tool, log, proxyFile := writeFakeADB(t, "emulator-5556 tcp:9101 tcp:9101\n", ":0")
	p := newTestProvider(t, tool)
	device := simulatorDevice()
	if err := p.SetDeviceProxy(context.Background(), device, "127.0.0.1:9101"); err != nil {
		t.Fatal(err)
	}
	if err := p.SetDeviceProxy(context.Background(), device, "127.0.0.1:9101"); err != nil {
		t.Fatal(err)
	}
	commands := readFile(t, log)
	if got := strings.Count(commands, "shell settings put global http_proxy 127.0.0.1:9101"); got != 1 {
		t.Fatalf("expected one proxy write, got %d in:\n%s", got, commands)
	}
	if err := p.ClearDeviceProxy(context.Background(), device); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(readFile(t, proxyFile)); got != ":0" {
		t.Fatalf("expected empty original restored as :0, got %q", got)
	}
}

func TestSetDeviceProxyReusesOriginalAfterAbnormalExit(t *testing.T) {
	tool, log, proxyFile := writeFakeADB(t, "emulator-5556 tcp:9101 tcp:9101\n", "10.0.0.9:8080")
	p := newTestProvider(t, tool)
	device := simulatorDevice()
	if err := p.SetDeviceProxy(context.Background(), device, "127.0.0.1:9101"); err != nil {
		t.Fatal(err)
	}
	// Simulate the Engine dying before ClearDeviceProxy: the device keeps the
	// capture proxy and the state file keeps the user's original.
	if err := os.WriteFile(log, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := p.SetDeviceProxy(context.Background(), device, "127.0.0.1:9101"); err != nil {
		t.Fatal(err)
	}
	commands := readFile(t, log)
	if strings.Contains(commands, "shell settings put global http_proxy 127.0.0.1:9101") {
		t.Fatalf("leftover proxy should already be the target:\n%s", commands)
	}
	if got := strings.TrimSpace(readFile(t, proxyFile)); got != "127.0.0.1:9101" {
		t.Fatalf("expected leftover capture proxy, got %q", got)
	}
	if err := p.ClearDeviceProxy(context.Background(), device); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(readFile(t, proxyFile)); got != "10.0.0.9:8080" {
		t.Fatalf("expected the pre-crash original, got %q", got)
	}
}

func TestSetDeviceProxyClearsOrphanWithoutState(t *testing.T) {
	tool, _, proxyFile := writeFakeADB(t, "emulator-5556 tcp:9101 tcp:9101\n", "127.0.0.1:9104")
	p := newTestProvider(t, tool)
	writePorts(t, p, map[string]int{"device-1": 9104})
	device := simulatorDevice()
	if err := p.SetDeviceProxy(context.Background(), device, "127.0.0.1:9101"); err != nil {
		t.Fatal(err)
	}
	if err := p.ClearDeviceProxy(context.Background(), device); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(readFile(t, proxyFile)); got != ":0" {
		t.Fatalf("expected orphan proxy cleared to :0, got %q", got)
	}
}

func TestSetDeviceProxyProbeFailureRestoresOriginal(t *testing.T) {
	tool, log, proxyFile := writeFakeADB(t, "emulator-5556 tcp:9101 tcp:9101\n", "10.0.0.9:8080")
	t.Setenv("FAKE_ADB_PROBE_FAIL", "1")
	p := newTestProvider(t, tool)
	device := simulatorDevice()
	err := p.SetDeviceProxy(context.Background(), device, "127.0.0.1:9101")
	if err == nil || !strings.Contains(err.Error(), "ANDROID_PROXY_UNREACHABLE") {
		t.Fatalf("expected unreachable probe, got %v", err)
	}
	if got := strings.TrimSpace(readFile(t, proxyFile)); got != "10.0.0.9:8080" {
		t.Fatalf("expected original restored, got %q", got)
	}
	if _, err := os.Stat(filepath.Join(p.StateRoot, deviceProxyStateFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected no proxy state after rollback, got %v", err)
	}
	commands := readFile(t, log)
	if !strings.Contains(commands, "reverse --remove tcp:9101") {
		t.Fatalf("expected reverse rollback in:\n%s", commands)
	}
}

func TestSetDeviceProxyWithoutNcLeavesCaptureRunning(t *testing.T) {
	tool, _, _ := writeFakeADB(t, "", "10.0.0.9:8080")
	t.Setenv("FAKE_ADB_NO_NC", "1")
	p := newTestProvider(t, tool)
	if err := p.SetDeviceProxy(context.Background(), simulatorDevice(), "127.0.0.1:9101"); err != nil {
		t.Fatalf("missing probe tool must not fail capture: %v", err)
	}
}

func TestSetDeviceProxySimulatorRollsBackReverseRouteWhenProxyWriteFails(t *testing.T) {
	tool, log, proxyFile := writeFakeADB(t, "", "10.0.0.9:8080")
	t.Setenv("FAKE_ADB_FAIL_PROXY_PUT", "1")
	p := newTestProvider(t, tool)
	device := simulatorDevice()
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
	if got := strings.TrimSpace(readFile(t, proxyFile)); got != "10.0.0.9:8080" {
		t.Fatalf("expected original proxy retained, got %q", got)
	}
	if got := p.proxyPort(device.DeviceID); got != 0 {
		t.Fatalf("expected rollback to forget proxy port, got %d", got)
	}
}

func TestSetDeviceProxyPhysicalDoesNotCreateReverseRoute(t *testing.T) {
	tool, log, _ := writeFakeADB(t, "", ":0")
	p := newTestProvider(t, tool)
	device := physicalDevice()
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

func TestClearDeviceProxyKeepsProxyChangedDuringCapture(t *testing.T) {
	tool, _, proxyFile := writeFakeADB(t, "emulator-5556 tcp:9101 tcp:9101\n", "10.0.0.9:8080")
	p := newTestProvider(t, tool)
	device := simulatorDevice()
	if err := p.SetDeviceProxy(context.Background(), device, "127.0.0.1:9101"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(proxyFile, []byte("10.0.0.8:8888\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := p.ClearDeviceProxy(context.Background(), device); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(readFile(t, proxyFile)); got != "10.0.0.8:8888" {
		t.Fatalf("expected newer user proxy preserved, got %q", got)
	}
}

func TestClearDeviceProxyKeepsStateWhenRestoreFails(t *testing.T) {
	tool, _, proxyFile := writeFakeADB(t, "emulator-5556 tcp:9101 tcp:9101\n", "10.0.0.9:8080")
	p := newTestProvider(t, tool)
	device := simulatorDevice()
	if err := p.SetDeviceProxy(context.Background(), device, "127.0.0.1:9101"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_ADB_FAIL_PROXY_PUT", "1")
	if err := p.ClearDeviceProxy(context.Background(), device); err == nil {
		t.Fatal("expected restore failure")
	}
	if _, err := os.Stat(filepath.Join(p.StateRoot, deviceProxyStateFile)); err != nil {
		t.Fatalf("expected state kept for a later restore, got %v", err)
	}
	if got := strings.TrimSpace(readFile(t, proxyFile)); got != "127.0.0.1:9101" {
		t.Fatalf("expected capture proxy to remain, got %q", got)
	}
	t.Setenv("FAKE_ADB_FAIL_PROXY_PUT", "")
	if err := p.ClearDeviceProxy(context.Background(), device); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(readFile(t, proxyFile)); got != "10.0.0.9:8080" {
		t.Fatalf("expected original restored on retry, got %q", got)
	}
}

func TestSetDeviceProxyRejectsInvalidAddress(t *testing.T) {
	tool, _, _ := writeFakeADB(t, "", ":0")
	p := newTestProvider(t, tool)
	device := simulatorDevice()
	for _, address := range []string{"127.0.0.1", "127.0.0.1:0", "127.0.0.1:65536", "127.0.0.1:09101"} {
		if err := p.SetDeviceProxy(context.Background(), device, address); err == nil || !strings.Contains(err.Error(), "ANDROID_PROXY_ADDRESS_INVALID") {
			t.Fatalf("expected ANDROID_PROXY_ADDRESS_INVALID for %q, got %v", address, err)
		}
	}
}
