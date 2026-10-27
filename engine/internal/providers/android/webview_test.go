package android

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/webview"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAndroidWebViewOwnerProofRetainsListenerWhenAcceptedConnectionsAppear(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	unixFile, fdFile, reads := filepath.Join(root, "unix"), filepath.Join(root, "fd"), filepath.Join(root, "reads")
	header := "Num RefCount Protocol Flags Type St Inode Path\n"
	listener := "0000000000000000: 00000002 00000000 00010000 0001 01 900 @webview_devtools_remote_10\n"
	accepted := "0000000000000000: 00000003 00000000 00000000 0001 03 901 @webview_devtools_remote_10\n"
	if err := os.WriteFile(unixFile, []byte(header+listener), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fdFile, []byte("lrwx------ 1 app app 64 x 5 -> socket:[900]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	tool := androidFakeTool(t, "[ \"$1\" = '-t' ] && [ \"$2\" = '42' ] && [ \"$3\" = 'shell' ] || exit 11\n"+
		"case \"$4\" in\n"+
		" *\"'getprop' 'ro.kernel.qemu'\"*) printf '0\\n';;\n"+
		" *\"'getprop' 'ro.serialno'\"*) printf '"+testSerial+"\\n';;\n"+
		" *\"'cat' '/proc/sys/kernel/random/boot_id'\"*) printf '"+testBoot+"\\n';;\n"+
		" *\"set -e\"*)\n"+
		"  printf 'snapshot\\n' >> "+shellWord(reads)+"\n"+
		"  printf 'PID UID NAME\\n10 1001 dev.vilox.demo\\n\\000'\n"+
		"  printf '10 (demo) S 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 9999 20\\n\\000'\n"+
		"  printf 'Uid: 1001 1001 1001 1001\\n\\000'\n"+
		"  cat "+shellWord(unixFile)+"\n  printf '\\000'\n  cat "+shellWord(fdFile)+";;\n"+
		" *) exit 13;;\nesac\n")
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
	transport := &lifecycleTransport{provider: p, id: "42", identity: "android:" + testSerial, boot: testBoot}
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
	if raw, err := os.ReadFile(reads); err != nil || string(raw) != "snapshot\nsnapshot\n" {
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
			transport := &lifecycleTransport{provider: p, id: "42", identity: "android:" + testSerial, boot: testBoot}
			owner, err := (&androidWebViewAdapter{provider: p}).process(ctx, d, transport, "dev.vilox.demo", webview.UnixSocket{Name: "webview_devtools_remote_10", PID: "10", Inode: "100"})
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
			if raw, _ := os.ReadFile(effects); len(raw) != 0 {
				t.Fatal("failed read dispatched a native effect")
			}
			raw, err := os.ReadFile(commands)
			if err != nil || strings.Count(string(raw), "\n") != 3 || strings.Contains(string(raw), "'ps'") {
				t.Fatal("unconfirmed observation continued to socket discovery", err)
			}
		})
	}
}
