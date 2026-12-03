package netplane

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMacSystemProxyEnableRestore(t *testing.T) {
	originalRun := runMacCommand
	var calls []string
	proxyPort := 7890
	runMacCommand = func(_ context.Context, name string, args ...string) ([]byte, error) {
		call := strings.Join(append([]string{name}, args...), " ")
		calls = append(calls, call)
		switch call {
		case "/sbin/route -n get default":
			return []byte("   route to: default\n  interface: en0\n"), nil
		case "/usr/sbin/networksetup -listnetworkserviceorder":
			return []byte("An asterisk (*) denotes that a network service is disabled.\n(1) Wi-Fi\n(Hardware Port: Wi-Fi, Device: en0)\n\n(2) Thunderbolt Bridge\n(Hardware Port: Thunderbolt Bridge, Device: bridge0)\n"), nil
		case "/usr/sbin/networksetup -getwebproxy Wi-Fi", "/usr/sbin/networksetup -getsecurewebproxy Wi-Fi":
			return []byte(fmt.Sprintf("Enabled: Yes\nServer: 127.0.0.1\nPort: %d\nAuthenticated Proxy Enabled: 0\n", proxyPort)), nil
		default:
			if call == "/usr/sbin/networksetup -setwebproxy Wi-Fi 127.0.0.1 9100" {
				proxyPort = 9100
			}
			return nil, nil
		}
	}
	t.Cleanup(func() {
		runMacCommand = originalRun
		macProxyOwned.Lock()
		macProxyOwned.snapshot = nil
		macProxyOwned.Unlock()
	})

	ctx := context.Background()
	dir := t.TempDir()
	if err := EnableMacSystemProxy(ctx, dir, 9100); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, macProxyFile)
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(calls, "\n")
	for _, want := range []string{
		"-setwebproxy Wi-Fi 127.0.0.1 9100",
		"-setwebproxystate Wi-Fi on",
		"-setsecurewebproxy Wi-Fi 127.0.0.1 9100",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing call %q in %q", want, joined)
		}
	}
	policy, owned := ownedUpstream()
	if !owned {
		t.Fatal("ownedUpstream did not report ownership")
	}
	if policy.http.Host != "127.0.0.1:7890" {
		t.Fatalf("upstream HTTP host = %q", policy.http.Host)
	}

	calls = nil
	if err := RestoreMacSystemProxy(ctx, dir); err != nil {
		t.Fatal(err)
	}
	joined = strings.Join(calls, "\n")
	for _, want := range []string{
		"-setwebproxy Wi-Fi 127.0.0.1 7890",
		"-setwebproxystate Wi-Fi on",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing call %q in %q", want, joined)
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("snapshot still exists: %v", err)
	}
	if _, owned := ownedUpstream(); owned {
		t.Fatal("ownedUpstream still reports ownership")
	}

	calls = nil
	if err := RestoreMacSystemProxy(ctx, dir); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 0 {
		t.Fatalf("unexpected calls: %q", calls)
	}
}

func TestRestoreMacSystemProxyWritesBackWhenStillOwned(t *testing.T) {
	originalRun := runMacCommand
	var calls []string
	runMacCommand = func(_ context.Context, name string, args ...string) ([]byte, error) {
		call := strings.Join(append([]string{name}, args...), " ")
		calls = append(calls, call)
		switch call {
		case "/usr/sbin/networksetup -getwebproxy Wi-Fi", "/usr/sbin/networksetup -getsecurewebproxy Wi-Fi":
			return []byte("Enabled: Yes\nServer: 127.0.0.1\nPort: 9100\n"), nil
		default:
			return nil, nil
		}
	}
	t.Cleanup(func() {
		runMacCommand = originalRun
		macProxyOwned.Lock()
		macProxyOwned.snapshot = nil
		macProxyOwned.Unlock()
	})

	dir := t.TempDir()
	snapshot := macProxySnapshot{
		Service: "Wi-Fi",
		Port:    9100,
		Web:     macProxySetting{Enabled: true, Server: "127.0.0.1", Port: 7890},
		Secure:  macProxySetting{Enabled: true, Server: "192.168.1.1", Port: 8080},
	}
	raw, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, macProxyFile)
	if err = os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	macProxyOwned.Lock()
	macProxyOwned.snapshot = &snapshot
	macProxyOwned.Unlock()

	if err = RestoreMacSystemProxy(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(calls, "\n")
	for _, want := range []string{
		"-setwebproxy Wi-Fi 127.0.0.1 7890",
		"-setwebproxystate Wi-Fi on",
		"-setsecurewebproxy Wi-Fi 192.168.1.1 8080",
		"-setsecurewebproxystate Wi-Fi on",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing call %q in %q", want, joined)
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("snapshot still exists: %v", err)
	}
}

func TestRestoreMacSystemProxyLeavesReplacedProxyAlone(t *testing.T) {
	originalRun := runMacCommand
	var calls []string
	runMacCommand = func(_ context.Context, name string, args ...string) ([]byte, error) {
		call := strings.Join(append([]string{name}, args...), " ")
		calls = append(calls, call)
		switch call {
		case "/usr/sbin/networksetup -getwebproxy Wi-Fi", "/usr/sbin/networksetup -getsecurewebproxy Wi-Fi":
			return []byte("Enabled: Yes\nServer: 127.0.0.1\nPort: 7897\n"), nil
		default:
			return nil, nil
		}
	}
	t.Cleanup(func() {
		runMacCommand = originalRun
		macProxyOwned.Lock()
		macProxyOwned.snapshot = nil
		macProxyOwned.Unlock()
	})

	dir := t.TempDir()
	snapshot := macProxySnapshot{
		Service: "Wi-Fi",
		Port:    9100,
		Web:     macProxySetting{Enabled: true, Server: "127.0.0.1", Port: 7890},
		Secure:  macProxySetting{Enabled: true, Server: "127.0.0.1", Port: 7890},
	}
	raw, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, macProxyFile)
	if err = os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	macProxyOwned.Lock()
	macProxyOwned.snapshot = &snapshot
	macProxyOwned.Unlock()

	if err = RestoreMacSystemProxy(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	for _, call := range calls {
		if strings.Contains(call, "-set") {
			t.Fatalf("unexpected set call: %q", call)
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("snapshot still exists: %v", err)
	}
}

func TestParseMacProxySetting(t *testing.T) {
	got := parseMacProxySetting([]byte("Enabled: No\nServer: \nPort: 0\n"))
	if got != (macProxySetting{}) {
		t.Fatalf("parseMacProxySetting = %#v", got)
	}
}
