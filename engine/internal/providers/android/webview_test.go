package android

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/webview"
)

func TestAndroidWebViewOwnerProofRetainsListenerWhenAcceptedConnectionsAppear(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	unixFile, fdFile, reads := filepath.Join(root, "unix"), filepath.Join(root, "fd"), filepath.Join(root, "reads")
	statFile := filepath.Join(root, "stat")
	stat := "10 (demo) S 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 9999 20\n"
	if err := os.WriteFile(statFile, []byte(stat), 0600); err != nil {
		t.Fatal(err)
	}
	beforeBootFile, afterBootFile := filepath.Join(root, "before-boot"), filepath.Join(root, "after-boot")
	for _, path := range []string{beforeBootFile, afterBootFile} {
		if err := os.WriteFile(path, []byte(testBoot), 0600); err != nil {
			t.Fatal(err)
		}
	}
	header := "Num RefCount Protocol Flags Type St Inode Path\n"
	listener := "0000000000000000: 00000002 00000000 00010000 0001 01 900 @webview_devtools_remote_10\n"
	accepted := "0000000000000000: 00000003 00000000 00000000 0001 03 901 @webview_devtools_remote_10\n"
	if err := os.WriteFile(unixFile, []byte(header+listener), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fdFile, []byte("lrwx------ 1 app app 64 x 5 -> socket:[900]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	address := serveADBShell(t, func(script string, conn net.Conn) {
		if !strings.HasPrefix(script, "set -e\n") {
			t.Error("unexpected owner read", script)
			return
		}
		if err := os.WriteFile(reads, append(readFile(t, reads), []byte("snapshot\n")...), 0600); err != nil {
			t.Error(err)
			return
		}
		facts := [][]byte{readFile(t, beforeBootFile), readFile(t, statFile), readFile(t, unixFile), readFile(t, afterBootFile)}
		if strings.Contains(script, "'run-as' 'dev.vilox.demo'") {
			facts = [][]byte{
				readFile(t, beforeBootFile),
				[]byte("PID UID NAME\n10 1001 dev.vilox.demo\n"),
				readFile(t, statFile),
				[]byte("Uid: 1001 1001 1001 1001\n"),
				readFile(t, unixFile), readFile(t, fdFile), readFile(t, afterBootFile),
			}
		} else if !strings.Contains(script, "'/proc/10/stat'") || strings.Contains(script, "ps ") || strings.Contains(script, "/fd") {
			t.Error("live verification repeated binding or lost process incarnation", script)
			return
		}
		_, _ = conn.Write(shellPacket(1, bytes.Join(facts, []byte{0})))
		_, _ = conn.Write(shellPacket(3, []byte{0}))
	})
	tool := androidFakeTool(t, "exit 77\n") // A hot owner read must start no ADB CLI.
	registry := providers.NewRegistry()
	p := New(tool, registry)
	d := lifecycleDevice()
	d.SessionID, d.PreparationID = "session", "prepare"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/app-context" {
			t.Error("unexpected native operation", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(contracts.NativeAppContext{DeviceID: d.DeviceID, SessionID: d.SessionID, AppContext: "dev.vilox.demo"})
	}))
	defer server.Close()
	agent, err := providers.NewAgent(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close(ctx)
	if err := registry.Bind(d, agent); err != nil {
		t.Fatal(err)
	}
	adapter := &androidWebViewAdapter{provider: p}
	transport := &webViewTransport{lifecycleTransport: &lifecycleTransport{provider: p, id: "42", identity: "android:" + testSerial}, network: "tcp", server: address, runtimeBoot: testBoot}
	socket := webview.UnixSocket{Name: "webview_devtools_remote_10", PID: "10", Inode: "900"}
	before, err := adapter.process(ctx, d, transport, "dev.vilox.demo", socket)
	if err != nil || before.ProcessID != "10" || before.ProcessStart != "9999" || before.Proof == "" {
		t.Fatal("owned listener not confirmed", before, err)
	}
	if err := os.WriteFile(unixFile, []byte(header+accepted+listener), 0600); err != nil {
		t.Fatal(err)
	}
	after, err := adapter.process(ctx, d, transport, "dev.vilox.demo", socket)
	if err != nil || after != before {
		t.Fatal("accepted connection changed the listening process proof", after, err)
	}
	after, err = adapter.verifyProcess(ctx, d, transport, "dev.vilox.demo", socket, before)
	if err != nil || after != before {
		t.Fatal("unchanged live process lost its binding", after, err)
	}
	if raw, err := os.ReadFile(reads); err != nil || string(raw) != "snapshot\nsnapshot\nsnapshot\n" {
		t.Fatal("process verification did not use one transport read per snapshot", string(raw), err)
	}
	// Owning an accepted connection is insufficient: the pinned listening inode
	// must still belong to the exact App process through run-as's FD inventory.
	if err := os.WriteFile(fdFile, []byte("lrwx------ 1 app app 64 x 6 -> socket:[901]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := adapter.process(ctx, d, transport, "dev.vilox.demo", socket); err == nil || err.Error() != "ANDROID_WEBVIEW_SOCKET_OWNER_UNCONFIRMED" {
		t.Fatal("accepted socket ownership substituted for the listener", err)
	}
	if err := os.WriteFile(fdFile, []byte("\x00"), 0600); err != nil {
		t.Fatal(err)
	}
	if owner, err := adapter.process(ctx, d, transport, "dev.vilox.demo", socket); owner != (webview.Owner{}) || err == nil || err.Error() != "ANDROID_WEBVIEW_PROCESS_SNAPSHOT_INVALID" {
		t.Fatal("malformed process snapshot published ownership", owner, err)
	}
	if err := os.WriteFile(fdFile, []byte("lrwx------ 1 app app 64 x 5 -> socket:[900]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{beforeBootFile, afterBootFile} {
		if err := os.WriteFile(path, []byte(nextBoot), 0600); err != nil {
			t.Fatal(err)
		}
		if owner, err := adapter.process(ctx, d, transport, "dev.vilox.demo", socket); owner != (webview.Owner{}) || err == nil || err.Error() != "ANDROID_WEBVIEW_RUNTIME_CHANGED" {
			t.Fatal("a reassigned or rebooted transport published the old browser owner", owner, err)
		}
		if owner, err := adapter.verifyProcess(ctx, d, transport, "dev.vilox.demo", socket, before); owner != (webview.Owner{}) || err == nil || err.Error() != "ANDROID_WEBVIEW_RUNTIME_CHANGED" {
			t.Fatal("a reassigned or rebooted transport reused the old binding", owner, err)
		}
		if err := os.WriteFile(path, []byte(testBoot), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, change := range []struct{ name, path, content, code string }{
		{"process-restarted", statFile, strings.Replace(stat, "9999", "10000", 1), "ANDROID_WEBVIEW_APP_RESTARTED"},
		{"listener-replaced", unixFile, header + strings.Replace(listener, "900", "902", 1), "ANDROID_WEBVIEW_SOCKET_CHANGED"},
		{"listener-gone", unixFile, header + accepted, "ANDROID_WEBVIEW_SOCKET_CHANGED"},
		{"invalid-snapshot", unixFile, "\x00", "ANDROID_WEBVIEW_PROCESS_SNAPSHOT_INVALID"},
	} {
		t.Run(change.name, func(t *testing.T) {
			if err := os.WriteFile(change.path, []byte(change.content), 0600); err != nil {
				t.Fatal(err)
			}
			if owner, err := adapter.verifyProcess(ctx, d, transport, "dev.vilox.demo", socket, before); owner != (webview.Owner{}) || err == nil || err.Error() != change.code {
				t.Fatal("changed incarnation reused the old binding", owner, err)
			}
			for path, content := range map[string]string{statFile: stat, unixFile: header + listener} {
				if err := os.WriteFile(path, []byte(content), 0600); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

// Real HTTP transport plus an isolated official-command boundary fixture. No
// connected device, native input, browser debugger or forwarding rule is used.
func TestAndroidWebViewContextFailureCannotPublishAnOwnerOrReadAScreenshot(t *testing.T) {
	for _, mode := range []string{"context-error", "invalid-context-error", "wrong-app", "wrong-session", "wrong-device"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			tool, commands, effects := lifecycleTool(t, "healthy")
			registry := providers.NewRegistry()
			p := New(tool, registry)
			d := lifecycleDevice()
			d.SessionID, d.PreparationID = "session", "prepare"
			current := contracts.NativeAppContext{DeviceID: d.DeviceID, SessionID: d.SessionID, AppContext: "dev.vilox.demo"}
			switch mode {
			case "wrong-app":
				current.AppContext = "other.app"
			case "wrong-session":
				current.SessionID = "another-session"
			case "wrong-device":
				current.DeviceID = "another-device"
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v2/app-context" {
					t.Error("unexpected native operation", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
					return
				}
				if mode == "context-error" {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusInternalServerError)
					_ = json.NewEncoder(w).Encode(map[string]string{"method": "app-context", "code": "NATIVE_OBSERVATION_TRANSPORT_FAILED"})
					return
				}
				if mode == "invalid-context-error" {
					w.WriteHeader(http.StatusServiceUnavailable)
					_, _ = w.Write([]byte("private observation detail must not enter public diagnosis"))
					return
				}
				_ = json.NewEncoder(w).Encode(current)
			}))
			defer server.Close()
			agent, err := providers.NewAgent(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer agent.Close(ctx)
			if err := registry.Bind(d, agent); err != nil {
				t.Fatal(err)
			}
			transport := &webViewTransport{lifecycleTransport: &lifecycleTransport{provider: p, id: "42", identity: "android:" + testSerial}, runtimeBoot: testBoot}
			adapter := &androidWebViewAdapter{provider: p}
			socket := webview.UnixSocket{Name: "webview_devtools_remote_10", PID: "10", Inode: "100"}
			for _, read := range []func() (webview.Owner, error){
				func() (webview.Owner, error) { return adapter.process(ctx, d, transport, "dev.vilox.demo", socket) },
				func() (webview.Owner, error) {
					return adapter.verifyProcess(ctx, d, transport, "dev.vilox.demo", socket, webview.Owner{})
				},
			} {
				owner, err := read()
				if owner != (webview.Owner{}) || err == nil {
					t.Fatal("failed native observation published WebView ownership", owner, err)
				}
				var contextError *androidWebViewContextError
				if mode == "wrong-app" {
					if err.Error() != "ANDROID_WEBVIEW_FOREGROUND_UNCONFIRMED" || errors.As(err, &contextError) {
						t.Fatal("known foreground mismatch was weakened or misclassified", err)
					}
				} else if err.Error() != "ANDROID_WEBVIEW_CONTEXT_UNCONFIRMED" || !errors.As(err, &contextError) || errors.Unwrap(contextError) == nil {
					t.Fatal("unconfirmed context lost its cause or published ownership", err)
				}
			}
			if raw, _ := os.ReadFile(effects); len(raw) != 0 {
				t.Fatal("failed read dispatched a native effect")
			}
			if raw, err := os.ReadFile(commands); err == nil || len(raw) != 0 {
				t.Fatal("failed context started an ADB subprocess", string(raw), err)
			}
		})
	}
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Error(err)
	}
	return raw
}
