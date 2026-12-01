package harmony

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

func TestCloseLeftoverUiTestBridgeUsesOldOwnerBinding(t *testing.T) {
	oldID := "prepare_" + strings.Repeat("1", 32)
	owner, port, alive, forward, requests := leftoverUiTestBridgeFixture(t, oldID, false)
	p := owner.Provider
	device := owner.Device

	if err := p.closeLeftoverUiTestBridge(context.Background(), device, owner.Owner, port, time.Second); err != nil {
		t.Fatal(err)
	}
	if requests.Load() != 2 {
		t.Fatalf("hello/close requests = %d", requests.Load())
	}
	if _, err := os.Stat(alive); !os.IsNotExist(err) {
		t.Fatalf("leftover daemon remained: %v", err)
	}
	if _, err := os.Stat(forward); !os.IsNotExist(err) {
		t.Fatalf("temporary forward remained: %v", err)
	}
}

func TestCloseLeftoverUiTestBridgeReportsStopFailure(t *testing.T) {
	oldID := "prepare_" + strings.Repeat("2", 32)
	fixture, port, _, forward, _ := leftoverUiTestBridgeFixture(t, oldID, true)

	err := fixture.Provider.closeLeftoverUiTestBridge(context.Background(), fixture.Device, fixture.Owner, port, 100*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "HARMONY_UITEST_BRIDGE_STOP_FAILED") {
		t.Fatalf("leftover stop error = %v", err)
	}
	if _, statErr := os.Stat(forward); !os.IsNotExist(statErr) {
		t.Fatalf("temporary forward remained: %v", statErr)
	}
}

type leftoverBridgeFixture struct {
	Provider *Provider
	Device   contracts.Device
	Owner    uiTestBridgeProcessOwner
}

func leftoverUiTestBridgeFixture(t *testing.T, preparationID string, staysAlive bool) (leftoverBridgeFixture, int, string, string, *atomic.Int32) {
	t.Helper()
	const pid = 4321
	udid := strings.Repeat("A", 64)
	sourceHash := strings.Repeat("b", 64)
	dir := t.TempDir()
	alive := filepath.Join(dir, "alive")
	forward := filepath.Join(dir, "forward")
	if err := os.WriteFile(alive, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(forward, nil, 0600); err != nil {
		t.Fatal(err)
	}

	args := []string{"uitest", "start-daemon", "singleness", "--extension-name", "vilox-uitest-" + preparationID + ".so", preparationID, "37192"}
	encoded := hex.EncodeToString([]byte(strings.Join(args, "\x00") + "\x00"))
	var spaced strings.Builder
	for index := 0; index < len(encoded); index += 2 {
		spaced.WriteString(encoded[index : index+2])
		spaced.WriteByte(' ')
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	script := fmt.Sprintf(`#!/bin/sh
if [ "$1" = "-t" ] && [ "$3" = "shell" ]; then
  case "$4" in
    *cmdline*)
      printf '%%s\n' %s
      exit 0
      ;;
    *stat*)
      printf '%%s\n' '4321 (uitest) S 1 4321 4321 0 -1 4194560 0 0 0 0 0 0 0 0 20 0 1 0 12345 0 0'
      exit 0
      ;;
    *udid*)
      printf '%%s\n' %s
      exit 0
      ;;
    *PID,NAME*)
      printf 'PID NAME\n'
      [ ! -f %s ] || printf '4321 uitest\n'
      exit 0
      ;;
  esac
fi
if [ "$1" = "-t" ] && [ "$3" = "fport" ]; then
  case "$4" in
    ls)
      if [ -f %s ]; then printf 'device tcp:%d tcp:37192 [Forward]\n'; else printf '[Empty]\n'; fi
      exit 0
      ;;
    rm)
      rm -f %s
      exit 0
      ;;
    tcp:%d)
      touch %s
      exit 0
      ;;
  esac
fi
exit 9
`, word(spaced.String()), word(udid), word(alive), word(forward), port, word(forward), port, word(forward))
	tool := testTool(t, script)

	var requests atomic.Int32
	server := &http.Server{Handler: http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/"+preparationID+"/hello" && request.URL.Path != "/"+preparationID+"/close" {
			http.NotFound(response, request)
			return
		}
		if request.URL.Path == "/"+preparationID+"/close" {
			if !staysAlive {
				if err := os.Remove(alive); err != nil {
					t.Error(err)
				}
			}
		}
		requests.Add(1)
		response.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(response).Encode(uiTestBridgeIdentity{SourceHash: sourceHash, PreparationID: preparationID, PID: pid})
	})}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })

	provider := &Provider{PlatformProvider: &providers.PlatformProvider{Name: "harmony", Tool: tool}}
	device := contracts.Device{Platform: "harmony", DebugTarget: "device", PlatformIdentityRef: "harmony:" + udid}
	owners, err := provider.uiTestBridgeOwners(context.Background(), device)
	if err != nil || len(owners) != 1 || owners[0].PreparationID != preparationID || owners[0].RemotePort != "37192" {
		t.Fatalf("leftover owner inventory = %+v, %v", owners, err)
	}
	return leftoverBridgeFixture{Provider: provider, Device: device, Owner: owners[0]}, port, alive, forward, &requests
}
